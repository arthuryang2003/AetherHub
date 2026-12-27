"""Exercise the local 2.0 gateway and auth without writing or printing credentials."""
import argparse
import concurrent.futures
from contextlib import ExitStack, contextmanager
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Event, Thread
import http.client
import http.cookiejar
import json
import re
import ssl
import smtplib
import socket
import struct
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path

ORIGIN = "https://127.0.0.2:56443"
CORE = "http://127.0.0.1:56880"
INBOX = "http://127.0.0.1:56825"
WEB_PORT = 56881
EMAIL = "/api/auth/email/"
OPERATOR = "operator@example.test"
WINDOWS = "/api/node/downloads/windows"
POLL = "/api/node/chat/poll"
RESULT = "/api/node/chat/result"
PRIMARY = "/api/chat/primary-device"
CONVERSATIONS = "/api/chat/conversations"
PRIMARY_HEADER = "X-Chat-Primary-Device"
FIXTURE_HEADER = "X-Aether-Local-Model-Fixture"
CA = None


def browser(jar=None):
    handlers = [urllib.request.ProxyHandler({}),
                urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=str(CA)))]
    if jar is not None:
        handlers.append(urllib.request.HTTPCookieProcessor(jar))
    return urllib.request.build_opener(*handlers)


def query(client, method, path, body=None, base=None, headers=None):
    base = base or ORIGIN
    request_headers = {"Origin": ORIGIN, **(headers or {})}
    data = None
    if body is not None:
        request_headers["Content-Type"] = "application/json"
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
    return urllib.request.Request(base + path, data, request_headers, method=method)


def request(client, method, path, body=None, base=None, headers=None, timeout=22):
    query_request = query(client, method, path, body, base or ORIGIN, headers)
    try:
        response = client.open(query_request, timeout=timeout)
    except urllib.error.HTTPError as err:
        response = err
    with response:
        raw = response.read()
        typ = response.headers.get_content_type()
        return response.status, json.loads(raw) if raw and typ == "application/json" else None, response.headers


def check(result, status, code=None):
    actual, body, _ = result
    problem = body.get("error") if isinstance(body, dict) else None
    error = problem.get("code", "none") if isinstance(problem, dict) else "none"
    if actual != status or (code is not None and error != code):
        raise AssertionError(f"HTTP {actual} ({error}); expected {status} ({code or 'any'})")
    return body


def address():
    return f"isolated-{uuid.uuid4().hex}@example.test"


def auth_capabilities(client, signup, gpu=True):
    value = check(request(client, "GET", "/api/capabilities"), 200)
    if value.get("invite_required") is not True:
        raise RuntimeError("Core has not advertised the required 2.0 invite-only contract. Local readiness was withheld.")
    if (value.get("auth_mode") != "email-cookie" or value.get("public_registration_available") is not signup
            or value.get("registration_available") is not False or value.get("demo_accounts_enabled") is not False
            or value.get("owned_gpu_available") is not gpu):
        raise RuntimeError("Core capabilities do not match the isolated 2.0 profile.")


def anonymous_downloads(client):
    body = check(request(client, "GET", "/api/node/downloads"), 200)
    if body != {"downloads": [], "internal_test_only": True}:
        raise RuntimeError("Core did not return the anonymous Windows internal-test-only catalog.")
    for method, path in (("GET", WINDOWS), ("GET", WINDOWS + "/terms"), ("POST", WINDOWS + "/consent")):
        if request(client, method, path, {} if method == "POST" else None)[0] not in (401, 403, 404):
            raise RuntimeError(f"Unexpected anonymous response from {method} {path}.")


def challenge(mailbox):
    body = check(request(browser(), "POST", EMAIL + "start", {"email": mailbox},
                         headers={"X-Aether-Client-IP": "203.0.113.10",
                                  "X-Aether-Registration-Auth": "untrusted"}), 202)
    challenge_id = body.pop("challenge_id")
    assert challenge_id.startswith("ech_")
    assert body == {"expires_in": 600, "resend_after": 60, "delivery": "accepted"}
    return challenge_id, body


def inbox_messages(mailbox):
    client = browser()
    index = check(request(client, "GET", "/api/v1/messages", base=INBOX), 200)
    return [msg["ID"] for msg in index.get("messages", []) or []
            if any(to.get("Address") == mailbox for to in (msg.get("To") or []))]


def code_from_mail(mailbox, previous=()):
    client = browser()
    for _ in range(32):
        for message in inbox_messages(mailbox):
            if message in previous:
                continue
            email = check(request(client, "GET", "/api/v1/message/" + message, base=INBOX), 200)
            code = re.search(r"sign-in code is (\d{6})\.", email["Text"])
            if code:
                return code.group(1)
        time.sleep(0.25)
    raise AssertionError("Mailpit did not receive the synthetic address's code")


def verification(mailbox, challenge_id, previous=()):
    return {"challenge_id": challenge_id, "email": mailbox, "code": code_from_mail(mailbox, previous)}


def response_time(value):
    timestamp = re.sub(r"\.(\d{1,9})(?=Z$|[+-]\d\d:\d\d$)",
                       lambda match: "." + match[1][:6].ljust(6, "0"), value)
    return datetime.fromisoformat(timestamp.replace("Z", "+00:00"))


def operator_login():
    previous = set(inbox_messages(OPERATOR))
    payload = verification(OPERATOR, challenge(OPERATOR)[0], previous)
    operator = browser(http.cookiejar.CookieJar())
    data = check(request(operator, "POST", EMAIL + "verify", payload), 200)
    assert not data["new_account"] and "session_token" not in data
    return operator


def issue_invite(operator):
    issued = check(request(operator, "POST", "/api/owner/invites", {}), 201)
    assert re.fullmatch(r"inv_[0-9a-f]{48}", issued["code"])
    ttl = (response_time(issued["expires_at"]) - datetime.now(timezone.utc)).total_seconds()
    assert 23 * 3600 < ttl <= 24 * 3600 + 5
    return issued["code"]


def new_session(client, invite, attempts=1, used_invite=None):
    mailbox = address()
    verify = verification(mailbox, challenge(mailbox)[0])
    if used_invite is None:
        limited = request(client, "POST", EMAIL + "start", {"email": mailbox})
        check(limited, 429, "email_rate_limited")
        assert 1 <= int(limited[2]["Retry-After"]) <= 60
    missing = request(client, "POST", EMAIL + "verify", verify)
    check(missing, 400, "invite_required")
    assert missing[2].get("Set-Cookie") is None
    rejected = request(client, "POST", EMAIL + "verify", {**verify, "invite_code": used_invite or "inv_" + "0" * 48})
    check(rejected, 400, "invalid_invite")
    assert rejected[2].get("Set-Cookie") is None
    if attempts > 1:
        wrong = "000000" if verify["code"] != "000000" else "000001"
        check(request(client, "POST", EMAIL + "verify", {**verify, "code": wrong, "invite_code": invite}), 400, "invalid_code")
    verify["invite_code"] = invite
    jars = [http.cookiejar.CookieJar() for _ in range(attempts)]
    with concurrent.futures.ThreadPoolExecutor(max_workers=len(jars)) as pool:
        answers = list(pool.map(lambda jar: request(browser(jar), "POST", EMAIL + "verify", verify), jars))
    assert sorted(result[0] for result in answers) == [200] + [409] * (len(jars) - 1)
    for answer in answers:
        if answer[0] == 409:
            check(answer, 409, "challenge_used")
    winner = next(i for i, result in enumerate(answers) if result[0] == 200)
    data, response = answers[winner][1:]
    assert data["new_account"] and data["balance_points"] == data["available_points"] == 30
    assert data["unit"] == "points" and not data["demo"] and "session_token" not in data
    assert data["tenant_id"] and data["display_name"]
    # Core uses RFC3339Nano. Python 3.10 only parses microseconds here.
    assert response_time(data["expires_at"]).tzinfo
    cookie = response["Set-Cookie"]
    assert cookie.startswith("__Host-aetherhub_session=")
    assert all(attribute in cookie for attribute in ("Secure", "HttpOnly", "SameSite=Lax", "Path=/"))
    assert "Domain=" not in cookie and "no-store" in response["Cache-Control"]
    assert "no-transform" in response["Cache-Control"]
    for url in (f"https://127.0.0.1:{urllib.parse.urlsplit(ORIGIN).port}/api/session",
                ORIGIN.replace("https:", "http:") + "/api/session"):
        foreign = urllib.request.Request(url)
        jars[winner].add_cookie_header(foreign)
        assert not foreign.has_header("Cookie")
    return browser(jars[winner]), data["tenant_id"], cookie.split(";", 1)[0]


def pair_node(client, session, *, gpu=True):
    device_start = {"name": "Synthetic protocol device", "platform": "windows", "arch": "amd64", "version": "0.2.0"}
    routes = [("/api/node/device/start", device_start), ("/api/node/device/poll", {}), ("/api/node/heartbeat", {})]
    if gpu:
        routes.append(("/api/node/session/claim", {}))
    else:
        check(request(session, "POST", "/api/node/session/claim", {}), 404)
    for route, payload in routes:
        check(request(session, "POST", route, payload), 403, "node_transport_required")
        check(request(client, "POST", route, payload, headers={"Node-Lease": "invalid"}), 403, "node_transport_required")
    check(request(client, "POST", "/api/node/device/start", device_start, headers={"Authorization": "Bearer invalid"}),
          403, "node_transport_required")
    check(request(client, "POST", "/api/node/device/start", device_start, headers={"Sec-Fetch-Site": "same-origin"}),
          403, "node_transport_required")
    pair = check(request(client, "POST", "/api/node/device/start", device_start), 201)
    assert pair["verification_uri"] == ORIGIN + "/?node=pair"
    check(request(session, "POST", "/api/nodes/pair/approve", {"user_code": pair["user_code"]}), 200)
    node = check(request(client, "POST", "/api/node/device/poll", {"device_secret": pair["device_secret"]}), 200)
    return node["node_id"], {"Authorization": "Bearer " + node["node_token"]}


def pair_and_stream(client, session, other):
    node_id, machine = pair_node(client, session)
    heartbeat = {"capabilities": ["livetalking-cuda-v1", "cpu-summary-v1"]}
    check(request(client, "POST", "/api/node/heartbeat", heartbeat, headers=machine), 200)
    assert not check(request(other, "GET", "/api/nodes"), 200)["items"]
    created = check(request(session, "POST", "/api/apps/livetalking/sessions", {"node_id": node_id},
                            headers={"Idempotency-Key": uuid.uuid4().hex}), 201)
    claimed = check(request(client, "POST", "/api/node/session/claim", {}, headers=machine), 200)
    assert claimed["session_id"] == created["id"]
    scoped = {**machine, "Node-Lease": claimed["lease"]}
    gpu = "/api/node/session/" + created["id"]
    app = "/api/app-sessions/" + created["id"]
    check(request(other, "GET", app + "/stream"), 404)
    with session.open(query(session, "GET", app + "/stream", headers={"Accept-Encoding": "gzip"}), timeout=7) as stream:
        assert stream.status == 200
        assert stream.headers.get_content_type() == "application/x-ndjson"
        assert stream.headers["Content-Encoding"] is None and stream.headers["X-Accel-Buffering"] == "no"
        assert "no-store" in stream.headers["Cache-Control"] and "no-transform" in stream.headers["Cache-Control"]
        assert json.loads(stream.readline(1024))["status"] == "STARTING"
        check(request(client, "POST", gpu + "/ready", {}, headers=scoped), 204)
        assert json.loads(stream.readline(1024))["status"] == "READY"
        check(request(session, "POST", "/api/session/refresh"), 200)
        info = check(request(session, "POST", app + "/speak", {"text": "Synthetic relay check"}), 200)
        generation = info["generation"]
        assert json.loads(stream.readline(1024))["generation"] == generation
        oversized = {"type": "audio", "generation": generation, "seq": 1, "data": "A" * (88 * 1024)}
        assert request(client, "POST", gpu + "/chunk", oversized, headers=scoped)[0] in (400, 413)
        check(request(client, "POST", gpu + "/chunk", {**oversized, "data": "AAE="}, headers=scoped), 204)
        event = json.loads(stream.readline(1024))
        assert event["type"] == "audio" and event["data"] == "AAE="
    check(request(session, "POST", app + "/stop", {}), 200)
    print("PASS machine transport boundaries, pairing, account isolation, scoped lease and NDJSON relay (synthetic device)")


def at_size(payload, limit):
    encoded = json.dumps(payload).encode("ascii")
    assert len(encoded) <= limit
    return encoded.ljust(limit, b" ")


def chat_gateway(client, session, other, *, gpu=True):
    first, machine = pair_node(client, session, gpu=gpu)
    second, next_machine = pair_node(client, session, gpu=gpu)
    primary = request(session, "GET", PRIMARY)
    assert check(primary, 200) == {"node_id": None, "status": "unbound"} and primary[2][PRIMARY_HEADER] == "required"
    heartbeat = {"capabilities": ["chat-history-v1"]}

    def beat(credentials, node_id, selected):
        status = check(request(client, "POST", "/api/node/heartbeat", heartbeat, headers=credentials), 200)
        assert status["node_id"] == node_id and status["status"] == "online" and status["chat_primary"] is selected
        assert re.fullmatch(r"cha_[0-9a-f]{64}", status["account_id"])
        return status["account_id"]

    account_id = beat(machine, first, False)
    assert beat(next_machine, second, False) == account_id
    check(request(other, "PUT", PRIMARY, {"node_id": first}), 404)
    bound = request(session, "PUT", PRIMARY, at_size({"node_id": first}, 512))
    assert check(bound, 200) == {"node_id": first, "status": "available"} and bound[2][PRIMARY_HEADER] == "required"
    assert beat(machine, first, True) == account_id
    for route in (POLL, RESULT):
        check(request(session, "POST", route, {}, headers=machine), 403, "node_transport_required")
        for extra in ({"Sec-Fetch-Site": "same-origin"}, {"Sec-Fetch-Mode": "cors"}, {"Sec-Fetch-Synthetic": "1"},
                      {"Node-Lease": "synthetic-lease"}):
            check(request(client, "POST", route, {}, headers=machine | extra), 403, "node_transport_required")
        check(request(client, "POST", route, {}, headers=machine | {"Origin": ORIGIN + ".invalid"}),
              403, "origin_forbidden")
        check(request(client, "POST", route + "?synthetic=1", {}, headers=machine), 403, "node_transport_required")

    guard = {PRIMARY_HEADER: first}
    bare_detail = CONVERSATIONS + "/synthetic-conversation"
    post = {"operation_id": "synthetic-create", "title": "Synthetic title"}
    rename = {"operation_id": "synthetic-rename", "expected_version": 1, "title": "Synthetic title"}
    append = {"operation_id": "synthetic-append", "expected_version": 2,
              "messages": [{"role": "user", "content": "Synthetic message"}]}
    delete = {"operation_id": "synthetic-delete", "expected_version": 3}
    writes = (("POST", CONVERSATIONS, post), ("PATCH", bare_detail, rename),
              ("POST", bare_detail + "/messages", append), ("DELETE", bare_detail, delete))
    for method, route, body, headers, limit in (
            ("POST", POLL, {"wait_seconds": 0}, machine, 128),
            ("POST", RESULT, {}, machine, 2 * 1024 * 1024),
            ("PUT", PRIMARY, {"node_id": first}, {}, 512),
            *((method, route + "?assistant=gpt", body, guard, 256 * 1024) for method, route, body in writes)):
        transport = client if route in (POLL, RESULT) else session
        oversized = request(transport, method, route, at_size(body, limit + 1), headers=headers)
        assert oversized[0] in (400, 413, 502), f"Oversized {method} {route} yielded HTTP {oversized[0]}"
    started = time.monotonic()
    check(request(client, "POST", POLL, at_size({"wait_seconds": 15}, 128), headers=machine), 204)
    elapsed = time.monotonic() - started
    assert 14.5 <= elapsed < 21, "Gateway did not preserve the 15-second chat poll"

    def exchange(pool, method, route, body, operation, status, result):
        pending = pool.submit(request, session, method, route + "?assistant=gpt", body, headers=guard)
        cmd = check(request(client, "POST", POLL, {"wait_seconds": 3}, headers=machine), 200)
        assert cmd["account_id"] == account_id and cmd["assistant"] == "gpt" and cmd["operation"] == operation
        receipt = {"request_id": cmd["request_id"], "result": result}
        if operation == "get":
            assert len(json.dumps(receipt).encode("ascii")) > 88 * 1024
            receipt = at_size(receipt, 2 * 1024 * 1024)
        check(request(client, "POST", RESULT, receipt, headers=machine), 204)
        assert check(pending.result(), status) == (None if status == 204 else result)

    stamp = datetime.now(timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")
    summary = {"id": "synthetic-conversation", "assistant": "gpt", "title": "Synthetic title",
               "version": 1, "created_at": stamp, "updated_at": stamp}
    detail = {**summary, "messages": [{"id": f"msg-{index}", "role": "user", "content": "S" * (16 * 1024),
                                      "created_at": stamp} for index in range(8)], "next_cursor": None}
    with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
        exchange(pool, "POST", CONVERSATIONS, at_size(post, 256 * 1024), "create", 201, summary)
        exchange(pool, "GET", CONVERSATIONS, None, "list", 200, {"items": [summary], "next_cursor": None})
        exchange(pool, "GET", bare_detail, None, "get", 200, detail)
        exchange(pool, "PATCH", bare_detail, rename, "rename", 200, {**summary, "version": 2})
        exchange(pool, "POST", bare_detail + "/messages", append, "append", 200, {**summary, "version": 3})
        exchange(pool, "DELETE", bare_detail, delete, "delete", 204, {})
    check(request(session, "PUT", PRIMARY, {"node_id": second}), 200)
    primary = request(session, "GET", PRIMARY)
    assert check(primary, 200)["node_id"] == second and primary[2][PRIMARY_HEADER] == "required"
    assert beat(machine, first, False) == beat(next_machine, second, True) == account_id
    for method, route, payload in (("GET", CONVERSATIONS, None), ("GET", bare_detail, None), *writes):
        check(request(session, method, route + "?assistant=gpt", payload, headers=guard), 409, "chat_primary_changed")
    check(request(client, "POST", POLL, {"wait_seconds": 0}, headers=next_machine), 204)
    check(request(client, "POST", POLL, {"wait_seconds": 0}, headers=machine), 404)
    check(request(session, "DELETE", PRIMARY), 204)
    check(request(session, "GET", CONVERSATIONS + "?assistant=gpt", headers=guard), 409, "chat_primary_required")
    print("PASS Caddy to Core chat transport, six binding guards, rebind, synthetic heartbeat, exact-size 2 MiB receipt "
          "and 15-second poll")


def settled_run(session, run_id):
    for _ in range(40):
        detail = check(request(session, "GET", "/api/runs/" + run_id), 200)
        if detail["status"] in ("SUCCEEDED", "FAILED"):
            return detail
        time.sleep(0.25)
    raise AssertionError("Synthetic run did not settle")


def template_and_contracts(session, other, stop_assistant=None):
    product = "Synthetic insulated bottle"
    instance = check(request(session, "POST", "/api/instances",
                             {"app_id": "copywriter", "name": product, "config": {"product": product}}), 201)
    payload = {"instance_id": instance["id"], "budget_points": 0, "mode": "copy", "permissions": []}
    wallet_before = check(request(session, "GET", "/api/wallet"), 200)
    key = {"Idempotency-Key": uuid.uuid4().hex}
    run_id = check(request(session, "POST", "/api/runs", payload, headers=key), 201)["id"]
    assert check(request(session, "POST", "/api/runs", payload, headers=key), 200)["id"] == run_id
    path = "/api/runs/" + run_id
    detail = settled_run(session, run_id)
    assert detail["status"] == "SUCCEEDED" and detail["spent_points"] == 0
    assert detail["result"]["source"] == "template" and detail["result"]["text"]
    balance = check(request(session, "GET", "/api/wallet"), 200)
    assert balance == wallet_before and balance["balance_points"] == balance["available_points"] == 30
    check(request(other, "GET", path), 404)
    assert check(request(other, "GET", "/api/wallet"), 200)["balance_points"] == 30
    print("PASS actual local zero-budget template run, idempotency, history result and unchanged wallet")
    assert detail.get("config", {}).get("product") == product, "Run detail must include the original config"
    check(request(session, "GET", "/api/runs?limit=invalid"), 400)
    body = check(request(session, "POST", "/api/assist/recommend", {"query": "digital human livestream"}), 200)
    assert body["match"] == "exact" and len(body["candidates"]) == 1, "Expected exact digital-human recommendation"
    candidate = body["candidates"][0]
    assert candidate["app_id"] == "livetalking" and candidate["reason"] and isinstance(candidate["prefill"], dict)
    choices = check(request(session, "POST", "/api/assist/recommend", {"query": "livestream copy csv"}), 200)
    assert choices["match"] == "choices" and 2 <= len(choices["candidates"]) <= 3
    assert {"livetalking", "copywriter"} <= {item["app_id"] for item in choices["candidates"]}
    none = check(request(session, "POST", "/api/assist/recommend", {"query": "unclassified request"}), 200)
    assert none == {"match": "none", "candidates": []}
    page = check(request(session, "GET", "/api/runs?limit=20"), 200)
    assert len(page["items"]) == 1 and page["items"][0]["id"] == run_id
    assert not page.get("next_cursor") and not check(request(other, "GET", "/api/runs?limit=20"), 200)["items"]
    print("PASS visible livetalking recommendation and run history contract")
    if stop_assistant is None:
        return

    stop_assistant()
    failed_id = check(request(session, "POST", "/api/runs", payload,
                              headers={"Idempotency-Key": uuid.uuid4().hex}), 201)["id"]
    failed = settled_run(session, failed_id)
    assert failed["status"] == "FAILED" and failed["spent_points"] == 0
    balance = check(request(session, "GET", "/api/wallet"), 200)
    assert balance == wallet_before
    first = check(request(session, "GET", "/api/runs?limit=1"), 200)
    assert [item["id"] for item in first["items"]] == [failed_id]
    next_page = "/api/runs?" + urllib.parse.urlencode({"limit": 1, "cursor": first["next_cursor"]})
    last = check(request(session, "GET", next_page), 200)
    assert [item["id"] for item in last["items"]] == [run_id] and not last.get("next_cursor")
    check(request(other, "GET", next_page), 400)
    print("PASS failed template leaves wallet unchanged and history cursor is account-bound")


def open_profile(stop_assistant=None):
    client = browser()
    auth_capabilities(client, signup=True)
    anonymous_downloads(client)
    check(request(client, "GET", "/api/gpu/jobs"), 404)
    check(request(client, "GET", "/_internal/check"), 404)
    check(request(client, "POST", EMAIL + "start", {"email": "ignored@example.test"},
                  headers={"Origin": "https://127.0.0.2:59000"}), 403)
    check(request(client, "POST", EMAIL + "start", base=CORE, headers={"X-Aether-Client-IP": "203.0.113.10",
                                      "X-Aether-Registration-Auth": "untrusted"}), 403, "source_forbidden")
    assert request(client, "POST", EMAIL + "start", {"email": "x" * 4096})[0] in (400, 413)
    operator = operator_login()
    invite = issue_invite(operator)
    old_signup = request(client, "POST", "/api/register", {"username": "test-" + uuid.uuid4().hex[:12],
                                                            "password": uuid.uuid4().hex, "invite_code": invite})
    assert old_signup[0] in (403, 404, 405, 410, 503) and old_signup[2].get("Set-Cookie") is None
    session, tenant, cookie = new_session(client, invite, attempts=20)
    check(request(session, "POST", "/api/session/refresh", headers={"Origin": "https://127.0.0.2:59000"}), 403)
    assert check(request(session, "GET", "/api/session"), 200)["tenant_id"] == tenant
    wallet = check(request(session, "GET", "/api/wallet"), 200)
    assert wallet["balance_points"] == 30 and len(wallet["items"]) == 1
    print("PASS administrator email login and invite issuance, legacy registration denial, SMTP, Cookie and 20-way verify (one invite, one session and one grant)")
    check(request(session, "GET", "/api/model-services"), 200)
    denied_issuer = request(session, "POST", "/api/owner/invites", {})
    assert denied_issuer[0] in (403, 404)
    node_capabilities = check(request(session, "GET", "/api/nodes/capabilities"), 200)
    assert node_capabilities["internal_test_only"] is True and node_capabilities["downloads"] == []
    for method, route in (("GET", WINDOWS), ("GET", WINDOWS + "/terms"), ("POST", WINDOWS + "/consent")):
        assert request(session, method, route, {} if method == "POST" else None)[0] in (403, 404)
    other, _, _ = new_session(client, issue_invite(operator), used_invite=invite)
    limited = request(client, "POST", EMAIL + "start", {"email": address()})
    check(limited, 429, "email_rate_limited")
    assert int(limited[2]["Retry-After"]) > 0
    print("PASS invite reuse denied and source limit enforced; anonymous Windows release data and routes unavailable")
    pair_and_stream(client, session, other)
    chat_gateway(client, session, other)
    template_and_contracts(session, other, stop_assistant)
    check(request(session, "DELETE", "/api/session"), 204)
    check(request(client, "GET", "/api/session", headers={"Cookie": cookie}), 401)
    print("PASS session restore, refresh and logout/replay rejection")


def exhaust_email_attempts():
    client = browser()
    mailbox = address()
    valid = verification(mailbox, challenge(mailbox)[0])
    wrong = "000000" if valid["code"] != "000000" else "000001"
    for _ in range(5):
        check(request(client, "POST", EMAIL + "verify", {**valid, "code": wrong}), 400, "invalid_code")
    check(request(client, "POST", EMAIL + "verify", valid), 400, "code_expired")
    return valid


def lockout_after_restart(locked):
    client = browser()
    auth_capabilities(client, signup=False)
    check(request(client, "POST", EMAIL + "verify", locked), 400, "code_expired")
    print("PASS five-attempt lockout persists across Core restart")


def closed_profile():
    client = browser()
    auth_capabilities(client, signup=False)
    known = OPERATOR
    unknown = address()
    known_id, known_response = challenge(known)
    unknown_id, unknown_response = challenge(unknown)
    assert known_response == unknown_response
    known_session = browser(http.cookiejar.CookieJar())
    data = None
    verify = {**verification(known, known_id), "invite_code": "inv_" + "0" * 48}
    for _ in range(20):
        # Mailpit can observe the message before Core finalizes delivery.
        result = request(known_session, "POST", EMAIL + "verify", verify)
        if result[0] == 200:
            data = check(result, 200)
            break
        retry_code = (result[1] or {}).get("error", {}).get("code")
        if retry_code not in ("invalid_code", "challenge_used"):
            check(result, 200)
        time.sleep(0.25)
    assert data is not None and not data["new_account"]
    assert not inbox_messages(unknown)
    assert request(client, "POST", EMAIL + "verify",
                   {"challenge_id": unknown_id, "email": unknown, "code": "012345"})[0] != 200
    assert not inbox_messages(unknown)
    print("PASS uniform closed-registration response (known address only receives mail)")


@contextmanager
def gateway_fixtures(trust):
    """Local echo upstreams used only for independent infrastructure checks."""
    class Fixture(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def reply(self, payload):
            data = json.dumps(payload).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.send_header("X-Aether-Registration-Auth", "fixture-private-marker")
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self):
            if self.path.endswith("/stream"):
                self.send_response(200)
                self.send_header("Content-Type", "application/x-ndjson")
                self.send_header("X-Accel-Buffering", "no")
                self.end_headers()
                self.wfile.write(b'{"type":"state"}\n')
                self.wfile.flush()
                # Wait for the client to read the first line before finishing.
                streamed.wait(5)
                self.wfile.write(b'{"type":"audio"}\n')
                return
            self.reply({"upstream": "web" if self.server.server_port == WEB_PORT else "core",
                        "private_header_removed": not self.headers.get("X-Aether-Client-IP"),
                        "lease_removed": not self.headers.get("Node-Lease")})

        def read_body(self):
            if self.headers.get("Transfer-Encoding", "").lower() == "chunked":
                while line := self.rfile.readline():
                    length = int(line.split(b";", 1)[0], 16)
                    if len(self.rfile.read(length)) != length or self.rfile.read(2) != b"\r\n":
                        return False
                    if not length:
                        return True
                return False
            length = int(self.headers.get("Content-Length", "0"))
            return len(self.rfile.read(length)) == length

        def do_POST(self):
            self.connection.settimeout(2)
            try:
                if not self.read_body():
                    return
            except (OSError, ValueError):
                return
            if self.path == "/api/model-inference" and self.headers.get("Idempotency-Key") == "fixture-disconnect":
                model_dispatches.append(self.path)
                model_accepted.set()
                model_disconnect.wait(5)
                self.close_connection = True
                model_finished.set()
                return
            self.reply({"trusted": self.headers.get_all("X-Aether-Registration-Auth") == [trust],
                        "source": self.headers.get_all("X-Aether-Client-IP") == ["127.0.0.1"],
                        "forwarded": self.headers.get("X-Forwarded-For") == "127.0.0.1"
                        and self.headers.get("X-Forwarded-Proto") == "https"
                        and self.headers.get("X-Forwarded-Host") == urllib.parse.urlsplit(ORIGIN).netloc,
                        "foreign_headers_removed": all(self.headers.get(name) is None for name in
                            ("Forwarded", "X-Real-IP", "Proxy-Authorization", "X-Runtime-Secret")),
                        "cookie": self.headers.get("Cookie") == "fixture=1",
                        "lease": self.headers.get("Node-Lease") == "fixture-lease",
                        "binding": self.headers.get(PRIMARY_HEADER) == "synthetic-binding"})

        do_PUT = do_PATCH = do_DELETE = do_POST

    global streamed, model_accepted, model_disconnect, model_finished, model_dispatches
    streamed = Event()
    model_accepted, model_disconnect, model_finished = Event(), Event(), Event()
    model_dispatches = []
    with ExitStack() as stack:
        for port in (urllib.parse.urlsplit(CORE).port, WEB_PORT):
            server = stack.enter_context(ThreadingHTTPServer(("127.0.0.1", port), Fixture))
            Thread(target=server.serve_forever, daemon=True).start()
            stack.callback(server.shutdown)
        yield


def postgres_scram(port=56432, username="aether_v2_parallel"):
    with socket.create_connection(("127.0.0.1", port), timeout=5) as connection, connection.makefile("rb") as postgres:
        startup = struct.pack("!I", 196608) + f"user\0{username}\0database\0aetherhub_v2\0\0".encode("ascii")
        connection.sendall(struct.pack("!I", len(startup) + 4) + startup)
        expected = struct.pack("!I", 10) + b"SCRAM-SHA-256\0\0"
        if postgres.read(5) != b"R" + struct.pack("!I", 4 + len(expected)) or postgres.read(len(expected)) != expected:
            raise RuntimeError("The isolated PostgreSQL endpoint did not require SCRAM authentication.")


def restricted_smtp(smtp):
    smtp.ehlo()
    smtp.mail("fixture@example.test")
    if smtp.rcpt("fixture@outside.test")[0] < 400:
        raise RuntimeError("Mailpit accepted a recipient outside example.test.")
    smtp.rset()


def verify_model_fixture():
    client = browser()
    health = request(client, "GET", "/healthz", headers={FIXTURE_HEADER: "client-spoof"})
    direct = request(client, "GET", "/healthz", base=CORE)
    check(health, 200)
    check(direct, 200)
    marker = direct[2].get(FIXTURE_HEADER, "")
    assert re.fullmatch(r"[0-9a-f]{32}", marker) and health[2].get_all(FIXTURE_HEADER) == [marker]
    assert request(client, "GET", "/api/capabilities")[2].get(FIXTURE_HEADER) is None
    assert request(client, "GET", "/api/node/downloads")[2].get(FIXTURE_HEADER) is None
    check(request(client, "POST", EMAIL + "start", {"email": "outside@example.invalid"}), 400, "invalid_email")
    operator = operator_login()
    first_invite = issue_invite(operator)
    session, _, _ = new_session(client, first_invite)
    other, _, _ = new_session(client, issue_invite(operator), used_invite=first_invite)
    models_path = "/api/model-services"
    config = {"name": "Synthetic model fixture", "provider_kind": "hops"}
    initial_operator_wallet = check(request(operator, "GET", "/api/wallet"), 200)
    check(request(operator, "POST", models_path, config | {"api_key": "invalid-synthetic-key"}), 400)
    service = check(request(operator, "POST", models_path,
                            config | {"api_key": "aetherhub-synthetic-model-fixture-v1"}), 201)
    path = models_path + "/" + service["id"]
    names = ["gpt-fixture", "gemini-fixture", "claude-fixture", "general-fixture"]
    check(request(other, "GET", path), 404)
    probe = check(request(operator, "POST", path + "/connection", {"revision": 1, "consent": True}), 200)
    assert probe["status"] == "reachable" and probe["models"] == names
    for name in names:
        service = check(request(operator, "POST", path + "/models",
                                {"revision": service["revision"], "name": name, "model": name}), 201)

    inference = "/api/model-inference"

    def infer(model, turns):
        return {"purpose": "chat", "consent": True,
                "idempotency_key": f"mi_{int(time.time() * 1000):012x}{uuid.uuid4().hex}abcd",
                "model_service": {"scope": "personal", "service_id": service["id"], "model_id": model["id"],
                                  "revision": service["revision"]},
                "messages": [{"role": "assistant" if index % 2 else "user", "content": value}
                             for index, value in enumerate(turns)]}

    by_name = {model["model"]: model for model in service["models"]}
    first = None
    for name in names:
        payload = infer(by_name[name], ["Synthetic first message"])
        response = check(request(operator, "POST", inference, payload), 200)
        assert name in response["text"] and response["wallet_points_charged"] == 0
        if name == names[0]:
            first = response["text"]
    payload = infer(by_name[names[0]], ["Synthetic first message", first, "Synthetic follow-up"])
    follow = check(request(operator, "POST", inference, payload), 200)
    assert follow["text"] != first and follow["usage"]["input_tokens"] == 20
    unknown = infer(by_name[names[0]], ["/fixture-outcome-unknown"])
    check(request(operator, "POST", inference, unknown), 502, "model_inference_outcome_unknown")
    receipt = inference + "/" + unknown["idempotency_key"]
    assert check(request(operator, "GET", receipt), 200) == {"status": "unknown", "wallet_points_charged": 0}
    check(request(operator, "POST", inference, unknown), 409, "model_dispatch_used")
    check(request(other, "GET", receipt), 404)
    assert check(request(operator, "GET", "/api/wallet"), 200) == initial_operator_wallet
    print("PASS dedicated HTTPS identity, other-route header stripping, four synthetic models, two turns, "
          "no charge and unknown outcome reconciliation")
    verify_native_models(operator, session, other)
    chat_gateway(client, session, other, gpu=False)


def verify_native_models(operator, gpt_member, gemini_member):
    inference = "/api/model-inference"
    platform = "/api/platform/model-services"
    catalog = "/api/platform/model-catalog"
    model_key = "aetherhub-synthetic-model-fixture-v1"
    assert check(request(gpt_member, "GET", catalog), 200) == {"available": False, "items": []}

    for kind, model, member, billing_prompt, charge in (
            ("openai", "gpt-fixture", gpt_member, "/fixture-billing-5", 500),
            ("gemini", "gemini-fixture", gemini_member, "/fixture-billing-035", 35)):
        for paid in (False, True):
            actor, prefix = (operator, platform) if paid else (member, "/api/model-services")
            service = check(request(actor, "POST", prefix, {
                "name": "Synthetic " + kind, "provider_kind": kind, "api_key": model_key,
            }), 201)
            path = prefix + "/" + service["id"]
            probe = check(request(actor, "POST", path + "/connection", {"revision": 1, "consent": True}), 200)
            assert probe["models"] == [model]
            service = check(request(actor, "POST", path + "/models", {
                "revision": 1, "name": model, "model": model,
            }), 201)
            selection = {"scope": service["scope"], "service_id": service["id"],
                         "model_id": service["models"][0]["id"], "revision": service["revision"]}
            budget = {"max_charge_minor": 0}
            if paid:
                price = check(request(operator, "PUT", f"{path}/models/{selection['model_id']}/pricing", {
                    "revision": selection["revision"], "input_minor_per_1k": 100, "output_minor_per_1k": 300,
                    "daily_request_limit": 20, "daily_budget_minor": 2500,
                }), 200)
                selection["revision"] = price["revision"]
                budget = {"price_version": price["pricing"]["price_version"], "max_charge_minor": 1600}
                offered = check(request(member, "GET", catalog), 200)
                assert offered["available"] and model_key not in json.dumps(offered)
                assert any(all(offer[key] == value for key, value in selection.items()) for offer in offered["items"])
            conversation = "synthetic-" + uuid.uuid4().hex
            auth = check(request(member, "POST", inference + "/authorizations", {
                "model_service": selection, "conversation_id": conversation, "consent": True, **budget,
            }), 201)
            turns = []
            prompts = (billing_prompt, "/fixture-long", "/fixture-follow-up-long") if paid else (
                "Synthetic first turn", "/fixture-long-zh", "/fixture-follow-up-long-zh")
            for index, prompt in enumerate(prompts, 1):
                turns.append({"role": "user", "content": prompt})
                key = f"mi_{int(time.time() * 1000):012x}{uuid.uuid4().hex}abcd"
                result = check(request(member, "POST", inference, {
                    "purpose": "chat", "model_service": selection, "messages": turns,
                    "idempotency_key": key, "conversation_id": conversation, "consent": True,
                    "authorization": {"id": auth["id"], **budget},
                }), 200)
                assert model in result["text"] and result["usage"]["input_tokens"] > 0
                if index == 2:
                    size = len(result["text"].encode("utf-8"))
                    assert (8000 < size < 24576) if paid else size == 24576
                if paid:
                    receipt = check(request(member, "GET", inference + "/" + key), 200)
                    assert result["billing"] == receipt["billing"]
                    billed = result["billing"]["charged_minor"]
                    assert billed == (charge if index == 1 else 5 if index == 2 else 6)
                    assert result["billing"]["status"] == "settled" and result["billing"]["held_minor"] == 0
                else:
                    assert result["wallet_points_charged"] == 0 and "billing" not in result
                turns.append({"role": "assistant", "content": result["text"]})
            balance = 3000 - charge - 11 if paid else 3000
            for route in ("/api/session", "/api/wallet"):
                exact = check(request(member, "GET", route), 200)["precision"]
                assert exact["balance_minor"] == exact["available_minor"] == balance and exact["held_minor"] == 0
        print(f"PASS {kind}: personal 24 KiB Chinese reply, platform long reply, both three turns and exact wallet")


def infrastructure(pg_port, smtp_port):
    client = browser()
    postgres_scram(pg_port)
    print("PASS new PostgreSQL loopback listener requires SCRAM authentication")
    with smtplib.SMTP("127.0.0.1", smtp_port, timeout=3) as smtp:
        restricted_smtp(smtp)
        recipient = address()
        smtp.sendmail("fixture@example.test", recipient, f"To: {recipient}\r\nSubject: Infrastructure probe\r\n\r\nSynthetic only\r\n")
    assert inbox_messages(recipient)
    print("PASS isolated Mailpit SMTP and inbox, with recipient allowlist")
    web = request(client, "GET", "/dashboard")
    assert check(web, 200)["upstream"] == "web" and web[2].get("X-Aether-Registration-Auth") is None
    core = request(client, "GET", "/api/capabilities",
                   headers={"X-Aether-Client-IP": "untrusted", "Node-Lease": "fixture-lease"})
    assert check(core, 200) == {"upstream": "core", "private_header_removed": True, "lease_removed": True}
    assert core[2].get("X-Aether-Registration-Auth") is None
    auth = request(client, "POST", EMAIL + "start", {"email": address()},
                   headers={"X-Aether-Registration-Auth": "untrusted", "X-Aether-Client-IP": "203.0.113.9",
                            "Forwarded": "for=203.0.113.9", "X-Real-IP": "203.0.113.9",
                            "X-Forwarded-For": "203.0.113.9", "X-Forwarded-Host": "untrusted.invalid",
                            "X-Forwarded-Proto": "http",
                            "Proxy-Authorization": "untrusted", "X-Runtime-Secret": "untrusted", "Cookie": "fixture=1"})
    ingress = check(auth, 200)
    assert all(ingress[key] for key in ("trusted", "source", "forwarded", "foreign_headers_removed", "cookie"))
    assert auth[2].get("X-Aether-Registration-Auth") is None
    machine = check(request(client, "POST", "/api/node/heartbeat", {},
                            headers={"Node-Lease": "fixture-lease", "Cookie": "fixture=1"}), 200)
    assert machine["lease"] and machine["cookie"]
    for route in (POLL, RESULT):
        machine = check(request(client, "POST", route, {}, headers={"Node-Lease": "fixture-lease"}), 200)
        assert machine["lease"]
    assert not check(request(client, "POST", POLL + "/other", {}, headers={"Node-Lease": "fixture-lease"}), 200)["lease"]
    assert check(request(client, "POST", CONVERSATIONS, {}, headers={PRIMARY_HEADER: "synthetic-binding"}), 200)["binding"]
    check(request(client, "GET", "/api/gpu/jobs"), 404)
    check(request(client, "GET", "/_internal/check"), 404)
    stream_path = "/api/app-sessions/aps_" + "0" * 32 + "/stream"
    with client.open(query(client, "GET", stream_path, headers={"Accept-Encoding": "gzip"}), timeout=3) as stream:
        assert stream.headers.get_content_type() == "application/x-ndjson"
        assert stream.headers["Cache-Control"] == "no-store, no-transform"
        assert stream.headers["Content-Encoding"] is None
        assert json.loads(stream.readline(1024)) == {"type": "state"}
        streamed.set()
        assert json.loads(stream.readline(1024)) == {"type": "audio"}
    print("PASS verified HTTPS, exact API/Web split, trusted headers, Cookie/lease, legacy blocking and unbuffered NDJSON")
    target = urllib.parse.urlsplit(ORIGIN)
    with ExitStack() as stack:
        disconnected = http.client.HTTPSConnection(target.hostname, target.port, timeout=3,
                                                    context=ssl.create_default_context(cafile=str(CA)))
        stack.callback(disconnected.close)
        stack.callback(model_disconnect.set)
        disconnected.request("POST", "/api/model-inference", body=b"{}", headers={"Idempotency-Key": "fixture-disconnect"})
        assert model_accepted.wait(3), "synthetic inference did not reach the upstream"
        disconnected.sock.shutdown(socket.SHUT_RDWR)
        disconnected.close()
    assert model_finished.wait(3), "synthetic upstream did not close the accepted request"
    check(request(client, "GET", "/api/capabilities"), 200)
    assert model_dispatches == ["/api/model-inference"], "gateway replayed a disconnected inference"
    print("PASS disconnected browser inference forwarded once to the isolated upstream")
    for method, path, limit in (
            ("POST", EMAIL + "start", 4096), ("POST", "/api/node/heartbeat", 73728),
            ("POST", "/api/node/session/aps_" + "0" * 32 + "/chunk", 90112),
            ("POST", POLL, 128), ("POST", RESULT, 2 * 1024 * 1024), ("PUT", PRIMARY, 512),
            ("POST", "/api/model-inference", 384 * 1024),
            ("POST", "/api/model-inference/authorizations", 8192),
            ("POST", "/api/model-services/service/test", 384 * 1024),
            ("PUT", "/api/platform/model-services/service/models/model/pricing", 8192),
            ("POST", CONVERSATIONS, 256 * 1024), ("PATCH", CONVERSATIONS + "/id", 256 * 1024),
            ("DELETE", CONVERSATIONS + "/id", 256 * 1024), ("POST", CONVERSATIONS + "/id/messages", 256 * 1024)):
        valid = query(client, method, path)
        with client.open(valid, data=b"x" * limit, timeout=3) as response:
            assert response.status == 200
        for payload in (b"x" * (limit + 1), iter([b"x" * (limit + 1)])):
            try:
                with client.open(valid, data=payload, timeout=3) as response:
                    raise AssertionError(f"Caddy accepted oversized body at {path} (HTTP {response.status})")
            except urllib.error.HTTPError as err:
                assert err.code in (413, 502)
    print("PASS Caddy bounds for auth, machine control, media upload, models and chat, fixed-length and chunked")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--instance", type=Path, required=True)
    args = parser.parse_args()
    proof = json.loads(args.instance.read_text(encoding="utf-8"))
    if (not re.fullmatch(r"[0-9a-f]{32}", proof.get("instance", "")) or proof.get("origin") != ORIGIN
            or proof.get("mailpit") != INBOX or response_time(proof["expires_at"]) <= datetime.now(timezone.utc)
            or not proof.get("isolation", {}).get("invite_required")):
        parser.error("Use the fresh instance proof from this local launcher.")
    CA = Path(proof["ca_file"])
    if proof["isolation"]["public_registration_available"]:
        open_profile()
    else:
        closed_profile()
