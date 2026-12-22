"""Explicit one-shot operator workflow. Modal launch is withheld until hard guardrails are verifiable."""
from __future__ import annotations

import argparse
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
import getpass
import hashlib
import importlib.metadata
from pathlib import Path
import re
import subprocess
import sys
import time

from verify_result import validate_record
from workstation_transport import WorkerTransportError, WORKER_PREFIX, WORKER_TOKEN, WorkstationTransport

FIXED_SOURCE_SHA256 = '6305ded33c7133661994db9b1d22d808a02eaab1b340420e69df5efb0dc65074'
MAX_FEN = 2000
MAX_EXECUTION_SECONDS = 30
DISPATCH_WINDOW_SECONDS = 5
STARTUP_WINDOW_SECONDS = 45
RESOURCE_LIFETIME_SECONDS = 90
ID = re.compile(r'[A-Za-z0-9][A-Za-z0-9_-]{0,127}\Z', flags=re.ASCII)


class AdmissionBlocked(Exception):
    pass


@dataclass(frozen=True)
class ReadyExecution:
    quoted_total_fen: int
    provider: str = 'modal'


@dataclass(frozen=True)
class HeldJob:
    job_id: str
    lease: str
    dispatch_id: str
    dispatch_deadline: datetime
    startup_deadline: datetime
    billing_deadline: datetime


@dataclass(frozen=True)
class ConfirmedProviderRelease:
    # The future provider-specific client must verify these against authenticated
    # supplier stop/billing APIs, not worker stdout or a locally synthesized ID.
    resource_id: str
    receipt_id: str
    billable_started_at: datetime
    released_at: datetime
    actual_total_fen: int
    output: bytes | None = None
    execution_started_at: datetime | None = None
    execution_finished_at: datetime | None = None


def sdk_profile_metadata() -> tuple[str | None, bool]:
    try:
        version = importlib.metadata.version('modal')
    except importlib.metadata.PackageNotFoundError:
        return None, False
    # Read-only local profile command. Do not call token info or inspect config.
    cli = Path(sys.executable).with_name('modal.exe' if sys.platform == 'win32' else 'modal')
    if not cli.is_file():
        return version, False
    try:
        completed = subprocess.run([str(cli), 'profile', 'current'], stdin=subprocess.DEVNULL,
                                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=5,
                                   check=False, shell=False)
    except (OSError, subprocess.TimeoutExpired):
        return version, False
    return version, completed.returncode == 0


@dataclass(frozen=True)
class VerifiedModalContract:
    # This is the output of independently trusted verification, not an operator
    # supplied YAML, SDK transcript or a configurable override.
    workspace_id: str
    app_name: str
    image_id: str
    image_contains_workload_sha256: str
    quoted_total_fen: int
    attests_hard_exec_timeout: bool
    attests_lease_cost_cap: bool
    attests_safe_create_replay: bool


class ModalAdmission:
    """Official one-shot SDK integration behind an independent provider authority.

    No authority is installed in the production CLI. A profile, price page, or
    user-supplied flag cannot bypass the absence of provider-authoritative proof.
    """
    def __init__(self, authority=None, *, sdk=None, now=lambda: datetime.now(timezone.utc), pause=time.sleep):
        self.authority = authority
        self.sdk = sdk
        self.now = now
        self.pause = pause
        self.contract = None
        self.app = None
        self.image = None
        self.used = False

    def prepare(self) -> ReadyExecution:
        # Before asking for workstation credentials or claiming a reservation.
        if self.authority is None:
            raise AdmissionBlocked('Modal launch blocked: no verified workspace, hard code timeout, all-in ¥20 ceiling or provider release/billing receipt contract.')
        attested = self.authority.verify_admission()
        if (not isinstance(attested, VerifiedModalContract) or not re.fullmatch(r'ac-[A-Za-z0-9]{8,45}', attested.workspace_id)
                or not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_-]{0,63}', attested.app_name)
                or not re.fullmatch(r'im-[A-Za-z0-9]{8,45}', attested.image_id)
                or attested.image_contains_workload_sha256 != FIXED_SOURCE_SHA256 or type(attested.quoted_total_fen) is not int
                or not 1 <= attested.quoted_total_fen <= MAX_FEN or attested.attests_hard_exec_timeout is not True
                or attested.attests_lease_cost_cap is not True or attested.attests_safe_create_replay is not True):
            raise AdmissionBlocked('Modal contract does not prove hard execution, one-create semantics and an all-in ¥20 ceiling.')
        # Lazy import only after verified authority; never installs anything.
        if self.sdk is None:
            try:
                import modal
            except ImportError:
                raise AdmissionBlocked('Install Modal SDK in the operator environment first.') from None
            self.sdk = modal
        try:
            self.app = self.sdk.App.lookup(attested.app_name, create_if_missing=False)
            self.image = self.sdk.Image.from_id(attested.image_id)
        except Exception:
            raise AdmissionBlocked('Verified existing Modal App/image could not be read; nothing will be created.') from None
        self.contract = attested
        return ReadyExecution(attested.quoted_total_fen)

    def execute_once(self, job: HeldJob, may_run) -> ConfirmedProviderRelease:
        if self.contract is None or self.used or not may_run() or not self.now() < job.dispatch_deadline:
            raise AdmissionBlocked('Modal launch not authorized or short dispatch grant expired.')
        self.used = True  # Deny a second create even when the first response is missing.
        lease_seconds = min(RESOURCE_LIFETIME_SECONDS, int((job.billing_deadline - self.now()).total_seconds()))
        if lease_seconds < 4:
            raise AdmissionBlocked('Modal resource lifetime no longer available.')
        sandbox = None
        sandbox_id = None
        output = None
        compute_attempt = False
        terminate_ack = False
        try:
            # Existing pinned image only. No image build, volumes, networking,
            # secrets, arbitrary command input, CPU fallback, or auto restart.
            sandbox = self.sdk.Sandbox.create('/bin/sleep', str(lease_seconds), app=self.app, image=self.image,
                                              gpu='T4', cpu=(0.125, 1.0), memory=(256, 1024),
                                              timeout=lease_seconds, block_network=True)
            sandbox_id = identity(sandbox.object_id)
            ready_seconds = int((job.startup_deadline - self.now()).total_seconds())
            if ready_seconds <= 0 or not may_run():
                raise TimeoutError('startup lease expired or stopped')
            sandbox.wait_until_ready(timeout=ready_seconds)
            if not may_run() or self.now() >= job.startup_deadline:
                raise TimeoutError('startup lease expired or stopped')
            compute_seconds = min(MAX_EXECUTION_SECONDS, int((job.billing_deadline - self.now()).total_seconds()) - 2)
            if compute_seconds <= 0:
                raise TimeoutError('compute lease expired')
            compute_attempt = True
            proc = sandbox.exec('/opt/aetherhub/gpu/matrix_verify', timeout=compute_seconds)
            while proc.poll() is None:
                if not may_run() or self.now() >= job.billing_deadline:
                    raise TimeoutError('compute stopped or resource deadline expired')
                self.pause(0.25)
            if proc.poll() == 0:
                output = self._read_fixed_output(proc.stdout)
        except Exception:
            # A known allocation still needs stop/usage verification after a
            # readiness, command, network or output failure. Never resubmit.
            output = None
        finally:
            if sandbox is not None:
                try:
                    sandbox.terminate()
                    terminate_ack = True
                except Exception:
                    # Explicit stop is attempted once. An acknowledgment alone
                    # is not authoritative billable-stop evidence.
                    pass
        if not sandbox_id:
            raise WorkerTransportError('supplier resource identity not confirmed; never send a second create')
        verified = self.authority.read_verified_release(self.contract, sandbox_id, job, compute_attempt, terminate_ack)
        if not isinstance(verified, ConfirmedProviderRelease) or verified.resource_id != sandbox_id:
            raise WorkerTransportError('supplier cost or final billable stop not verified')
        return ConfirmedProviderRelease(verified.resource_id, verified.receipt_id, verified.billable_started_at,
                                        verified.released_at, verified.actual_total_fen, output,
                                        verified.execution_started_at, verified.execution_finished_at)

    @staticmethod
    def _read_fixed_output(stream) -> bytes:
        chunks = bytearray()
        for chunk in stream:
            if not isinstance(chunk, str):
                raise WorkerTransportError('unexpected fixed-job output')
            encoded = chunk.encode('utf-8')
            if len(encoded) + len(chunks) > 4096:
                raise WorkerTransportError('fixed-job output exceeded bound')
            chunks.extend(encoded)
        out = bytes(chunks)
        validate_record(out)
        return out


def utc(value) -> datetime:
    if not isinstance(value, str) or len(value) > 40 or not value.endswith('Z'):
        raise ValueError('missing UTC timestamp')
    return datetime.fromisoformat(value[:-1] + '+00:00')


def stamp(value: datetime) -> str:
    return value.astimezone(timezone.utc).isoformat().replace('+00:00', 'Z')


def identity(value) -> str:
    if not isinstance(value, str) or not ID.fullmatch(value):
        raise ValueError('invalid identity')
    return value


def once(transport, executor, ready: ReadyExecution, now=lambda: datetime.now(timezone.utc)) -> str:
    """No retry, looping queue, externally selected workload, or credential logging.

    Internal seam for a future authenticated provider adapter and isolated tests.
    The production CLI does not inject fixtures or let input override admission.
    """
    if ready.provider != 'modal' or type(ready.quoted_total_fen) is not int or not 1 <= ready.quoted_total_fen <= MAX_FEN:
        raise AdmissionBlocked('invalid supplier quote; no job claimed')
    source = Path(__file__).with_name('matrix_verify.cu').read_bytes().replace(b'\r\n', b'\n')
    if hashlib.sha256(source).hexdigest() != FIXED_SOURCE_SHA256:
        raise AdmissionBlocked('fixed workload digest mismatch; no job claimed')
    claim = transport.request('POST', WORKER_PREFIX + '/claim', {})
    if not claim:
        return 'no eligible reservation'
    job = claim.get('job')
    if type(job) is not dict or job.get('status') != 'CLAIMED':
        raise WorkerTransportError('unexpected claim response; no cloud request sent')
    lease = claim.get('lease_token')
    if not isinstance(lease, str) or not WORKER_TOKEN.fullmatch(lease):
        raise WorkerTransportError('invalid claim credential; no cloud request sent')
    try:
        job_id = identity(job.get('id'))
        lease_expires = utc(job.get('lease_expires_at'))
    except ValueError:
        raise WorkerTransportError('invalid claim scope; no cloud request sent') from None
    if lease_expires <= now():
        raise WorkerTransportError('claim expired; no cloud request sent')
    job_path = WORKER_PREFIX + '/jobs/' + job_id
    # A lost begin response can represent a persisted dispatch, never a grant to
    # retry or allocate. Core will mark expired dispatches for reconciliation.
    beginning = transport.request('POST', job_path + '/begin', {
        'provider': ready.provider, 'workload_sha256': FIXED_SOURCE_SHA256,
        'quoted_total_fen': ready.quoted_total_fen, 'execution_timeout_seconds': MAX_EXECUTION_SECONDS,
    }, lease=lease)
    try:
        dispatch = identity(beginning.get('dispatch_id'))
        current = beginning['job']
        if current['id'] != job_id or current['status'] != 'DISPATCHED':
            raise ValueError('incorrect job state')
        deadline = utc(current['billing_deadline'])
        dispatch_deadline = utc(current['dispatch_deadline'])
        startup_deadline = utc(current['startup_deadline'])
        observed_at = now()
        if (deadline > observed_at + timedelta(seconds=RESOURCE_LIFETIME_SECONDS) or deadline > lease_expires
                or not dispatch_deadline < startup_deadline < deadline
                or startup_deadline > observed_at + timedelta(seconds=STARTUP_WINDOW_SECONDS)
                or dispatch_deadline > observed_at + timedelta(seconds=DISPATCH_WINDOW_SECONDS)):
            raise ValueError('unbounded deadline')
    except (ValueError, KeyError, TypeError):
        raise WorkerTransportError('invalid persisted dispatch; no cloud request sent') from None
    if dispatch_deadline <= now():
        return 'dispatch deadline expired; no cloud request sent, reconcile with Core'

    def may_run() -> bool:
        reply = transport.request('GET', job_path, lease=lease)
        fresh = reply.get('job', reply)
        return type(fresh) is dict and fresh.get('id') == job_id and fresh.get('status') in ('DISPATCHED', 'RUNNING') and now() < deadline

    permitted = may_run()
    if dispatch_deadline <= now():
        return 'dispatch deadline expired; no cloud request sent, reconcile with Core'
    if not permitted:
        transport.request('POST', job_path + '/receipt', {'dispatch_id': dispatch, 'outcome': 'not_dispatched'}, lease=lease)
        return 'operator stopped before dispatch; no cloud request sent'
    try:
        receipt = executor.execute_once(HeldJob(job_id, lease, dispatch, dispatch_deadline, startup_deadline, deadline), may_run)
        if (not isinstance(receipt, ConfirmedProviderRelease) or not 0 <= (receipt.released_at - receipt.billable_started_at).total_seconds() <= RESOURCE_LIFETIME_SECONDS
                or receipt.released_at > now() or receipt.released_at > deadline):
            raise ValueError('unconfirmed billable release cutoff')
        if type(receipt.actual_total_fen) is not int or not 0 <= receipt.actual_total_fen <= ready.quoted_total_fen:
            raise ValueError('unconfirmed supplier bill')
        result = {
            'outcome': 'stopped' if receipt.output is None else 'completed', 'dispatch_id': dispatch,
            'resource_id': identity(receipt.resource_id), 'release_receipt_id': identity(receipt.receipt_id),
            'billable_started_at': stamp(receipt.billable_started_at), 'released_at': stamp(receipt.released_at),
            'actual_total_fen': receipt.actual_total_fen,
        }
        code_start, code_end = receipt.execution_started_at, receipt.execution_finished_at
        if receipt.output is not None or code_start is not None or code_end is not None:
            if (code_start is None or code_end is None or not receipt.billable_started_at <= code_start <= code_end <= receipt.released_at
                    or not 0 <= (code_end - code_start).total_seconds() <= MAX_EXECUTION_SECONDS):
                raise ValueError('unconfirmed program execution duration')
            result.update(execution_started_at=stamp(code_start), execution_finished_at=stamp(code_end))
        if receipt.output is not None:
            verified = validate_record(receipt.output)
            result.update(device=verified['device_name'], matrix=verified['output'])
    except Exception:
        # The executor may have allocated before raising; never speculate that
        # the operation was free or send another create to recover from it.
        result = {'dispatch_id': dispatch, 'outcome': 'uncertain'}
    transport.request('POST', job_path + '/receipt', result, lease=lease)
    return result['outcome']


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--check-profile', action='store_true', help='check local Modal CLI profile availability, no remote calls')
    parser.add_argument('--execute-once', action='store_true', help='requires verified provider admission before any claim')
    args = parser.parse_args()
    if args.check_profile:
        version, available = sdk_profile_metadata()
        print('Modal SDK installed:', version is not None, '; local CLI profile command succeeded:', available)
        print('This does not prove account billing or authenticated remote access.')
        return 0 if available else 2
    if not args.execute_once:
        parser.print_help()
        return 2
    executor = ModalAdmission()
    try:
        ready = executor.prepare()
        if not sys.stdin.isatty():
            raise AdmissionBlocked('interactive terminal required for a workstation credential')
        credential = getpass.getpass('Scoped workstation credential (hidden): ')
        print(once(WorkstationTransport(credential), executor, ready))
        return 0
    except (AdmissionBlocked, WorkerTransportError) as exc:
        print(str(exc), file=sys.stderr)
        return 2


if __name__ == '__main__':
    raise SystemExit(main())
