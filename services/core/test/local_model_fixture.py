"""Start or verify the isolated Windows model fixture with local tools only."""
import argparse
from contextlib import ExitStack, contextmanager
import ctypes
import hashlib
import http.client
from http.cookies import SimpleCookie
import json
import os
from pathlib import Path
import re
import secrets
import socket
import subprocess
import time


CORE = Path(__file__).resolve().parents[1]
ROOT = CORE / ".aether/local-model-fixture"
LOOP = "127.0.0.1"
ORIGIN = "https://127.0.0.3:57643"
API, PG, SMTP, INBOX = 57680, 57632, 57625, 57685
ACCOUNT = "local-model-fixture"
MODEL_KEY = "aetherhub-synthetic-model-fixture-v1"
MODELS = ["gpt-fixture", "gemini-fixture", "claude-fixture", "general-fixture"]
HEADER = "X-Aether-Local-Model-Fixture"
SERVICES = "/api/model-services"
INFERENCE = "/api/model-inference"


def short_path(path):
    result = ctypes.create_unicode_buffer(32768)
    size = ctypes.windll.kernel32.GetShortPathNameW(str(path), result, len(result))
    if not 0 < size < len(result) or not result.value.isascii():
        raise RuntimeError("PostgreSQL 16 requires an ASCII short path for the tool and isolated runtime")
    return Path(result.value)


@contextmanager
def postgres(dll, dsn):
    with os.add_dll_directory(str(dll.parent)):
        lib = ctypes.CDLL(str(dll))
    P, S, I = ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int
    for name, params, result in (
        ("PQconnectdb", [S], P), ("PQstatus", [P], I), ("PQfinish", [P], None),
        ("PQexec", [P, S], P), ("PQresultStatus", [P], I), ("PQntuples", [P], I),
        ("PQnfields", [P], I), ("PQgetvalue", [P, I, I], S), ("PQclear", [P], None),
    ):
        function = getattr(lib, name)
        function.argtypes, function.restype = params, result
    conn = lib.PQconnectdb(dsn.encode("ascii"))

    def sql(statement):
        result = lib.PQexec(conn, statement.encode("ascii"))
        try:
            status = lib.PQresultStatus(result)
            if status == 1:
                return []
            if status != 2:
                raise RuntimeError("Isolated PostgreSQL rejected a verification query")
            return [tuple(lib.PQgetvalue(result, row, col).decode("utf-8")
                          for col in range(lib.PQnfields(result)))
                    for row in range(lib.PQntuples(result))]
        finally:
            lib.PQclear(result)

    try:
        if lib.PQstatus(conn) != 0:
            raise RuntimeError("Could not authenticate to isolated PostgreSQL")
        yield sql
    finally:
        lib.PQfinish(conn)


def request(port, method, path, body=None, headers=None):
    conn = http.client.HTTPConnection(LOOP, port, timeout=8)
    try:
        conn.request(method, path, None if body is None else json.dumps(body),
                     {"Content-Type": "application/json", **(headers or {})})
        response = conn.getresponse()
        raw = response.read()
        return response.status, json.loads(raw) if raw else None, response.headers
    finally:
        conn.close()


def wait_http(port, path, child, instance=None):
    deadline = time.monotonic() + 20
    while time.monotonic() < deadline and child.poll() is None:
        try:
            status, _, headers = request(port, "GET", path)
            if status == 200 and headers.get(HEADER) == instance:
                return
        except (OSError, http.client.HTTPException):
            pass
        time.sleep(0.2)
    raise RuntimeError(f"Readiness or instance proof failed at loopback port {port}")


def expect(result, expected, code=None):
    status, body, _ = result
    actual = body.get("error", {}).get("code") if isinstance(body, dict) else None
    if status != expected or (code is not None and actual != code):
        raise AssertionError(f"HTTP {status} ({actual}), expected {expected} ({code})")
    return body


def browser(gateway, instance, source_ip=LOOP):
    def call(method, path, body=None, cookie="", **headers):
        result = request(API, method, path, body, {
            "Origin": ORIGIN, "X-Aether-Client-IP": source_ip, "X-Aether-Registration-Auth": gateway,
            **({"Cookie": cookie} if cookie else {}), **headers,
        })
        assert result[2].get(HEADER) == instance
        return result
    return call


def login(call, mailbox, invite=None):
    challenge = expect(call("POST", "/api/auth/email/start", {"email": mailbox}), 202)
    messages = expect(request(INBOX, "GET", "/api/v1/messages"), 200)["messages"]
    message = next(m["ID"] for m in messages if any(recipient["Address"] == mailbox for recipient in m["To"]))
    mail = expect(request(INBOX, "GET", "/api/v1/message/" + message), 200)
    code = re.search(r"sign-in code is ([0-9]{6})\.", mail["Text"])[1]
    payload = {"email": mailbox, "code": code, "challenge_id": challenge["challenge_id"]}
    if invite:
        expect(call("POST", "/api/auth/email/verify", payload), 400, "invite_required")
        payload["invite_code"] = invite
    verified = call("POST", "/api/auth/email/verify", payload)
    session = expect(verified, 200)
    cookie = SimpleCookie(verified[2]["Set-Cookie"])["__Host-aetherhub_session"]
    assert cookie["secure"] and cookie["httponly"] and cookie["path"] == "/"
    assert not cookie["domain"] and "session_token" not in session
    assert session["new_account"] is bool(invite)
    if invite:
        assert session["balance_points"] == 30
    return cookie.key + "=" + cookie.value


def verify(call, call_platform, query):
    expect(call("POST", "/api/auth/email/start", {"email": "outside@example.invalid"}), 400, "invalid_email")
    operator = login(call, "operator@example.test")
    a, b = [login(call, f"{name}@example.test",
                  expect(call("POST", "/api/owner/invites", {}, operator), 201)["code"])
            for name in ("member-a", "member-b")]
    expect(call("POST", "/api/owner/invites", {}, a), 403, "wallet_owner_required")
    expect(call("GET", SERVICES), 401)
    listing = expect(call("GET", SERVICES, cookie=a), 200)
    assert listing["available"] and listing["transport_available"] and listing["inference_available"]
    assert not listing["platform_manage_available"] and not listing["items"]
    print("PASS real Mailpit + email-cookie + two ordinary invited accounts")

    create = {"name": "本机模拟", "provider_kind": "hops", "api_key": MODEL_KEY}
    expect(call("POST", SERVICES, {**create, "api_key": "rejected-key-canary"}, a), 400)
    expect(call("POST", SERVICES, {**create, "base_url": "https://127.0.0.1/v1"}, a), 400)
    expect(call("POST", SERVICES, create, a, Origin="https://127.0.0.2:56443"), 403, "origin_forbidden")
    expect(call("POST", SERVICES, create, a, **{"Node-Lease": "synthetic"}), 400)
    svc = expect(call("POST", SERVICES, create, a), 201)
    path = f"{SERVICES}/{svc['id']}"
    expect(call("GET", path, cookie=b), 404)
    expect(call("GET", "/api/platform/model-services", cookie=a), 404)
    expect(call("POST", "/api/platform/model-services", create, a), 404)
    expect(call("POST", path + "/connection", {"revision": 1, "consent": False}, a), 400, "model_consent_required")
    expect(call("POST", path + "/connection", {"revision": 1, "consent": True}, b), 404)
    probe = expect(call("POST", path + "/connection", {"revision": 1, "consent": True}, a), 200)
    assert probe["models"] == MODELS and probe["status"] == "reachable"
    other = expect(call("POST", SERVICES, {**create, "provider_kind": "deepseek"}, a), 201)
    expect(call("POST", f"{SERVICES}/{other['id']}/connection", {"revision": 1, "consent": True}, a),
           409, "model_provider_origin_unapproved")
    for model in MODELS:
        svc = expect(call("POST", path + "/models", {"revision": svc["revision"], "name": model, "model": model}, a), 201)
    assert MODEL_KEY not in json.dumps(svc) and svc["credential_configured"]
    print("PASS preset allowlist, fixed synthetic key, real registry and four selectable models")

    def attempt(model, turns):
        return {
            "purpose": "chat", "consent": True,
            "idempotency_key": f"mi_{int(time.time() * 1000):012x}{secrets.token_hex(18)}",
            "model_service": {"scope": "personal", "service_id": svc["id"], "model_id": model["id"],
                              "revision": svc["revision"]},
            "messages": [{"role": "assistant" if index % 2 else "user", "content": text}
                         for index, text in enumerate(turns)],
        }

    prompt = "local-fixture-private-prompt-canary"
    title = "local-fixture-private-title-canary"
    models = {model["model"]: model for model in svc["models"]}
    first = attempt(models[MODELS[0]], [prompt])
    expect(call("POST", INFERENCE, {**first, "consent": False}, a), 400, "model_consent_required")
    expect(call("POST", INFERENCE, {**first, "model_service": {**first["model_service"], "revision": 1}}, a),
           409, "model_revision_conflict")
    expect(call("POST", INFERENCE, first, b), 404)
    response = expect(call("POST", INFERENCE, first, a), 200)
    answer = response["text"]
    assert answer == f"[AetherHub 本机模拟] {MODELS[0]} · 第 1 轮"
    assert response["usage"]["total_tokens"] == 18 and response["wallet_points_charged"] == 0
    expect(call("POST", INFERENCE, first, a), 409, "model_dispatch_used")
    first_status = f"{INFERENCE}/{first['idempotency_key']}"
    assert expect(call("GET", first_status, cookie=a), 200)["status"] == "confirmed"
    expect(call("GET", first_status, cookie=b), 404)
    expect(call("GET", path + "/usage", cookie=b), 404)
    follow = attempt(models[MODELS[0]], [prompt, answer, "local-fixture-private-followup-canary"])
    assert "第 2 轮" in expect(call("POST", INFERENCE, follow, a), 200)["text"]
    for model in MODELS[1:]:
        assert model in expect(call("POST", INFERENCE, attempt(models[model], [prompt]), a), 200)["text"]
    unknown = attempt(models[MODELS[0]], ["/fixture-outcome-unknown"])
    expect(call("POST", INFERENCE, unknown, a), 502, "model_inference_outcome_unknown")
    status = f"{INFERENCE}/{unknown['idempotency_key']}"
    assert expect(call("GET", status, cookie=a), 200) == {"status": "unknown", "wallet_points_charged": 0}
    expect(call("POST", INFERENCE, unknown, a), 409, "model_dispatch_used")
    receipts = expect(call("GET", path + "/usage", cookie=a), 200)["items"]
    assert len(receipts) == 5 and all(item["wallet_points_charged"] == 0 for item in receipts)
    peer_svc = expect(call("POST", SERVICES, create, b), 201)
    peer_path = f"{SERVICES}/{peer_svc['id']}"
    peer_svc = expect(call("POST", peer_path + "/models",
                           {"revision": 1, "model": MODELS[0], "name": MODELS[0]}, b), 201)
    test_key = attempt(models[MODELS[0]], [prompt])["idempotency_key"]
    test_input = {"model_id": peer_svc["models"][0]["id"], "revision": peer_svc["revision"],
                  "consent": True, "text": "/fixture-outcome-unknown", "idempotency_key": test_key}
    expect(call("POST", peer_path + "/test", test_input, b), 502, "model_inference_outcome_unknown")
    assert expect(call("GET", "/api/session", cookie=a), 200)["balance_points"] == 30
    expect(call("GET", "/api/chat/capabilities", cookie=a), 404)
    primary = call("GET", "/api/chat/primary-device", cookie=a)
    assert expect(primary, 200) == {"node_id": None, "status": "unbound"}
    assert primary[2].get("X-Chat-Primary-Device") == "required"
    expect(call("POST", "/api/chat/conversations", {"title": title}, a), 400)
    expect(call("POST", "/api/chat/conversations?assistant=gpt", {"title": title, "operation_id": "fixture-create"}, a),
           409, "chat_primary_required")
    expect(call("GET", "/api/chat/conversations?assistant=gpt", cookie=a), 409, "chat_primary_required")
    expect(call("DELETE", "/api/session", cookie=a), 204)
    expect(call("POST", INFERENCE, first, a), 401)
    print("PASS four model replies, context across two turns, scope, consent, duplicate, unknown, usage, logout")

    assert query("SELECT state, count(*) FROM core_model_dispatches GROUP BY state ORDER BY state") == [
        ("confirmed", "5"), ("unknown", "2")]
    assert query("SELECT count(*) FROM core_chat_conversations") == [("0",)]
    assert query("SELECT count(*) FROM core_runs") == [("0",)]
    assert query("SELECT count(*) FROM core_model_services WHERE octet_length(credential_envelope) > 29") == [("3",)]
    assert query("SELECT count(*) FROM core_model_services WHERE position(decode("
                 f"'{MODEL_KEY.encode().hex()}', 'hex') in credential_envelope) > 0") == [("0",)]
    markers = [prompt, title, answer, follow["messages"][-1]["content"], MODEL_KEY, "/fixture-outcome-unknown",
               "rejected-key-canary", first["idempotency_key"], unknown["idempotency_key"], test_key]
    markers += verify_platform(call_platform, operator)
    # Query each public table through PostgreSQL. No raw rows are printed or saved.
    for (table,) in query("SELECT quote_ident(tablename) FROM pg_tables WHERE schemaname = 'public'"):
        rows = query(f"SELECT row_to_json(t)::text FROM public.{table} t")
        assert all(marker not in row[0] for marker in markers for row in rows)
    print("PASS ciphertext envelopes, PostgreSQL metadata only, zero Core chat/run rows")
    return b, peer_path, test_input, markers


def verify_platform(call, operator):
    platform = "/api/platform/model-services"
    catalog = "/api/platform/model-catalog"
    assert expect(call("GET", catalog, cookie=operator), 200) == {"available": False, "items": []}
    markers = []

    def configure(prefix, cookie, kind, model):
        service = expect(call("POST", prefix, {
            "name": "Local " + kind, "provider_kind": kind, "api_key": MODEL_KEY,
        }, cookie), 201)
        path = f"{prefix}/{service['id']}"
        models = expect(call("POST", path + "/connection", {"revision": 1, "consent": True}, cookie), 200)
        assert models["models"] == [model]
        service = expect(call("POST", path + "/models", {
            "revision": 1, "name": "Local " + model, "model": model,
        }, cookie), 201)
        return {"scope": service["scope"], "service_id": service["id"],
                "model_id": service["models"][0]["id"], "revision": service["revision"]}

    for kind, model, paid_prompt, spent in (
        ("openai", "gpt-fixture", "/fixture-billing-5", 500),
        ("gemini", "gemini-fixture", "/fixture-billing-035", 35),
    ):
        invite = expect(call("POST", "/api/owner/invites", {}, operator), 201)["code"]
        member = login(call, f"platform-{kind}@example.test", invite)
        mine = configure(SERVICES, member, kind, model)
        paid = configure(platform, operator, kind, model)
        price_path = f"{platform}/{paid['service_id']}/models/{paid['model_id']}/pricing"
        new_price = expect(call("PUT", price_path, {
            "revision": 2, "input_minor_per_1k": 100, "output_minor_per_1k": 300,
            "daily_request_limit": 20, "daily_budget_minor": 2500,
        }, operator), 200)
        assert new_price["pricing"]["price_version"] == 1
        paid["revision"] = new_price["revision"]
        public = expect(call("GET", catalog, cookie=member), 200)
        assert public["available"] and MODEL_KEY not in json.dumps(public)
        assert any(item["service_id"] == paid["service_id"] and item["revision"] == paid["revision"]
                   for item in public["items"])

        for selection in (mine, paid):
            is_paid = selection["scope"] == "platform"
            conversation = f"private-fixture-{kind}-{selection['scope']}-canary"
            budget = {"price_version": 1, "max_charge_minor": 1600} if is_paid else {"max_charge_minor": 0}
            auth = expect(call("POST", INFERENCE + "/authorizations", {
                "model_service": selection, "conversation_id": conversation, "consent": True, **budget,
            }, member), 201)
            markers.extend([conversation, auth["id"]])
            history = []
            for n, prompt in enumerate((paid_prompt if is_paid else "local test", "/fixture-long", "follow-up"), 1):
                history.append({"role": "user", "content": prompt})
                key = f"mi_{int(time.time() * 1000):012x}{secrets.token_hex(18)}"
                markers.append(key)
                result = expect(call("POST", INFERENCE, {
                    "model_service": selection, "messages": history, "conversation_id": conversation,
                    "consent": True, "purpose": "chat", "idempotency_key": key,
                    "authorization": {"id": auth["id"], **budget},
                }, member), 200)
                assert model in result["text"] and result["usage"]["source"] == "provider_reported"
                if n == 2:
                    assert len(result["text"].encode()) > 8000
                if is_paid:
                    receipt = expect(call("GET", INFERENCE + "/" + key, cookie=member), 200)
                    assert result["billing"] == receipt["billing"] and "wallet_points_charged" not in result
                    assert result["billing"]["status"] == "settled" and result["billing"]["held_minor"] == 0
                else:
                    assert result["wallet_points_charged"] == 0 and "billing" not in result
                if n == 1 and is_paid:
                    assert result["billing"]["charged_minor"] == spent
                if not is_paid or n == 1:
                    balance = 3000 - spent if is_paid else 3000
                    wallet = expect(call("GET", "/api/wallet", cookie=member), 200)
                    session = expect(call("GET", "/api/session", cookie=member), 200)
                    assert wallet["precision"] == session["precision"] == {
                        "unit": "point_minor", "scale": 100, "balance_minor": balance,
                        "available_minor": balance, "held_minor": 0,
                    }
                history.append({"role": "assistant", "content": result["text"]})
        print(f"PASS {kind}: personal and platform 3-turn chat with 8+ KiB reply and exact {3000-spent} minor balance")
    return markers


def pending_platform_budget(call):
    owner = login(call, "operator@example.test")
    invite = expect(call("POST", "/api/owner/invites", {}, owner), 201)["code"]
    member = login(call, "restart-review@example.test", invite)
    platform = "/api/platform/model-services"
    service = expect(call("POST", platform, {
        "name": "Local review fixture", "provider_kind": "openai", "api_key": MODEL_KEY,
    }, owner), 201)
    path = f"{platform}/{service['id']}"
    service = expect(call("POST", path + "/models", {"revision": 1, "name": "GPT fixture", "model": "gpt-fixture"}, owner), 201)
    model_id = service["models"][0]["id"]
    price = expect(call("PUT", f"{path}/models/{model_id}/pricing", {
        "revision": service["revision"], "input_minor_per_1k": 100, "output_minor_per_1k": 300,
        "daily_request_limit": 10, "daily_budget_minor": 2500,
    }, owner), 200)
    selection = {"scope": "platform", "service_id": service["id"], "model_id": model_id, "revision": price["revision"]}
    budget = {"price_version": price["pricing"]["price_version"], "max_charge_minor": 600}
    conversation = "ordinary-api-restart-review"
    auth = expect(call("POST", INFERENCE + "/authorizations", {
        "model_service": selection, "conversation_id": conversation, "consent": True, **budget,
    }, member), 201)
    key = f"mi_{int(time.time() * 1000):012x}{secrets.token_hex(18)}"
    expect(call("POST", INFERENCE, {
        "purpose": "chat", "consent": True, "model_service": selection, "conversation_id": conversation,
        "idempotency_key": key, "authorization": {"id": auth["id"], **budget},
        "messages": [{"role": "user", "content": "/fixture-outcome-unknown"}],
    }, member), 502, "model_inference_outcome_unknown")
    return member, key


def verify_ordinary_restart(start, config, ordinary, tagged, gateway, instance, query):
    member, key = pending_platform_budget(browser(gateway, instance))
    stop(tagged)
    ordinary_config = config | {"CORE_PLATFORM_MODEL_BILLING_ENABLED": "0"}
    ordinary_config.pop("AETHER_LOCAL_MODEL_FIXTURE_INSTANCE")
    call = browser(gateway, None)
    receipt_path = INFERENCE + "/" + key

    def check_hold(status, held, charged=None):
        receipt = expect(call("GET", receipt_path, cookie=member), 200)
        assert receipt["status"] == "unknown" and "usage" not in receipt and "text" not in receipt
        assert receipt["billing"] == {"scope": "platform", "status": status, "unit": "point_minor",
                                     "price_version": 1, "held_minor": held, "charged_minor": charged}
        exact = expect(call("GET", "/api/wallet", cookie=member), 200)["precision"]
        assert exact["balance_minor"] == 3000 and exact["available_minor"] == 3000 - held and exact["held_minor"] == held

    first = start("ordinary-before-expiry", ordinary_config, ordinary)
    wait_http(API, "/healthz", first)
    check_hold("pending_review", 600)
    assert expect(call("GET", "/api/platform/model-catalog", cookie=member), 200) == {"available": False, "items": []}
    stop(first)
    key_digest = hashlib.sha256(key.encode("ascii")).hexdigest()
    # Simulate passage of the review window while the API is stopped. Only
    # adjust this fixture row's deadline. The real worker performs all release writes.
    target = f"key_digest = '{key_digest}' AND namespace = 'email-cookie'"
    assert query("UPDATE core_model_dispatches SET release_at = admitted_at + interval '1 microsecond' "
                 f"WHERE {target} AND billing_state = 'pending_review' RETURNING billing_state") == [("pending_review",)]
    ledger = ("SELECT l.kind, l.amount_minor::text FROM core_ledger_entries l JOIN core_model_dispatches d "
              f"USING (namespace,tenant_id) WHERE {target} AND l.kind IN ('freeze','release','charge') ORDER BY l.sequence")
    assert query(ledger) == [("freeze", "600")]
    second = start("ordinary-after-expiry", ordinary_config, ordinary)
    assert second.pid != first.pid
    wait_http(API, "/healthz", second)
    for _ in range(50):
        if query(f"SELECT billing_state FROM core_model_dispatches WHERE {target}") == [("released",)]:
            break
        time.sleep(0.1)
    check_hold("released", 0, 0)
    assert query(ledger) == [("freeze", "600"), ("release", "600")]
    stop(second)
    print(f"PASS ordinary API restart PID {first.pid}->{second.pid}: automatic expiry returned 600 minor, no charge or replay")


def run(args):
    for port in (API, PG, SMTP, INBOX):
        with socket.socket() as sock:
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE, 1)
            sock.bind((LOOP, port))
    instance = secrets.token_hex(16)
    work = ROOT / instance
    work.mkdir(parents=True)
    tmp = work / "tmp"
    tmp.mkdir()
    env = {name: os.environ[name] for name in ("SYSTEMROOT", "WINDIR", "SYSTEMDRIVE", "COMSPEC", "PATHEXT")
           if name in os.environ}
    env |= {"TEMP": str(tmp), "TMP": str(tmp), "PATH": str(Path(env["SYSTEMROOT"]) / "System32")}
    go_env = env | {
        "GIN_MODE": "release", "GOTOOLCHAIN": "local", "GOENV": "off", "GOWORK": "off",
        "GOTELEMETRY": "off", "GOTELEMETRYDIR": str(work / "telemetry"), "GOTMPDIR": str(tmp),
        "GOPROXY": "off", "GOSUMDB": "off", "CGO_ENABLED": "0", "GOPATH": str(CORE / ".aether/gopath"),
        "GOMODCACHE": str(CORE / ".aether/mod"), "GOCACHE": str(CORE / ".aether/cache"),
    }
    binaries = ROOT
    if args.batch4:
        binaries = work
        with (work / "build.log").open("wb") as log:
            for name, target, flags in (
                    ("local-model-fixture.exe", "./cmd/local-model-fixture", ["-tags=aetherhub_local_model_fixture"]),
                    ("core-ordinary.exe", "./cmd/api", []),
                    ("account-hash.exe", "../../deploy/aetherhash.go", [])):
                subprocess.run([args.go.resolve(strict=True), "build", "-mod=readonly", "-buildvcs=false", "-trimpath",
                                *flags, "-o", binaries / name, target], cwd=CORE, env=go_env,
                               stdout=log, stderr=subprocess.STDOUT, check=True, timeout=420)
    pg_bin, mailpit = short_path(args.pg_bin.resolve(strict=True)), args.mailpit.resolve(strict=True)
    pg_work, pg_share = short_path(work), short_path(pg_bin.parent / "share")
    password = "fixture_" + secrets.token_hex(16)
    (work / "pg.key").write_text(password, encoding="ascii")
    for filename in ("gateway.key", "email-code.key", "model.key"):
        (work / filename).write_text(secrets.token_hex(32), encoding="ascii")
    gateway = (work / "gateway.key").read_text(encoding="ascii")
    hash_result = subprocess.run([binaries / "account-hash.exe"], input=b"aetherhub-offline-fixture-operator",
                                 cwd=work, env=env, check=True, capture_output=True)
    (work / "accounts.json").write_text(json.dumps([{
        "username": ACCOUNT, "tenant_id": ACCOUNT, "display_name": "Local Model Fixture",
        "password_hash": hash_result.stdout.decode("ascii").strip(),
    }]), encoding="ascii")
    db = f"postgres://aether_model_fixture:{password}@{LOOP}:{PG}"
    dsn = db + "/aetherhub_v2?sslmode=disable"
    config = env | {
        "DATABASE_URL": dsn, "AETHER_LOCAL_MODEL_FIXTURE_INSTANCE": instance, "GIN_MODE": "release",
        "CORE_ADDR": f"{LOOP}:{API}", "PLATFORM_ORIGIN": ORIGIN, "CORE_MODE": "private",
        "CORE_AUTH_MODE": "email-cookie", "CORE_INLINE_WORKER": "false", "CORE_PUBLIC_REGISTRATION": "1",
        "CORE_ACCOUNTS_FILE": str(work / "accounts.json"), "CORE_WALLET_OWNER_USERNAME": ACCOUNT,
        "CORE_EMAIL_OPERATOR_USERNAME": ACCOUNT, "CORE_EMAIL_OPERATOR_ADDRESS": "operator@example.test",
        "CORE_EMAIL_DELIVERY": "local-smtp", "CORE_EMAIL_LOCAL_SMTP": f"{LOOP}:{SMTP}",
        "CORE_EMAIL_GATEWAY_TRUST_FILE": str(work / "gateway.key"), "CORE_EMAIL_CODE_KEY_FILE": str(work / "email-code.key"),
        "CORE_NODE_ENABLED": "1", "CORE_NODE_GPU_ENABLED": "0", "CORE_NODE_OPERATOR_USERNAME": ACCOUNT,
        "CORE_MODEL_SERVICES_ENABLED": "1", "CORE_MODEL_SERVICE_MASTER_KEY_FILE": str(work / "model.key"),
        "CORE_MODEL_SERVICES_PLATFORM_OWNER_USERNAME": ACCOUNT,
        "CORE_MODEL_SERVICES_TRANSPORT_ENABLED": "0", "CORE_MODEL_SERVICES_INFERENCE_ENABLED": "0",
        "CORE_MODEL_SERVICES_EGRESS_POLICY": "approved-presets-v1", "CORE_MODEL_SERVICES_APPROVED_PRESETS": "hops,openai,gemini",
        "CORE_MODEL_SERVICES_DENIED_CIDRS": "43.142.18.248/32",
    }

    def pg_command(command, *flags):
        with (work / "pgctl.log").open("ab") as log:
            subprocess.run([pg_bin / command, *flags], cwd=pg_work, env=env,
                           stdout=log, stderr=subprocess.STDOUT, check=True, timeout=50)

    with ExitStack() as stack:
        pg_command("initdb.exe", "-D", "pgdata", "-L", pg_share, "-U", "aether_model_fixture",
                   "--pwfile=pg.key", "--auth=scram-sha-256", "--encoding=UTF8", "--locale=C")
        pg_command("pg_ctl.exe", "-D", "pgdata", "-l", "postgres.log", "-w", "-t", "20", "start", "-o",
                   f"-h {LOOP} -p {PG} -c aetherhub.local_model_fixture={instance}")
        stack.callback(pg_command, "pg_ctl.exe", "-D", "pgdata", "-w", "-t", "45", "stop", "-m", "fast")
        with postgres(pg_bin / "libpq.dll", db + "/postgres?sslmode=disable") as query:
            assert query("SELECT DISTINCT auth_method FROM pg_hba_file_rules") == [("scram-sha-256",)]
            query("CREATE DATABASE aetherhub_v2")
            print("PostgreSQL", query("SHOW server_version")[0][0])

        def go_regression(log_name, *filters, extra=None):
            with (work / log_name).open("wb") as log:
                subprocess.run(
                    [args.go.resolve(strict=True), "test", "-mod=readonly", "-buildvcs=false", "-count=1", "-v",
                     "./internal/core", *filters],
                    cwd=CORE, check=True, stdout=log, stderr=subprocess.STDOUT, timeout=420,
                    env=go_env | {
                        "CORE_TEST_DATABASE_URL": db + "/postgres?sslmode=disable",
                        "CORE_EMAIL_TEST_DATABASE_URL": dsn,
                    } | (extra or {}))

        def start(name, settings, *command):
            log = stack.enter_context((work / f"{name}.log").open("ab"))
            child = subprocess.Popen(command, cwd=work, env=settings, stdout=log, stderr=subprocess.STDOUT,
                                     stdin=subprocess.DEVNULL, creationflags=subprocess.CREATE_NEW_PROCESS_GROUP)
            stack.callback(stop, child)
            return child

        mail = start("mailpit", env, mailpit, "--database", "mail.sqlite", "--listen", f"{LOOP}:{INBOX}",
                     "--smtp", f"{LOOP}:{SMTP}", "--smtp-allowed-recipients", r"(?i)@example[.]test$",
                     "--disable-version-check", "--smtp-disable-rdns", "--block-remote-css-and-fonts")
        wait_http(INBOX, "/api/v1/messages", mail)
        if args.go and not args.serve and not args.batch4:
            go_regression("go-mailpit.log", "-run", "^TestPostgresEmailMailpitDeliveryFence$", extra={
                "CORE_TEST_MAILPIT_SMTP": f"{LOOP}:{SMTP}",
                "CORE_TEST_MAILPIT_INBOX": f"http://{LOOP}:{INBOX}",
            })
            print("PASS native PostgreSQL and Mailpit delivery fence")
        fixture = binaries / "local-model-fixture.exe"
        if not args.serve and not args.batch4:
            for name, invalid in (
                ("wrong-db-instance", {"AETHER_LOCAL_MODEL_FIXTURE_INSTANCE": secrets.token_hex(16)}),
                ("gateway-crossover", {"PLATFORM_ORIGIN": "https://127.0.0.2:56443"}),
                ("wrong-listen", {"CORE_ADDR": f"0.0.0.0:{API}"}),
                ("real-transport", {"CORE_MODEL_SERVICES_TRANSPORT_ENABLED": "1"}),
            ):
                assert start(name, config | invalid, fixture).wait(timeout=12) == 1
            with postgres(pg_bin / "libpq.dll", dsn) as query:
                assert query("SELECT to_regclass('core_namespaces') IS NULL") == [("t",)]
            print("PASS tagged entry rejects other PostgreSQL instance, QA origin, public listener and real transport")
        child = start("core", config, fixture)
        wait_http(API, "/healthz", child, instance)
        print(f"READY instance={instance} Core={LOOP}:{API} PostgreSQL={LOOP}:{PG} Mailpit={LOOP}:{INBOX}", flush=True)
        if args.batch4:
            with postgres(pg_bin / "libpq.dll", dsn) as query:
                verify_ordinary_restart(start, config, binaries / "core-ordinary.exe", child, gateway, instance, query)
            go_regression("go-batch4.log", "-run",
                          "^TestPostgres(PlatformBillingWalletAuthorizationAndRecovery|ChatHistoryBindingPersistsWithoutContent)$")
            print("PASS targeted native PostgreSQL billing, cancellation and chat relay regression")
            return
        if args.serve:
            while child.poll() is None and mail.poll() is None:
                time.sleep(1)
            raise RuntimeError("A fixture process exited")

        call = browser(gateway, instance)
        with postgres(pg_bin / "libpq.dll", dsn) as query:
            peer, peer_path, test_input, markers = verify(call, browser(gateway, instance, "127.0.0.2"), query)
        stop(child)
        child = start("fixture-restart", config, fixture)
        wait_http(API, "/healthz", child, instance)
        status = f"{INFERENCE}/{test_input['idempotency_key']}"
        assert expect(call("GET", status, cookie=peer), 200)["status"] == "unknown"
        expect(call("POST", peer_path + "/test", test_input, peer), 409, "model_dispatch_used")
        stop(child)
        print("PASS managed model test remains unknown and cannot be resent after restart")
        ordinary = ROOT / "core-ordinary.exe"
        assert b"aetherhub-synthetic-model-fixture-v1" not in ordinary.read_bytes()
        child = start("ordinary", config, ordinary)
        wait_http(API, "/healthz", child)
        sealed = expect(browser(gateway, None)("GET", SERVICES, cookie=peer), 200)
        assert sealed["available"] and not sealed["transport_available"] and not sealed["inference_available"]
        expect(browser(gateway, None)("POST", INFERENCE, {}, peer), 503, "model_inference_unavailable")
        stop(child)
        for log in work.glob("*.log"):
            data = log.read_bytes()
            assert all(marker.encode("utf-8") not in data for marker in markers)
        print("PASS ordinary binary contains no fixture key, stays sealed with fixture env, and emits no proof header")
        print("PASS synthetic chat, title, outcome, keys and raw idempotency keys absent in logs")
        print("SHA256 fixture", hashlib.sha256(fixture.read_bytes()).hexdigest())
        print("SHA256 ordinary", hashlib.sha256(ordinary.read_bytes()).hexdigest())
        if args.go:
            go_regression("go-postgres.log", "-run", "^TestPostgres", "-skip", "^TestPostgresEmailMailpitDeliveryFence$")
            print("PASS native PostgreSQL regression suite")


def stop(child):
    if child.poll() is None:
        child.terminate()
        child.wait(timeout=8)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--pg-bin", type=Path, required=True)
    parser.add_argument("--mailpit", type=Path, required=True)
    parser.add_argument("--go", type=Path, help="also run the existing native PostgreSQL regression tests")
    parser.add_argument("--serve", action="store_true", help="keep the isolated Core, PostgreSQL and Mailpit up until Ctrl+C")
    parser.add_argument("--batch4", action="store_true", help="run targeted billing, history and ordinary API restart checks")
    try:
        args = parser.parse_args()
        if args.batch4 and (not args.go or args.serve):
            parser.error("--batch4 requires --go and cannot be combined with --serve")
        run(args)
    except KeyboardInterrupt:
        pass
