import contextlib
from datetime import datetime, timedelta, timezone
from email.message import Message
import io
import json
import unittest
from unittest.mock import patch
from urllib.error import HTTPError

from test_verify_result import FIXTURE
from workstation_transport import PUBLIC_ORIGIN, WorkerTransportError, WorkstationTransport
from workstation_worker import (
    AdmissionBlocked, ConfirmedProviderRelease, FIXED_SOURCE_SHA256, HeldJob,
    ModalAdmission, ReadyExecution, VerifiedModalContract, main, once, stamp,
)

NOW = datetime(2026, 12, 22, 0, 0, tzinfo=timezone.utc)
MACHINE = 'm' * 40
LEASE = 'l' * 40


class WireFixture:
    def __init__(self, *, fail_begin=False, stopped=False, dispatch_seconds=5):
        self.fail_begin = fail_begin
        self.stopped = stopped
        self.dispatch_seconds = dispatch_seconds
        self.calls = []

    def request(self, method, path, body=None, *, lease=None):
        self.calls.append((method, path.rsplit('/', 1)[-1], body, lease))
        if path.endswith('/claim'):
            return {'job': {'id': 'gpu_job1', 'status': 'CLAIMED', 'lease_expires_at': stamp(NOW + timedelta(seconds=180))}, 'lease_token': LEASE}
        if path.endswith('/begin'):
            if self.fail_begin:
                raise WorkerTransportError('test lost response')
            return {'job': {'id': 'gpu_job1', 'status': 'DISPATCHED',
                            'dispatch_deadline': stamp(NOW + timedelta(seconds=self.dispatch_seconds)),
                            'startup_deadline': stamp(NOW + timedelta(seconds=45)),
                            'billing_deadline': stamp(NOW + timedelta(seconds=90))}, 'dispatch_id': 'dispatch_1'}
        if method == 'GET':
            return {'id': 'gpu_job1', 'status': 'STOPPING' if self.stopped else 'DISPATCHED'}
        if path.endswith('/receipt'):
            return {}
        raise AssertionError('unexpected fixture request')


class ProviderFixture:
    def __init__(self, mode):
        self.mode = mode
        self.calls = 0

    def execute_once(self, job, may_run):
        self.calls += 1
        if self.mode == 'timeout':
            raise TimeoutError()
        if self.mode == 'program_error':
            raise RuntimeError('fixture implementation failure')
        cost = 2100 if self.mode == 'over_budget' else 7
        start = NOW - timedelta(seconds=70)
        ran = NOW - timedelta(seconds=35 if self.mode == 'over_time' else 1)
        return ConfirmedProviderRelease('sb_fixture', 'receipt_fixture', start, NOW, cost,
                                        json.dumps(FIXTURE).encode(), ran, NOW)


class WorkstationTests(unittest.TestCase):
    def test_production_admission_has_no_network_escape_hatch(self):
        with self.assertRaises(AdmissionBlocked):
            ModalAdmission().prepare()
        with contextlib.redirect_stderr(io.StringIO()) as out:
            with patch('sys.argv', ['workstation_worker', '--execute-once']):
                self.assertEqual(main(), 2)
        self.assertIn('Modal launch blocked', out.getvalue())

    def test_loss_before_persisted_grant_never_executes_or_resends(self):
        wire, provider = WireFixture(fail_begin=True), ProviderFixture('ok')
        with self.assertRaises(WorkerTransportError):
            once(wire, provider, ReadyExecution(20), now=lambda: NOW)
        self.assertEqual(provider.calls, 0)
        self.assertEqual([event[1] for event in wire.calls], ['claim', 'begin'])

    def test_short_dispatch_deadline_cannot_be_replaced_by_billing_deadline(self):
        wire, provider = WireFixture(dispatch_seconds=0), ProviderFixture('ok')
        self.assertIn('dispatch deadline expired', once(wire, provider, ReadyExecution(20), now=lambda: NOW))
        self.assertEqual(provider.calls, 0)
        self.assertEqual([event[1] for event in wire.calls], ['claim', 'begin'])

    def test_oversized_dispatch_window_never_dispatches(self):
        wire, provider = WireFixture(dispatch_seconds=6), ProviderFixture('ok')
        with self.assertRaises(WorkerTransportError):
            once(wire, provider, ReadyExecution(20), now=lambda: NOW)
        self.assertEqual(provider.calls, 0)
        self.assertEqual([event[1] for event in wire.calls], ['claim', 'begin'])

    def test_stop_after_begin_never_dispatches(self):
        wire, provider = WireFixture(stopped=True), ProviderFixture('ok')
        self.assertIn('no cloud request sent', once(wire, provider, ReadyExecution(20), now=lambda: NOW))
        self.assertEqual(provider.calls, 0)
        self.assertEqual(wire.calls[-1][2]['outcome'], 'not_dispatched')

    def test_verified_fixture_receipt_is_scoped_and_sanitized(self):
        wire, provider = WireFixture(), ProviderFixture('ok')
        self.assertEqual(once(wire, provider, ReadyExecution(20), now=lambda: NOW), 'completed')
        self.assertEqual(provider.calls, 1)
        self.assertEqual(wire.calls[-1][3], LEASE)
        sent = wire.calls[-1][2]
        self.assertEqual(sent['matrix'], [[19, 22], [43, 50]])
        self.assertNotIn('device_uuid_hex', sent)
        self.assertEqual(sent['released_at'], stamp(NOW))
        self.assertEqual(sent['execution_started_at'], stamp(NOW - timedelta(seconds=1)))
        self.assertEqual(sent['billable_started_at'], stamp(NOW - timedelta(seconds=70)))

    def test_ambiguous_release_above_bound_never_claims_success_or_retries(self):
        for mode in ('timeout', 'program_error', 'over_budget', 'over_time'):
            with self.subTest(mode=mode):
                wire, provider = WireFixture(), ProviderFixture(mode)
                self.assertEqual(once(wire, provider, ReadyExecution(20), now=lambda: NOW), 'uncertain')
                self.assertEqual(provider.calls, 1)
                self.assertEqual(wire.calls[-1][2], {'dispatch_id': 'dispatch_1', 'outcome': 'uncertain'})


class ModalSDKFixtureTests(unittest.TestCase):
    class Authority:
        proof = True
        release = True

        def verify_admission(self):
            return VerifiedModalContract('ac-fixtureworkspace', 'reviewed-image-app', 'im-fixtureimage',
                                         FIXED_SOURCE_SHA256, 100, True, self.proof, True)

        def read_verified_release(self, contract, sandbox_id, job, compute_attempt, terminate_ack):
            if not self.release or not compute_attempt or not terminate_ack:
                return None
            return ConfirmedProviderRelease(sandbox_id, 'rcp_fixture', NOW - timedelta(seconds=42), NOW, 42,
                                            execution_started_at=NOW - timedelta(seconds=1), execution_finished_at=NOW)

    class SDK:
        class App:
            @staticmethod
            def lookup(name, create_if_missing):
                if create_if_missing:
                    raise AssertionError('must not create an App')
                return name

        class Image:
            @staticmethod
            def from_id(image_id):
                return image_id

        def __init__(self, fail_create=False):
            self.Sandbox = self
            self.object_id = 'sb_fixture'
            self.creates = []
            self.waits = []
            self.execs = []
            self.terminations = 0
            self.fail_create = fail_create

        def create(self, *args, **kwargs):
            self.creates.append((args, kwargs))
            if self.fail_create:
                raise TimeoutError('fixture lost resource allocation response')
            return self

        def wait_until_ready(self, **kwargs):
            self.waits.append(kwargs)

        def exec(self, *args, **kwargs):
            self.execs.append((args, kwargs))
            class Proc:
                stdout = [json.dumps(FIXTURE)]

                @staticmethod
                def poll():
                    return 0
            return Proc()

        def terminate(self):
            self.terminations += 1

    def job(self):
        return HeldJob('gpu_job1', LEASE, 'dispatch_1', NOW + timedelta(seconds=5), NOW + timedelta(seconds=45), NOW + timedelta(seconds=90))

    def test_verified_contract_allows_only_fixed_t4_and_terminates_once(self):
        sdk, authority = self.SDK(), self.Authority()
        adapter = ModalAdmission(authority, sdk=sdk, now=lambda: NOW)
        self.assertEqual(adapter.prepare(), ReadyExecution(100))
        receipt = adapter.execute_once(self.job(), lambda: True)
        self.assertEqual(receipt.actual_total_fen, 42)
        self.assertEqual(sdk.creates, [(('/bin/sleep', '90'), {'app': 'reviewed-image-app', 'image': 'im-fixtureimage',
                           'gpu': 'T4', 'cpu': (0.125, 1.0), 'memory': (256, 1024), 'timeout': 90, 'block_network': True})])
        self.assertEqual(sdk.execs, [(('/opt/aetherhub/gpu/matrix_verify',), {'timeout': 30})])
        self.assertEqual(sdk.terminations, 1)
        with self.assertRaises(AdmissionBlocked):
            adapter.execute_once(self.job(), lambda: True)
        self.assertEqual(len(sdk.creates), 1)

    def test_missing_proof_or_ambiguous_create_does_not_retry(self):
        sdk, authority = self.SDK(fail_create=True), self.Authority()
        adapter = ModalAdmission(authority, sdk=sdk, now=lambda: NOW)
        authority.proof = False
        with self.assertRaises(AdmissionBlocked):
            adapter.prepare()
        self.assertEqual(sdk.creates, [])
        authority.proof = True
        adapter.prepare()
        with self.assertRaises(WorkerTransportError):
            adapter.execute_once(self.job(), lambda: True)
        with self.assertRaises(AdmissionBlocked):
            adapter.execute_once(self.job(), lambda: True)
        self.assertEqual(len(sdk.creates), 1)
        self.assertEqual(sdk.terminations, 0)

    def test_acknowledged_termination_alone_is_not_receipt(self):
        sdk, authority = self.SDK(), self.Authority()
        authority.release = False
        adapter = ModalAdmission(authority, sdk=sdk, now=lambda: NOW)
        adapter.prepare()
        with self.assertRaises(WorkerTransportError):
            adapter.execute_once(self.job(), lambda: True)
        self.assertEqual(sdk.terminations, 1)


class TransportTests(unittest.TestCase):
    def test_fixed_destination_transport_and_lease_scope(self):
        class FixtureOpener:
            def open(self, request, timeout):
                self.request = request
                class Response(io.BytesIO):
                    status = 200
                    headers = Message()
                    headers['Content-Type'] = 'application/json'
                return Response(b'{}')

        fixture = FixtureOpener()
        transport = WorkstationTransport(MACHINE, opener=fixture)
        route = '/api/gpu/worker/jobs/job_1/begin'
        self.assertEqual(transport.request('POST', route, {}, lease=LEASE), {})
        self.assertEqual(fixture.request.full_url, PUBLIC_ORIGIN + route)
        headers = {key.lower(): value for key, value in fixture.request.header_items()}
        self.assertEqual(headers['authorization'], 'Bearer ' + MACHINE)
        self.assertEqual(headers['gpu-lease'], LEASE)
        self.assertEqual(headers['origin'], PUBLIC_ORIGIN)
        self.assertNotIn('cookie', headers)
        for bad in ('https://example.invalid/a', '/api/gpu/worker/../login', '/api/gpu/worker/claim?lease=secret'):
            with self.assertRaises(WorkerTransportError):
                transport.request('GET', bad)
        with self.assertRaises(WorkerTransportError):
            transport.request('POST', '/api/gpu/worker/claim', {}, lease=LEASE)

    def test_safe_failure_and_no_application_retry(self):
        class Failure:
            calls = 0
            def open(self, request, timeout):
                self.calls += 1
                raise HTTPError(request.full_url, 307, 'private body', Message(), io.BytesIO(MACHINE.encode()))
        opener = Failure()
        with self.assertRaises(WorkerTransportError) as captured:
            WorkstationTransport(MACHINE, opener=opener).request('POST', '/api/gpu/worker/claim', {})
        self.assertNotIn(MACHINE, str(captured.exception))
        self.assertEqual(opener.calls, 1)


if __name__ == '__main__':
    unittest.main()
