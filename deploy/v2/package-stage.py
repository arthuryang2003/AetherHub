"""Package allowlisted Linux artifacts for staging or a separate domain host."""
import argparse
from pathlib import Path
import tarfile

ROOT = Path(__file__).resolve().parents[2]
WEB = ROOT / "apps/web"
DEPLOY = ROOT / "deploy"
DIST = WEB / ".next-deepaichain-release"


def package(domain=False, ip_test=False):
    if not (DIST / "BUILD_ID").is_file():
        raise SystemExit("Build the release Web bundle first")
    output = "v2-ip-test.tar.gz" if ip_test else "v2-domain.tar.gz" if domain else "v2-package.tar.gz"
    with tarfile.open(ROOT / ".aether" / output, "w:gz", compresslevel=4) as tar:
        def add(path, name, mode=0o644):
            if not path.is_file() or path.is_symlink() or not path.resolve().is_relative_to(ROOT):
                raise SystemExit(f"Missing or unsafe input {path}")
            item = tar.gettarinfo(str(path), str(name))
            item.mode = mode
            with path.open("rb") as source:
                tar.addfile(item, source)

        for exe in ("api", "aetherhash") if domain or ip_test else ("api", "aetherhash", "mailpit"):
            source = "api-ip" if ip_test and exe == "api" else exe
            add(ROOT / ".aether/server-bin" / source, "bin/" + exe, 0o755)
        for name in ("app", "k1kn", "logic", "upstream", "workflows"):
            add(ROOT / f"services/agents/{name}.py", f"assist/{name}.py")
        for name in ("package.json", "package-lock.json", "next.config.mjs",
                     "public/studio-art.svg", "public/windows-pairing-preview.png"):
            add(WEB / name, "web/" + name)
        for path in DIST.rglob("*"):
            if path.relative_to(DIST).parts[0] in {"cache", "diagnostics", "types"}:
                continue
            if path.is_file() and path.suffix not in {".map", ".tsbuildinfo"} and not path.name.startswith("trace"):
                add(path, "web/" + path.relative_to(WEB).as_posix())
        add(DEPLOY / "Caddyfile.v2-routes", "Caddyfile.v2-routes")
        if ip_test:
            for filename in ("compose.domain.yaml", "compose.ip.yaml", "Caddyfile.ip", "init-domain.py"):
                add(DEPLOY / "v2" / filename, filename)
            return
        if domain:
            add(DEPLOY / "Caddyfile.v2", "Caddyfile.v2")
            add(ROOT / "services/agents/requirements.txt", "assist/requirements.txt")
            add(DEPLOY / "v2/Dockerfile.assist", "assist/Dockerfile")
            add(DEPLOY / "v2/Dockerfile.web", "web/Dockerfile")
            for filename in ("compose.domain.yaml", "init-domain.py"):
                add(DEPLOY / "v2" / filename, filename)
            return
        for filename in ("Caddyfile.stage", "compose.stage.yaml", "compose.ses.yaml",
                         "init-stage.py", "verify-stage.py"):
            add(DEPLOY / "v2" / filename, filename)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--domain", action="store_true", help="omit stage assets and produce v2-domain.tar.gz")
    mode.add_argument("--ip-test", action="store_true", help="package the invitation-only IP test behind an existing gateway")
    args = parser.parse_args()
    package(domain=args.domain, ip_test=args.ip_test)
