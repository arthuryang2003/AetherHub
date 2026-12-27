"""One-time bootstrap in an empty domain deployment. Read one JSON object on stdin."""
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import sys


def read_inputs():
    if sys.stdin.isatty():
        raise SystemExit("Use a protected input stream, not an interactive terminal")
    try:
        data = json.loads(sys.stdin.buffer.read(4097))
    except (ValueError, UnicodeError):
        raise SystemExit("Invalid bootstrap input") from None
    fields = {"operator", "template", "ses_id", "ses_key"}
    if (not isinstance(data, dict) or data.keys() != fields
            or not all(isinstance(s, str) for s in data.values())
            or not re.fullmatch(r"[a-zA-Z0-9._+-]{1,64}@[a-zA-Z0-9.-]{1,189}\.[a-zA-Z]{2,63}", data["operator"])
            or len(data["operator"]) > 254
            or not re.fullmatch("[1-9][0-9]{0,17}", data["template"])
            or not all(re.fullmatch("[a-zA-Z0-9]{16,128}", data[k]) for k in ("ses_id", "ses_key"))
            or data["ses_id"] == data["ses_key"]):
        raise SystemExit("Expected an operator address, template number and two distinct SES credentials")
    return data


def initialize():
    os.chdir(Path(__file__).resolve().parent)
    if (os.getuid() or not Path("compose.domain.yaml").is_file()
            or not Path("bin/aetherhash").is_file() or Path("compose.stage.yaml").exists()
            or any(os.path.lexists(item) for item in (".env", "private"))):
        raise SystemExit("Use root on a fresh, verified domain package only")
    os.umask(0o077)
    data = read_inputs()
    digest = subprocess.check_output(["./bin/aetherhash"], input=secrets.token_hex(32).encode())
    base = Path("private")
    base.mkdir()
    keys = base / "keys"
    keys.mkdir()
    for name in ("model", "email-code", "gateway"):
        (keys / name).write_text(secrets.token_hex(32))
    (keys / "ses-id").write_text(data["ses_id"])
    (keys / "ses-key").write_text(data["ses_key"])
    (keys / "accounts.json").write_text(json.dumps([{
        "username": "site-operator", "tenant_id": "site-operator",
        "display_name": "Site operator", "password_hash": digest.decode().strip()
    }]))
    with Path(".env").open("x") as env:
        env.write(f"DOMAIN_DB={secrets.token_hex(32)}\nDOMAIN_RUNTIME={secrets.token_hex(32)}\n")
        env.write("DOMAIN_GATEWAY=" + (keys / "gateway").read_text() + "\n")
        env.write("DOMAIN_TEMPLATE=" + data["template"] + "\nDOMAIN_OPERATOR=" + data["operator"] + "\n")
    for path in keys.iterdir():
        path.chmod(0o400)
        os.chown(path, 65532, 65532)
    os.chown(keys, 65532, 65532)


if __name__ == "__main__":
    initialize()
