"""End-to-end check for the private Compose stack. No real recipients."""
import http.cookiejar
import json
import re
import secrets
import ssl
import subprocess
import time
import urllib.error
import urllib.request
import uuid
from pathlib import Path

ORIGIN = "https://127.0.0.2:56443"
DC = ["docker", "compose", "-f", "compose.stage.yaml"]
TLS = ssl.create_default_context(cafile="stage.crt")


def output(*args):
    return subprocess.check_output(args, timeout=12, text=True).strip()


def wait_for(fn, label, timeout=45):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        item = fn()
        if item:
            return item
        time.sleep(1)
    raise RuntimeError(f"Timeout during {label}")


def mailbox(path):
    return json.loads(output(*DC, "exec", "-T", "core", "wget", "-qO-",
                             "http://127.0.0.1:8025/api/v1/" + path))


def login(email, invite=None):
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}),
                                         urllib.request.HTTPSHandler(context=TLS),
                                         urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def api(path, data=None, expected=200, method=None, headers=None):
        req = urllib.request.Request(ORIGIN + "/api/" + path, method=method,
                                     data=None if data is None else json.dumps(data).encode(),
                                     headers={"Origin": ORIGIN, "Content-Type": "application/json", **(headers or {})})
        try:
            response = opener.open(req, timeout=15)
        except urllib.error.HTTPError as exc:
            response = exc
        with response:
            if response.status != expected:
                raise RuntimeError(f"{path}: HTTP {response.status} (expected {expected})")
            if expected in (200, 201, 202):
                return json.load(response)

    old = {row["ID"] for row in mailbox("messages")["messages"]}
    challenge = api("auth/email/start", {"email": email}, 202)

    def find_code():
        for row in mailbox("messages")["messages"]:
            if row["ID"] not in old and [r["Address"] for r in row["To"]] == [email]:
                body = mailbox("message/" + row["ID"])["Text"]
                return re.search(r"sign-in code is ([0-9]{6})\.", body, re.I)[1]

    proof = dict(email=email, challenge_id=challenge["challenge_id"], code=wait_for(find_code, "stage email"))
    if invite:
        api("auth/email/verify", proof, 400)
        proof.update(invite_code=invite)
    account = api("auth/email/verify", proof)
    if account["new_account"] != bool(invite) or account["tenant_id"] != api("session")["tenant_id"]:
        raise RuntimeError("Unexpected session or invite behavior")
    return api


def check_node(member, owner, name):
    edge = output(*DC, "ps", "-q", "edge")
    if not re.fullmatch("[a-f0-9]{12,64}", edge):
        raise RuntimeError("Invalid stage gateway")
    container = output("docker", "run", "-d", "--network", "container:" + edge, "--read-only",
                       "--cap-drop=ALL", "--security-opt", "no-new-privileges:true",
                       "--user", "65532:65532", "--tmpfs", "/state:uid=65532,gid=65532,mode=0700,size=16m",
                       "-e", "HOME=/state", "-e", "XDG_CONFIG_HOME=/state",
                       "-v", str(Path("bin/qa-node").resolve()) + ":/node:ro",
                       "alpine:3.22", "sh", "-ec", '/node pair --name "$1" && exec /node run --cpu-only', "qa", name)
    try:
        def pending():
            logs = subprocess.run(["docker", "logs", container], capture_output=True, text=True, timeout=5)
            if output("docker", "inspect", "-f", "{{.State.Running}}", container) != "true":
                raise RuntimeError("Isolated node exited before pairing")
            return re.search(r"Do not share it: ([A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5})", logs.stdout)

        code = dict(user_code=wait_for(pending, "pair code")[1])
        if member("nodes/pair/inspect", code).get("name") != name:
            raise RuntimeError("Unexpected node identity")
        member("nodes/pair/approve", code)
        node = wait_for(lambda: next((n for n in member("nodes")["items"]
                                      if n["name"] == name and n["status"] == "online"), None), "node online")
        path = "nodes/" + node["id"]
        owner(path + "/tasks", expected=404)
        task = member(path + "/tasks", {"kind": "cpu-summary-v1", "text": "Stage CPU summary. Test input only."},
                      201, headers={"Idempotency-Key": str(uuid.uuid4())})
        result = wait_for(lambda: next((t for t in member(path + "/tasks")["items"]
                                       if t["id"] == task["id"] and t["status"] == "SUCCEEDED"), None), "CPU task", 65)
        if not result["result"]["summary"].strip() or result["node_id"] != node["id"]:
            raise RuntimeError("Incorrect task receipt")
        print("PASS native Linux CPU task and cross-account isolation", task["id"])
        member(path + "/revoke", {}, 204)
        print("PASS revoke")
    finally:
        subprocess.run(["docker", "rm", "-f", container], stdout=subprocess.DEVNULL, check=True, timeout=15)


def main():
    name = "stage-" + secrets.token_hex(6)
    owner = login("operator@example.test")
    try:
        invite = owner("owner/invites", {}, 201)["code"]
        member = login(name + "@example.test", invite)
        try:
            print("PASS isolated SMTP, invite required, registration and session")
            check_node(member, owner, name)
        finally:
            member("session", expected=204, method="DELETE")
    finally:
        owner("session", expected=204, method="DELETE")
    print("PASS logout")


if __name__ == "__main__":
    main()
