"""Windows-only supervisor for the isolated AetherHub 2.0 local profile."""
import argparse
import ctypes
from ctypes import wintypes
from contextlib import ExitStack
from datetime import datetime, timedelta, timezone
import hashlib
import http.client
import importlib.util
import json
import msvcrt
import os
from pathlib import Path
import re
import secrets
import signal
import smtplib
import socket
import ssl
import subprocess
import sys
import time
from uuid import uuid4

DEPLOY = Path(__file__).resolve().parent
PROJECT = DEPLOY.parent
CORE = PROJECT / "services/core"
AGENTS = PROJECT / "services/agents"
BASE = DEPLOY / ".aether/v2-parallel-native"
TOOLS = DEPLOY / ".aether"
LOOP = "127.0.0.1"
HTTPS = ("127.0.0.2", 56443)
PG, SMTP, INBOX, API, WEB, ASSIST, STUDIO = 56432, 56025, 56825, 56880, 56881, 56882, 56883
ORIGIN = f"https://{HTTPS[0]}:{HTTPS[1]}"
ACCOUNT = "aether_v2_parallel"
DATABASE = "aetherhub_v2"
TEST = DEPLOY / "Test-AetherHubV2Local.py"
STOP_REQUEST = "stop-requested"
INSTANCE_FILE = BASE / "e2e-instance.json"
PROXY = "http://127.0.0.1:1"
NO_PROXY = "127.0.0.1,127.0.0.2"
FIXTURE_HEADER = "X-Aether-Local-Model-Fixture"
FIXTURE_TAG = "aetherhub_local_model_fixture"
PROOF_TTL = 25
PROOF_IO_TIMEOUT = 2


def available(host, port):
    with socket.socket() as sock:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE, 1)
        try:
            sock.bind((host, port))
        except OSError:
            raise RuntimeError(f"Cannot reserve {host}:{port}. Check the listener and retry.") from None


def wait_for(host, port, child=None, ca=None, path=None):
    end = time.monotonic() + 28
    while time.monotonic() < end:
        if child is not None and child.poll() is not None:
            raise RuntimeError(f"Process for {host}:{port} exited ({child.returncode}); inspect its local log.")
        try:
            if ca is not None:
                conn = http.client.HTTPSConnection(host, port, timeout=1, context=ssl.create_default_context(cafile=str(ca)))
            elif path:
                conn = http.client.HTTPConnection(host, port, timeout=1)
            else:
                with socket.create_connection((host, port), timeout=1):
                    return
            try:
                conn.request("GET", path)
                if conn.getresponse().status == 200:
                    return
            finally:
                conn.close()
        except (FileNotFoundError, OSError, http.client.HTTPException):
            pass
        time.sleep(0.2)
    raise RuntimeError(f"Readiness check timed out at {host}:{port}.")


def clear_stop(child):
    if child.poll() is None:
        try:
            child.send_signal(signal.CTRL_BREAK_EVENT)
            child.wait(timeout=8)
        except (OSError, subprocess.TimeoutExpired):
            child.terminate()
            child.wait(timeout=8)


def secret_file(path):
    try:
        with path.open("x", encoding="ascii") as stream:
            stream.write(secrets.token_hex(32))
    except FileExistsError:
        pass
    value = path.read_text(encoding="ascii")
    if len(value) != 64 or any(char not in "0123456789abcdef" for char in value):
        raise RuntimeError(f"Invalid local credential file: {path.name}.")
    return value


def private_runtime(run):
    if run.resolve() != run:
        raise RuntimeError("The isolated runtime must be a real directory under deploy.")
    marker = run / ".private-runtime"
    if run.exists():
        if not marker.is_file():
            raise RuntimeError("The local runtime lacks its private-directory marker. Preserve it for review.")
        return
    run.mkdir()
    system = Path(os.environ["SYSTEMROOT"]) / "System32"
    identity = subprocess.check_output([system / "whoami.exe", "/user", "/fo", "csv", "/nh"], cwd=DEPLOY)
    sid = re.search(rb'"(S-1-[0-9-]+)"', identity)
    if not sid:
        raise RuntimeError("Cannot identify the current Windows user for the isolated runtime ACL.")
    subprocess.run([system / "icacls.exe", run, "/inheritance:r", "/grant:r",
                    f"*{sid.group(1).decode('ascii')}:(OI)(CI)F", "*S-1-5-18:(OI)(CI)F"],
                   cwd=DEPLOY, check=True, stdout=subprocess.DEVNULL)
    marker.touch(exist_ok=False)


def load_smoke():
    spec = importlib.util.spec_from_file_location("aetherhub_v2_smoke", TEST)
    smoke = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(smoke)
    return smoke


def paths(args):
    default_go = CORE / ".aether/toolchain/golang.org/toolchain@v0.0.1-go1.24.11.windows-amd64/bin/go.exe"
    result = {
        "go": args.go or default_go,
        "postgres": TOOLS / "postgres/bin/postgres.exe",
        "initdb": TOOLS / "postgres/bin/initdb.exe",
        "pg_ctl": TOOLS / "postgres/bin/pg_ctl.exe",
        "libpq": TOOLS / "postgres/bin/libpq.dll",
        "mailpit": TOOLS / "mailpit/mailpit.exe",
        "caddy": TOOLS / "caddy/caddy.exe",
        "agents": args.agents_python or AGENTS / ".venv/Scripts/python.exe",
    }
    for name, path in result.items():
        if (args.action == "infra" and name in ("go", "agents")) or (args.model_fixture and name == "agents"):
            continue
        if not path.is_file():
            raise RuntimeError(f"Required local tool missing: {name} ({path}).")
    return result


def postgres_path(path):
    # The Windows v16 utilities turn their share path into bootstrap SQL.
    # The short path is needed when the workspace is on an ANSI code page.
    buf = ctypes.create_unicode_buffer(32768)
    size = ctypes.windll.kernel32.GetShortPathNameW(str(path), buf, len(buf))
    if not 0 < size < len(buf) or not buf.value.isascii():
        raise RuntimeError("PostgreSQL 16 needs an ASCII alias for its install and runtime paths.")
    return Path(buf.value)


def postgres_stop(run, exe, env):
    subprocess.run([exe, "-D", "pgdata", "-w", "-t", "15", "stop", "-m", "fast"],
                   cwd=run, env=env, check=True, stdout=subprocess.DEVNULL)


def listener_pids(env):
    output = subprocess.check_output([Path(env["SYSTEMROOT"]) / "System32/netstat.exe", "-ano", "-p", "tcp"],
                                     cwd=DEPLOY, env=env)
    addresses = {PG: ("postgres", LOOP), SMTP: ("smtp", LOOP), INBOX: ("mailpit", LOOP), API: ("core", LOOP),
                 WEB: ("web", LOOP), HTTPS[1]: ("caddy", HTTPS[0])}
    if ASSIST is not None:
        addresses[ASSIST] = ("agents", LOOP)
    observed = {}
    for line in output.splitlines():
        fields = line.split()
        if len(fields) != 5 or fields[0] != b"TCP" or fields[3] != b"LISTENING":
            continue
        host, _, port = fields[1].decode("ascii").rpartition(":")
        if int(port) not in addresses:
            continue
        name, expected = addresses[int(port)]
        if host != expected or name in observed:
            raise RuntimeError(f"Unexpected listener binding for {name} on port {port}.")
        observed[name] = int(fields[4])
    return observed


def watch_web(processes, pid, env):
    if pid is None:
        available(LOOP, WEB)
        return lambda: None
    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    kernel.OpenProcess.argtypes = (wintypes.DWORD, wintypes.BOOL, wintypes.DWORD)
    kernel.OpenProcess.restype = wintypes.HANDLE
    kernel.CloseHandle.argtypes = (wintypes.HANDLE,)
    kernel.WaitForSingleObject.argtypes = (wintypes.HANDLE, wintypes.DWORD)
    kernel.WaitForSingleObject.restype = wintypes.DWORD
    handle = kernel.OpenProcess(0x00100000, False, pid)  # SYNCHRONIZE
    if not handle:
        raise RuntimeError("Cannot open the declared Web process.")
    processes.callback(kernel.CloseHandle, handle)

    def require_live():
        if kernel.WaitForSingleObject(handle, 0) != 258:  # WAIT_TIMEOUT
            raise RuntimeError("The declared Web process exited.")

    require_live()
    if listener_pids(env).get("web") != pid:
        raise RuntimeError("The declared Web PID does not own the exact loopback Web listener.")
    return require_live


def verify_listeners(smoke, pgdata, pg_account, mail, core, caddy, agents, web_pid, env):
    smoke.postgres_scram(PG, pg_account)
    with smtplib.SMTP(LOOP, SMTP, timeout=3) as smtp:
        smoke.restricted_smtp(smtp)
    pg_lines = (pgdata / "postmaster.pid").read_text(encoding="ascii").splitlines()
    if Path(pg_lines[1]).resolve() != pgdata or pg_lines[3] != str(PG):
        raise RuntimeError("PostgreSQL PID file does not belong to this isolated runtime.")
    expected = {"postgres": int(pg_lines[0]), "smtp": mail.pid, "mailpit": mail.pid, "core": core.pid, "caddy": caddy.pid}
    observed = listener_pids(env)
    if agents is not None:
        # The Windows venv launcher may hand the socket to its Python child.
        agents_pid = observed.get("agents")
        if agents_pid is None or (agents_pid != agents.pid and not is_child_process(agents_pid, agents.pid, env)):
            raise RuntimeError("The Agents listener is not owned by this launcher.")
        expected["agents"] = agents_pid
    if web_pid is not None:
        expected["web"] = web_pid
    if expected != observed:
        raise RuntimeError("Cannot confirm the local 2.0 listener ownership.")
    return expected


def is_child_process(pid, parent, env):
    powershell = Path(env["SYSTEMROOT"]) / "System32/WindowsPowerShell/v1.0/powershell.exe"
    query = f"(Get-CimInstance Win32_Process -Filter 'ProcessId = {pid}').ParentProcessId"
    owner = subprocess.check_output([powershell, "-NoProfile", "-NonInteractive", "-Command", query],
                                    cwd=DEPLOY, env=env, timeout=8).strip()
    return owner == str(parent).encode("ascii")


def retry_proof_io(operation, deadline, description):
    delay = 0.025
    while True:
        try:
            operation()
            return
        except OSError as error:
            if getattr(error, "winerror", None) not in (5, 32, 33):
                raise
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise RuntimeError(f"Could not {description} within the local proof I/O deadline.") from error
            time.sleep(min(delay, remaining))
            if time.monotonic() >= deadline:
                raise RuntimeError(f"Could not {description} within the local proof I/O deadline.") from error
            delay = min(delay * 2, 0.2)


def write_instance(path, temporary, details, deadline):
    try:
        temporary.write_text(json.dumps(details, indent=2) + "\n", encoding="utf-8")
        if time.monotonic() >= deadline:
            raise RuntimeError("The local proof expired before it could be published.")
        retry_proof_io(lambda: temporary.replace(path), deadline, "publish the local instance proof")
    finally:
        temporary.unlink(missing_ok=True)


def revoke_instance(path):
    retry_proof_io(lambda: path.unlink(missing_ok=True), time.monotonic() + PROOF_IO_TIMEOUT,
                   "revoke the local instance proof")


def fixture_health(instance, ca):
    for scheme, host, port in (("direct", LOOP, API), ("HTTPS", *HTTPS)):
        if scheme == "direct":
            conn = http.client.HTTPConnection(host, port, timeout=2)
        else:
            conn = http.client.HTTPSConnection(host, port, timeout=2,
                                               context=ssl.create_default_context(cafile=str(ca)))
        try:
            conn.request("GET", "/healthz")
            response = conn.getresponse()
            values = [value for name, value in response.getheaders() if name.lower() == FIXTURE_HEADER.lower()]
            if response.status != 200 or values != [instance]:
                raise RuntimeError(f"The {scheme} model fixture health response did not prove its identity.")
        finally:
            conn.close()


def fixture_binary_sha256(binary):
    digest = hashlib.sha256()
    with binary.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def process_image(pid):
    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    kernel.OpenProcess.argtypes = (wintypes.DWORD, wintypes.BOOL, wintypes.DWORD)
    kernel.OpenProcess.restype = wintypes.HANDLE
    kernel.CloseHandle.argtypes = (wintypes.HANDLE,)
    kernel.QueryFullProcessImageNameW.argtypes = (wintypes.HANDLE, wintypes.DWORD, wintypes.LPWSTR,
                                                 ctypes.POINTER(wintypes.DWORD))
    kernel.QueryFullProcessImageNameW.restype = wintypes.BOOL
    handle = kernel.OpenProcess(0x1000, False, pid)  # PROCESS_QUERY_LIMITED_INFORMATION
    if not handle:
        raise RuntimeError("Cannot open the fixture Core process for executable verification.")
    try:
        buffer = ctypes.create_unicode_buffer(32768)
        size = wintypes.DWORD(len(buffer))
        if not kernel.QueryFullProcessImageNameW(handle, 0, buffer, ctypes.byref(size)):
            raise RuntimeError("Cannot identify the running fixture Core executable.")
        return Path(buffer.value)
    finally:
        kernel.CloseHandle(handle)


def publish_instance(instance, run, ca, env, registration_closed, expected_pids, previous_expiry=None, fixture=None):
    available(LOOP, 1)
    pids = listener_pids(env)
    if pids != expected_pids:
        raise RuntimeError("Cannot confirm the local 2.0 listener ownership.")
    database = {"name": DATABASE, "host": LOOP, "port": PG, "auth": "scram-sha-256"}
    if fixture is not None:
        build, ca_sha256, verify_database = fixture
        binary = run / "local-model-fixture.exe"
        if (binary.resolve(strict=True) != binary or process_image(pids["core"]) != binary
                or fixture_binary_sha256(binary) != build["sha256"]):
            raise RuntimeError("The fixture Core process does not match this run's tagged executable.")
        if ca.resolve(strict=True) != ca or hashlib.sha256(ca.read_bytes()).hexdigest() != ca_sha256:
            raise RuntimeError("The fixture CA no longer matches this run.")
        database["role"] = verify_database()
        fixture_health(instance, ca)
    now = time.monotonic()
    wall_now = datetime.now(timezone.utc)
    deadline = now + PROOF_IO_TIMEOUT
    if previous_expiry is not None:
        previous_clock, previous_wall = previous_expiry
        deadline = min(deadline, previous_clock, now + (previous_wall - wall_now).total_seconds())
    expires = (wall_now + timedelta(seconds=PROOF_TTL)).replace(microsecond=0)
    details = {
        "instance": instance,
        "origin": ORIGIN,
        "mailpit": f"http://{LOOP}:{INBOX}",
        "ca_file": str(ca),
        "database": database,
        "pids": pids | {"launcher": os.getpid()},
        "expires_at": expires.isoformat(timespec="seconds"),
        "isolation": {"tcp_loopback_listeners_verified": True, "public_registration_available": not registration_closed,
                      "invite_required": True, "windows_artifacts_configured": False},
        "egress": {"http_proxy": PROXY, "https_proxy": PROXY, "no_proxy": env["NO_PROXY"], "proxy_port_unused": True,
                   "smtp": f"{LOOP}:{SMTP}", "smtp_recipient_domain": "example.test", "smtp_relay_configured": False,
                   "ses_configured": False, "model_service_transport_enabled": False,
                   "model_service_inference_enabled": False, "provider_credentials_passed": False,
                   "os_firewall_enforced_by_launcher": False},
    }
    if fixture is not None:
        details.update(model_fixture=True, core_sha256=build["sha256"], core_build=build, ca_sha256=ca_sha256,
                       egress=details["egress"] | {"offline_model_adapter": True})
    temporary = run / ".e2e-instance.tmp"
    write_instance(INSTANCE_FILE, temporary, details, deadline)
    # The serialized wall-clock timestamp is rounded down to whole seconds.
    return now + PROOF_TTL - 1, expires


def build_core(core_base, binary, accounts, run, env, go_env, fixture):
    target = "./cmd/api" if not fixture else "./cmd/local-model-fixture"
    tags = [f"-tags={FIXTURE_TAG}"] if fixture else []
    username = "local-model-fixture" if fixture else ACCOUNT.replace("_", "-")
    password = "aetherhub-offline-fixture-operator" if fixture else secrets.token_hex(32)
    with (run / "build.log").open("ab") as log:
        subprocess.run([*core_base, *tags, "-o", binary, target], cwd=CORE, env=go_env, check=True, stdout=log, stderr=log)
        if not accounts.exists():
            helper = run / "account-hash.exe"
            subprocess.run([*core_base, "-o", helper, DEPLOY / "aetherhash.go"],
                           cwd=CORE, env=go_env, check=True, stdout=log, stderr=log)
            result = subprocess.run([helper], input=password.encode("ascii"),
                                    cwd=run, env=env, check=True, stdout=subprocess.PIPE, stderr=log)
            accounts.write_text(json.dumps([{
                "username": username,
                "tenant_id": username,
                "display_name": "Isolated local operator",
                "password_hash": result.stdout.decode("ascii").strip(),
            }]), encoding="ascii")
        if fixture:
            go_version = subprocess.check_output([core_base[0], "version"], cwd=CORE, env=go_env, encoding="ascii").strip()
            return {"exe": str(binary), "package": target, "tags": [FIXTURE_TAG], "go_version": go_version,
                    "sha256": fixture_binary_sha256(binary)}


def agents_environment(python, env, internal):
    settings = env | {"RUNTIME_SECRET": internal, "PYTHONIOENCODING": "utf-8"}
    prefix = subprocess.check_output([python, "-B", "-c", "import sys; print(sys.base_prefix)"],
                                     cwd=AGENTS, env=settings, encoding="utf-8").strip()
    dlls = Path(prefix) / "Library/bin"
    if (Path(prefix) / "conda-meta").is_dir() and dlls.is_dir():
        # Conda's patched Python loads OpenSSL from the process's initial PATH.
        settings["PATH"] = str(dlls) + os.pathsep + env["PATH"]
    return settings


def launch(args, run, tool, instance=None):
    # Only pass OS discovery values. Core, Caddy, libpq and Mailpit must not
    # inherit application settings, proxies, credentials or a release directory.
    os_names = ("SYSTEMROOT", "WINDIR", "SYSTEMDRIVE", "COMSPEC", "PATHEXT", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS")
    env = {name: os.environ[name] for name in os_names if name in os.environ}
    tmp = run / "tmp"
    tmp.mkdir(exist_ok=True)
    fixture = args.model_fixture
    instance = instance or secrets.token_hex(16)
    env.update(
        PATH=str(Path(env["SYSTEMROOT"]) / "System32"),
        TEMP=str(tmp), TMP=str(tmp), PYTHONDONTWRITEBYTECODE="1",
        HTTP_PROXY=PROXY, HTTPS_PROXY=PROXY, NO_PROXY="127.0.0.1,127.0.0.3" if fixture else NO_PROXY,
    )
    gateway = secret_file(run / "gateway.key")
    secret_file(run / "email-code.key")
    secret_file(run / "model.key")
    if fixture:
        pg_password = "fixture_" + secrets.token_hex(16)
        with (run / "postgres.key").open("x", encoding="ascii") as password_file:
            password_file.write(pg_password)
    else:
        pg_password = secret_file(run / "postgres.key")
    pg_account = "aether_model_fixture" if fixture else ACCOUNT
    username = "local-model-fixture" if fixture else ACCOUNT.replace("_", "-")
    dsn = f"postgres://{pg_account}:{pg_password}@{LOOP}:{PG}/{DATABASE}?sslmode=disable"
    # Use the existing module download files as an offline, read-only proxy.
    # Temp files and binaries belong to the run. The Go cache stays within the
    # locked 2.0 profile so repeat builds don't recompile the standard library.
    if args.action != "infra":
        private_runtime(BASE / "build-cache")
    go_env = env | {
        "GOTMPDIR": str(tmp), "GOTOOLCHAIN": "local", "GOENV": "off", "GOTELEMETRY": "off",
        "GOTELEMETRYDIR": str(run / "telemetry"), "GOCACHE": str(BASE / "build-cache/go-cache"),
        "GOMODCACHE": str(BASE / "build-cache/go-mod"), "GOPATH": str(run / "gopath"),
        "GOWORK": "off", "GOSUMDB": "off", "CGO_ENABLED": "0",
        "GOPROXY": args.module_proxy.resolve().as_uri(),
    }
    core_base = [tool["go"], "build", "-mod=readonly", "-buildvcs=false", "-trimpath"]
    binary = run / ("local-model-fixture.exe" if fixture else "aetherhub-core.exe")
    accounts = run / "accounts.json"
    build = None
    if args.action != "infra":
        build = build_core(core_base, binary, accounts, run, env, go_env, fixture)
    core_env = env | {
        "DATABASE_URL": dsn, "CORE_ADDR": f"{LOOP}:{API}", "PLATFORM_ORIGIN": ORIGIN,
        "GIN_MODE": "release", "CORE_MODE": "private", "CORE_AUTH_MODE": "email-cookie",
        "CORE_INLINE_WORKER": "false" if fixture else "true", "CORE_ACCOUNTS_FILE": str(accounts),
        "CORE_EMAIL_DELIVERY": "local-smtp", "CORE_EMAIL_LOCAL_SMTP": f"{LOOP}:{SMTP}",
        "CORE_EMAIL_GATEWAY_TRUST_FILE": str(run / "gateway.key"),
        "CORE_EMAIL_CODE_KEY_FILE": str(run / "email-code.key"),
        "CORE_EMAIL_OPERATOR_USERNAME": username,
        "CORE_EMAIL_OPERATOR_ADDRESS": "operator@example.test",
        "CORE_WALLET_OWNER_USERNAME": username,
        "CORE_NODE_OPERATOR_USERNAME": username,
        "CORE_NODE_ENABLED": "1", "CORE_NODE_GPU_ENABLED": "0" if fixture else "1",
        "CORE_MODEL_SERVICES_ENABLED": "1",
        "CORE_MODEL_SERVICE_MASTER_KEY_FILE": str(run / "model.key"),
        "CORE_MODEL_SERVICES_TRANSPORT_ENABLED": "0", "CORE_MODEL_SERVICES_INFERENCE_ENABLED": "0",
    }
    if fixture:
        core_env.update(AETHER_LOCAL_MODEL_FIXTURE_INSTANCE=instance,
                        CORE_MODEL_SERVICES_EGRESS_POLICY="approved-presets-v1",
                        CORE_MODEL_SERVICES_APPROVED_PRESETS="hops,openai,gemini",
                        CORE_MODEL_SERVICES_PLATFORM_OWNER_USERNAME=username,
                        CORE_MODEL_SERVICES_DENIED_CIDRS="43.142.18.248/32")
    else:
        internal = secret_file(run / "assistant.key")
        core_env.update(ASSIST_URL=f"http://{LOOP}:{ASSIST}", STUDIO_URL=f"http://{LOOP}:{STUDIO}",
                        RUNTIME_SECRET=internal, CORE_PLATFORM_MODEL_BILLING_ENABLED="0")
    caddy_env = env | {
        "XDG_DATA_HOME": str(run / "caddy-data"), "XDG_CONFIG_HOME": str(run / "caddy-config"),
        "AETHER_V2_GATEWAY_TRUST": gateway, "AETHER_V2_CADDY_STORAGE": str(run / "caddy-data").replace("\\", "/"),
        "AETHER_V2_LOCAL_WEB": "on" if args.action == "infra" or args.web_pid else "off",
        "AETHER_V2_LOCAL_HTTPS_PORT": str(HTTPS[1]),
        "AETHER_V2_LOCAL_CORE_PORT": str(API), "AETHER_V2_LOCAL_WEB_PORT": str(WEB),
    }
    caddy_config = DEPLOY / "Caddyfile.v2-local"
    if fixture:
        caddy_config = DEPLOY / "Caddyfile.v2-model-fixture"
        caddy_env["AETHER_V2_MODEL_FIXTURE_INSTANCE"] = instance
    ca = run / "caddy-data/pki/authorities/local/root.crt"
    pg_options = f"-h {LOOP} -p {PG} -c logging_collector=off"
    if fixture:
        pg_options += f" -c aetherhub.local_model_fixture={instance}"
    pgdata = run / "pgdata"
    pg_run = postgres_path(run)
    pg_ctl = postgres_path(tool["pg_ctl"])
    initdb = postgres_path(tool["initdb"])
    pg_share = postgres_path(tool["postgres"].parent.parent / "share")

    with ExitStack() as processes:
        def start(name, command, cwd=run, settings=env):
            log = processes.enter_context((run / f"{name}.log").open("ab"))
            child = subprocess.Popen(command, cwd=cwd, env=settings, stdout=log, stderr=subprocess.STDOUT,
                                     stdin=subprocess.DEVNULL, creationflags=subprocess.CREATE_NEW_PROCESS_GROUP)
            processes.callback(clear_stop, child)
            return child

        def start_core(registration):
            core = start("core", [binary], settings=core_env | {"CORE_PUBLIC_REGISTRATION": registration})
            wait_for(LOOP, API, core, path="/api/capabilities")
            return core

        for port in (1, PG, SMTP, INBOX, API) + (() if fixture else (ASSIST, STUDIO)):
            available(LOOP, port)
        available(*HTTPS)
        web_alive = watch_web(processes, args.web_pid, env)
        if not pgdata.exists():
            with (run / "initdb.log").open("ab") as log:
                subprocess.run(
                    [initdb, "-D", "pgdata", "-L", pg_share, "-U", pg_account, "--pwfile=postgres.key",
                     "--auth=scram-sha-256", "--encoding=UTF8", "--locale=C", "--no-instructions"],
                    cwd=pg_run, env=env, check=True, stdout=log, stderr=log)
        if not (pgdata / "PG_VERSION").is_file():
            raise RuntimeError("Local PostgreSQL initialization was incomplete. Keep this directory for diagnosis.")
        # Refuse to attach to an already running instance, even for the same directory.
        if (pgdata / "postmaster.pid").exists():
            raise RuntimeError("Local PostgreSQL has a postmaster.pid. Inspect that instance before restarting.")
        with (run / "pgctl.log").open("ab") as log:
            subprocess.run([pg_ctl, "-D", "pgdata", "-l", "postgres.log", "-o", pg_options,
                            "-w", "-t", "20", "start"], cwd=pg_run, env=env, check=True, stdout=log, stderr=log)
        processes.callback(postgres_stop, pg_run, pg_ctl, env)
        database_tool = [sys.executable, "-B", DEPLOY / "aetherhub-v2-create-database.py", tool["libpq"]]

        def verify_fixture_database():
            smoke.postgres_scram(PG, pg_account)
            role = subprocess.check_output([*database_tool, "--verify-model-fixture", instance],
                                           input=pg_password.encode("ascii"), cwd=run, env=env, timeout=5)
            value = role.decode("ascii").strip()
            if value != pg_account:
                raise RuntimeError("The authenticated PostgreSQL role does not match the fixture profile.")
            return value

        database_command = list(database_tool)
        if fixture:
            database_command += ["--model-fixture", instance]
        elif args.action in ("infra", "verify"):
            database_command += ["--offline-check"]
        subprocess.run(database_command,
                       input=pg_password.encode("ascii"), cwd=run, env=env, check=True)
        mail = start("mailpit", [tool["mailpit"], "--database", "mail.sqlite", "--listen", f"{LOOP}:{INBOX}",
                                 "--smtp", f"{LOOP}:{SMTP}", "--smtp-allowed-recipients", r"(?i)@example[.]test$",
                                 "--disable-version-check", "--smtp-disable-rdns", "--block-remote-css-and-fonts"])
        wait_for(LOOP, SMTP, mail)
        wait_for(LOOP, INBOX, mail, path="/api/v1/messages")
        smoke = load_smoke()
        smoke.CA = ca
        smoke.ORIGIN, smoke.CORE, smoke.INBOX = ORIGIN, f"http://{LOOP}:{API}", f"http://{LOOP}:{INBOX}"
        smoke.WEB_PORT = WEB
        if args.action == "infra":
            processes.enter_context(smoke.gateway_fixtures(gateway))
            caddy = start("caddy", [tool["caddy"], "run", "--config", caddy_config,
                                    "--adapter", "caddyfile"], cwd=DEPLOY, settings=caddy_env)
            wait_for(*HTTPS, caddy, ca=ca, path="/api/capabilities")
            smoke.infrastructure(PG, SMTP)
            return
        agents = None
        if not fixture:
            agents = start("agents", [tool["agents"], "-B", "-m", "uvicorn", "app:app", "--host", LOOP, "--port", str(ASSIST),
                                      "--no-access-log"], cwd=AGENTS, settings=agents_environment(tool["agents"], env, internal))
            wait_for(LOOP, ASSIST, agents, path="/healthz")
        core = start_core("0" if args.registration_closed else "1")
        caddy = start("caddy", [tool["caddy"], "run", "--config", caddy_config, "--adapter", "caddyfile"],
                      cwd=DEPLOY, settings=caddy_env)
        wait_for(*HTTPS, caddy, ca=ca, path="/api/capabilities")
        smoke.auth_capabilities(smoke.browser(), signup=not args.registration_closed, gpu=not fixture)
        smoke.anonymous_downloads(smoke.browser())
        if fixture:
            fixture_health(instance, ca)
        if args.action == "up":
            expected_pids = verify_listeners(smoke, pgdata, pg_account, mail, core, caddy, agents, args.web_pid, env)
            processes.callback(revoke_instance, INSTANCE_FILE)
            proof_fixture = (build, hashlib.sha256(ca.read_bytes()).hexdigest(), verify_fixture_database) if fixture else None
            expiry = publish_instance(instance, run, ca, env, args.registration_closed, expected_pids, fixture=proof_fixture)
            refresh_at = time.monotonic() + 5
            end = time.monotonic() + args.lifetime_seconds if args.lifetime_seconds else None
            print(f"Instance proof {INSTANCE_FILE.relative_to(PROJECT)}", flush=True)
        print(f"READY instance={instance} {ORIGIN}, Mailpit http://{LOOP}:{INBOX}, Web upstream {LOOP}:{WEB}", flush=True)
        print(f"Runtime {run.relative_to(PROJECT)}", flush=True)
        if args.action == "verify":
            if fixture:
                verify_listeners(smoke, pgdata, pg_account, mail, core, caddy, agents, None, env)
                verify_fixture_database()
                smoke.verify_model_fixture()
                return
            if args.registration_closed:
                smoke.closed_profile()
                return
            if args.lockout:
                locked = smoke.exhaust_email_attempts()
                clear_stop(core)
                start_core("0")
                smoke.lockout_after_restart(locked)
                return
            # Stop only the assistant child owned by this verification run to
            # exercise a real template transport failure against an unchanged wallet.
            smoke.open_profile(stop_assistant=lambda: clear_stop(agents))
            return
        while not (run / STOP_REQUEST).exists():
            if end is not None and time.monotonic() >= end:
                break
            web_alive()
            if any(process is not None and process.poll() is not None for process in (mail, agents, core, caddy)):
                raise RuntimeError("A local service exited. Inspect this run's logs.")
            if time.monotonic() >= refresh_at:
                expiry = publish_instance(instance, run, ca, env, args.registration_closed, expected_pids, expiry, proof_fixture)
                refresh_at = time.monotonic() + 5
            time.sleep(0.25)
    print("Stopped isolated local-dev services.", flush=True)


def main():
    global BASE, INSTANCE_FILE, HTTPS, ORIGIN, PG, SMTP, INBOX, API, WEB, ASSIST, STUDIO
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("up", "stop", "verify", "infra"))
    parser.add_argument("--go", type=Path)
    parser.add_argument("--agents-python", type=Path)
    parser.add_argument("--module-proxy", type=Path, default=CORE / ".aether/mod/cache/download")
    parser.add_argument("--registration-closed", action="store_true")
    parser.add_argument("--model-fixture", action="store_true")
    parser.add_argument("--web-pid", type=int)
    parser.add_argument("--lifetime-seconds", type=int)
    args = parser.parse_args()
    args.lockout = False
    sys.dont_write_bytecode = True
    if args.action == "verify" and args.registration_closed:
        parser.error("verify exercises both registration settings.")
    if args.web_pid is not None and (args.action != "up" or not 0 < args.web_pid < 2**32):
        parser.error("--web-pid requires up and an explicit positive Windows PID.")
    if args.lifetime_seconds is not None and (args.action != "up" or not 1 <= args.lifetime_seconds <= 3600):
        parser.error("--lifetime-seconds requires up and a value from 1 to 3600.")
    if args.model_fixture:
        if args.action == "infra" or args.registration_closed:
            parser.error("The model fixture uses a dedicated up, verify or stop profile with invite registration.")
        BASE = DEPLOY / ".aether/v2-model-fixture"
        INSTANCE_FILE = BASE / "e2e-instance.json"
        HTTPS, PG, SMTP, INBOX, API, WEB = ("127.0.0.3", 57643), 57632, 57625, 57685, 57680, 57681
        ORIGIN = f"https://{HTTPS[0]}:{HTTPS[1]}"
        ASSIST = STUDIO = None
        if args.action == "up" and args.lifetime_seconds is None:
            args.lifetime_seconds = 1800
    elif args.action in ("infra", "verify"):
        BASE = DEPLOY / ".aether/v2-offline-check"
        HTTPS, PG, SMTP, INBOX, API, WEB, ASSIST, STUDIO = ("127.0.0.2", 58443), 58432, 58425, 58825, 58880, 58881, 58882, 58883
        ORIGIN = f"https://{HTTPS[0]}:{HTTPS[1]}"
    # A byte-range lock serializes actions that share one runtime root and fixed ports.
    if BASE.resolve() != BASE:
        raise RuntimeError("The 2.0 runtime root must be a real directory under deploy.")
    dev = BASE / "local-dev"
    if args.action == "stop":
        if args.model_fixture:
            try:
                proof = json.loads(INSTANCE_FILE.read_text(encoding="utf-8"))
            except FileNotFoundError:
                raise RuntimeError("No active model fixture proof. The foreground owner can stop a starting instance.") from None
            marker = proof.get("instance", "")
            if (proof.get("model_fixture") is not True or proof.get("origin") != ORIGIN
                    or not re.fullmatch("[0-9a-f]{32}", marker)
                    or datetime.fromisoformat(proof["expires_at"]) <= datetime.now(timezone.utc)):
                raise RuntimeError("Use the foreground owner to stop this model fixture without a current proof.")
            dev = BASE / f"run-{marker}"
        if dev.resolve() != dev or not (dev / ".private-runtime").is_file():
            raise RuntimeError("No local-dev runtime was initialized by this launcher.")
        try:
            (dev / STOP_REQUEST).open("x").close()
        except FileExistsError:
            pass
        print("Stop requested; wait for the foreground launcher to finish.")
        return 0
    BASE.mkdir(parents=True, exist_ok=True)
    with (BASE / "profile.lock").open("a+b") as lock:
        try:
            lock.seek(0)
            msvcrt.locking(lock.fileno(), msvcrt.LK_NBLCK, 1)
        except OSError:
            raise RuntimeError("Another isolated 2.0 profile already owns the local ports.") from None
        instance = secrets.token_hex(16)
        if args.model_fixture:
            run = BASE / f"run-{instance}"
        else:
            run = dev if args.action == "up" else BASE / f"{args.action}-{uuid4().hex[:12]}"
        private_runtime(run)
        if args.action == "up":
            (run / STOP_REQUEST).unlink(missing_ok=True)
            revoke_instance(INSTANCE_FILE)
        print(f"Preparing {run.relative_to(PROJECT)}", flush=True)
        tool = paths(args)
        launch(args, run, tool, instance)
        if args.action == "verify" and not args.model_fixture:
            # The open suite exhausts Core's real source rate limit. Keep the
            # closed-registration SMTP cases in their own fresh profile.
            args.registration_closed = True
            closed = BASE / f"verify-closed-{uuid4().hex[:12]}"
            private_runtime(closed)
            print(f"Preparing {closed.relative_to(PROJECT)}", flush=True)
            launch(args, closed, tool)
            args.registration_closed = False
            args.lockout = True
            lockout = BASE / f"verify-lockout-{uuid4().hex[:12]}"
            private_runtime(lockout)
            print(f"Preparing {lockout.relative_to(PROJECT)}", flush=True)
            launch(args, lockout, tool)
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        print("Stopped isolated services.")
    except subprocess.CalledProcessError as error:
        sys.exit(f"Local tool exited {error.returncode}; inspect this run's log.")
    except RuntimeError as error:
        sys.exit(str(error))
