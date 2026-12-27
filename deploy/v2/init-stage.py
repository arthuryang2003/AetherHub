"""One-time initialisation on the isolated Linux test host only."""
import argparse
import json
import os
from pathlib import Path
import re
import secrets
import subprocess


def initialize():
    parser = argparse.ArgumentParser()
    parser.add_argument("web_image")
    parser.add_argument("assist_image")
    args = parser.parse_args()
    for image in (args.web_image, args.assist_image):
        if not re.fullmatch(r"[a-zA-Z0-9._:/-]+", image):
            parser.error("Expected a local Docker image reference")
    os.chdir(Path(__file__).resolve().parent)
    if os.getuid() or not Path("bin/aetherhash").is_file():
        parser.error("Run as root on the unpacked isolated stage host")
    os.umask(0o077)
    base = Path("private")
    base.mkdir()
    keys = base / "keys"
    keys.mkdir()
    for name in ("model", "email-code", "gateway"):
        (keys / name).write_text(secrets.token_hex(32))
    digest = subprocess.check_output(["./bin/aetherhash"], input=secrets.token_hex(32).encode())
    (keys / "accounts.json").write_text(json.dumps([{
        "username": "stage-operator", "tenant_id": "stage-operator",
        "display_name": "Isolated stage operator", "password_hash": digest.decode().strip()
    }]))
    with Path(".env").open("x") as env:
        env.write(f"STAGE_WEB_BASE={args.web_image}\nSTAGE_ASSIST_BASE={args.assist_image}\n")
        env.write(f"STAGE_DB={secrets.token_hex(32)}\nSTAGE_RUNTIME={secrets.token_hex(32)}\n")
        env.write("STAGE_GATEWAY=" + (keys / "gateway").read_text() + "\n")
    for path in keys.iterdir():
        path.chmod(0o400)
        os.chown(path, 65532, 65532)
    os.chown(keys, 65532, 65532)


if __name__ == "__main__":
    initialize()
