"""Package allowlisted Linux artifacts for isolated staging environments."""
from pathlib import Path
import tarfile

ROOT = Path(__file__).resolve().parents[2]
WEB = ROOT / "apps/web"
DEPLOY = ROOT / "deploy"
DIST = WEB / ".next-deepaichain-release"


def package():
    if not (DIST / "BUILD_ID").is_file():
        raise SystemExit("Build the release Web bundle first")
    with tarfile.open(ROOT / ".aether/v2-package.tar.gz", "w:gz", compresslevel=4) as tar:
        def add(path, name, mode=0o644):
            if not path.is_file() or path.is_symlink() or not path.resolve().is_relative_to(ROOT):
                raise SystemExit(f"Missing or unsafe input {path}")
            item = tar.gettarinfo(str(path), str(name))
            item.mode = mode
            with path.open("rb") as source:
                tar.addfile(item, source)

        for exe in ("api", "aetherhash", "mailpit"):
            add(ROOT / ".aether/server-bin" / exe, "bin/" + exe, 0o755)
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
        for filename in ("Caddyfile.stage", "compose.stage.yaml", "compose.ses.yaml",
                         "init-stage.py", "verify-stage.py"):
            add(DEPLOY / "v2" / filename, filename)


if __name__ == "__main__":
    package()
