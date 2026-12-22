#!/usr/bin/env python3
"""Assemble an unsigned CUDA installer for the independent signing handoff only."""
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import stat
import struct
import subprocess
import sys
import tempfile
import unicodedata
import zipfile

NODE = Path(__file__).resolve().parent
sys.dont_write_bytecode = True
sys.path.insert(0, str(NODE / "qa" / "windows-prerelease"))
from cuda_build_input_preflight import check_inputs, release

APP = "AetherHubNode-CUDA.exe"
TERMS = "windows-terms.txt"
GUI_TAGS = "aetherhub_node_gui,aetherhub_node_cuda_release"
SETUP_TAGS = "aetherhub_maintained_windows,aetherhub_gpu_setup_gui,aetherhub_cuda_single_setup,aetherhub_cuda_release_setup,aetherhub_cuda_single_bundle"
NOTICE_VARS = {"WINDOWS-THIRD-PARTY.md": "cudaReleaseThirdParty", "GO-LICENSE.txt": "cudaReleaseGoLicense", "GO-PATENTS.txt": "cudaReleaseGoPatents"}
SEED = set("""NOTICE.md aetherhub-media.exe engine/assets/avatar.json engine/engine.py
engine/sidecar.py engine/upstream/LICENSE engine/upstream/avatars/base_avatar.py
engine/upstream/registry.py engine/upstream/tts/base_tts.py engine/upstream/utils/image.py
engine/upstream/utils/logger.py notes/NODE_SIDECAR.md notes/UPSTREAM.md renderer/avatar.exe
voice/aetherhub-system-voice.exe""".split())
INTERNAL_PINS = {
    "1d562d67b8d18b94e9ca670296dbdfbd39ca1161b5c9a9c0e0efa60079a36273",  # internal GUI
    "93c1c41d44702dbc1164b1a09940be7707349be230a812963d35b6c80a88d6f7",  # local-test GUI
    "76001cb6879b58af876f7b227a3cf9d868ffa90940f11b065c50e023cf81742f",  # internal seed
    "04af77c43fddffafedeba0fa40cd275430b7ad8fc93fbe7695afe74b83879fbf",  # internal activated media
}
DEVICES = {"CON", "PRN", "AUX", "NUL"} | {p + str(i) for p in ("COM", "LPT") for i in range(10)}


def expect_directory(path, names):
    path = release.physical_dir(path)
    if {p.name for p in path.iterdir()} != names:
        raise ValueError(f"missing or unexpected items in {path.name}")
    return path


def exact_bytes(path, digest, limit):
    data = release.read_regular(path, limit)
    if release.sha(data) != digest:
        raise ValueError(f"approved digest mismatch: {path.name}")
    return data


def pinned(value):
    return type(value) is str and release.DIGEST.fullmatch(value) and value not in INTERNAL_PINS


def safe_name(name):
    parts = name.split("/")
    return (0 < len(name) <= 240 and len(parts) <= 20 and all(
        re.fullmatch(r"[A-Za-z0-9._+@,=() -]{1,120}", p) and p[0] != " " and p[-1] not in " ."
        and p.split(".")[0].rstrip(" ").upper() not in DEVICES for p in parts))


def inventory(raw, count):
    rows = raw.decode("ascii").split("\n")
    if len(rows) != count + 1 or rows[-1] != "":
        raise ValueError("inventory must have the approved count and a final LF")
    names, folded, last = {}, set(), ""
    for row in rows[:-1]:
        digest, _, name = row.partition("  ")
        if not release.DIGEST.fullmatch(digest) or not safe_name(name) or name <= last or name.lower() in folded:
            raise ValueError("noncanonical or duplicate inventory path")
        names[name], last = digest, name
        folded.add(name.lower())
    if any(p.lower() in folded for name in names for p in _parent_names(name)):
        raise ValueError("file/directory inventory collision")
    return names


def _parent_names(name):
    while "/" in name:
        name = name.rsplit("/", 1)[0]
        yield name


def metadata_matches(go, path, env):
    meta = subprocess.check_output([str(go), "version", "-m", str(path)], env=env, text=True, encoding="utf-8")
    rows = meta.splitlines()[1:]
    expected = {"\tpath\taetherhub/node", "\tbuild\t-tags=" + GUI_TAGS, "\tbuild\tGOOS=windows",
                "\tbuild\tGOARCH=amd64", "\tbuild\tCGO_ENABLED=0", "\tbuild\t-trimpath=true"}
    return expected.issubset(rows) and sum(row.startswith("\tbuild\t-tags=") for row in rows) == 1


def assemble(args):
    if os.name != "nt":
        raise ValueError("a Windows build host and reviewed local Go toolchain are required")
    if not pinned(args.expected_approval_sha256):
        raise ValueError("provide the independent custodian's candidate approval-index SHA-256")
    root = expect_directory(args.approved_inputs, {"assembly-approval.json", "gui", "media-kit", "active.sha256", "notices", "licensing"})
    app_dir = expect_directory(root / "gui", {APP})
    seed_dir = release.physical_dir(root / "media-kit")
    notices = expect_directory(root / "notices", set(NOTICE_VARS))
    approval = exact_bytes(root / "assembly-approval.json", args.expected_approval_sha256, 32 << 10)
    a = release.strict_json(approval)
    keys = {"schema", "profile", "version", "terms_version", "terms_sha256", "evidence_index_sha256", "gui_sha256", "gui_bytes",
            "seed_sha256", "active_sha256", "active_files", "notices_sha256"}
    if (type(a) is not dict or a.keys() != keys or type(a["schema"]) is not int or a["schema"] != 1 or a["profile"] != "cuda" or
            type(a["version"]) is not str or not release.VERSION.fullmatch(a["version"]) or type(a["terms_version"]) is not str or
            not release.TERMS_VERSION.fullmatch(a["terms_version"]) or
            any(not pinned(a[k]) for k in ("terms_sha256", "evidence_index_sha256", "gui_sha256", "seed_sha256", "active_sha256")) or
            type(a["gui_bytes"]) is not int or not 1 <= a["gui_bytes"] <= 8 << 20 or
            type(a["active_files"]) is not int or not 1 <= a["active_files"] <= 3500 or
            type(a["notices_sha256"]) is not dict or a["notices_sha256"].keys() != NOTICE_VARS.keys() or
            any(not pinned(pin) for pin in a["notices_sha256"].values())):
        raise ValueError("invalid CUDA approval index, or it selects known internal bytes")
    check_inputs(root / "licensing", a["evidence_index_sha256"], a["terms_sha256"], a["version"], a["terms_version"])
    terms = exact_bytes(root / "licensing" / TERMS, a["terms_sha256"], 32 << 10)
    release.validate_terms(terms, a["terms_version"])
    text = terms.decode("utf-8")
    if (text.startswith("\ufeff") or any(unicodedata.category(c) in {"Cc", "Cf"} and c not in "\r\n\t" for c in text) or
            re.search(r"do not distribute|不得发布|禁止分发|草稿", text, re.IGNORECASE)):
        raise ValueError("final terms require clean UTF-8 and no nonpublication marks")
    gui = exact_bytes(app_dir / APP, a["gui_sha256"], 8 << 20)
    witness = f"aetherhub-cuda-media-v1:{a['active_sha256']}:{a['active_files']}:end".encode("ascii")
    if len(gui) != a["gui_bytes"] or not release.is_windows_amd64_installer(gui) or witness not in gui:
        raise ValueError("approved GUI must be an AMD64 Windows GUI pinned to this active inventory")
    active = exact_bytes(root / "active.sha256", a["active_sha256"], 256 << 10)
    installed = inventory(active, a["active_files"])
    if not {"python/python.exe", "python/python313._pth", "python/python313.zip"}.issubset(installed):
        raise ValueError("active inventory lacks the required isolated Python runtime")
    seed_raw = exact_bytes(seed_dir / "seed.sha256", a["seed_sha256"], 8192)
    seed = inventory(seed_raw, len(SEED))
    if seed.keys() != SEED or any(installed.get(name) != digest for name, digest in seed.items()):
        raise ValueError("seed paths and exact hashes must be present in the active inventory")
    dirs = {parent for name in SEED for parent in _parent_names(name)}
    for rel_dir in {""} | dirs:
        prefix = rel_dir + "/" if rel_dir else ""
        expected = {p[len(prefix):] for p in dirs | SEED | {"seed.sha256"} if p.startswith(prefix) and "/" not in p[len(prefix):]}
        expect_directory(seed_dir / rel_dir, expected)
    manifest = dict(profile="cuda", version=a["version"], terms_version=a["terms_version"], terms_sha256=a["terms_sha256"],
                    node_sha256=a["gui_sha256"], node_bytes=a["gui_bytes"], seed_sha256=a["seed_sha256"], active_sha256=a["active_sha256"])
    files = {"manifest.json": (json.dumps(manifest, separators=(",", ":")) + "\n").encode("ascii"), "active.sha256": active,
             APP: gui, TERMS: terms, "media-kit/seed.sha256": seed_raw}
    for name, digest in seed.items():
        files["media-kit/" + name] = exact_bytes(seed_dir / name, digest, 8 << 20)
    for name, digest in a["notices_sha256"].items():
        files["notices/" + name] = exact_bytes(notices / name, digest, 128 << 10)
    if len(files) != 23 or sum(map(len, files.values())) > 28 << 20:
        raise ValueError("approved bytes exceed embedded inventory bounds")

    tool = Path(args.go).absolute()
    release.physical_dir(tool.parent)
    info = tool.lstat()
    if tool.name.lower() != "go.exe" or not stat.S_ISREG(info.st_mode) or release._nonphysical(info):
        raise ValueError("provide the reviewed local go.exe directly")
    env = dict(os.environ, GOENV="off", GOTOOLCHAIN="local", GOPROXY="off", GOSUMDB="off", GOWORK="off", GOFLAGS="", GOVCS="*:off",
               GOEXPERIMENT="", GOOS="windows", GOARCH="amd64", GOAMD64="v1", CGO_ENABLED="0")
    if not metadata_matches(tool, app_dir / APP, env) or exact_bytes(app_dir / APP, a["gui_sha256"], 8 << 20) != gui:
        raise ValueError("GUI build metadata does not match the reviewed release profile")
    scratch = NODE.parents[1] / ".aether"
    scratch.mkdir(exist_ok=True)
    scratch = release.physical_dir(scratch)
    out = Path(tempfile.mkdtemp(dir=scratch, prefix="node-cuda-release-candidate-"))
    try:
        with tempfile.TemporaryDirectory(dir=out, prefix="source-") as staging:
            work = Path(staging)
            setup = work / "cmd" / "setup"
            setup.mkdir(parents=True)
            sources = [NODE / "go.mod"] + sorted((NODE / "cmd" / "setup").glob("*.go"))
            source_hashes = {}
            for src in sources:
                if not src.name.endswith("_test.go"):
                    rel = src.relative_to(NODE)
                    data = release.read_regular(src, 512 << 10)
                    (work / rel).write_bytes(data)
                    source_hashes[rel.as_posix()] = release.sha(data)
            bundle = setup / "single-bundle.zip"
            with zipfile.ZipFile(bundle, "x", zipfile.ZIP_DEFLATED) as z:
                for name, data in sorted(files.items()):
                    item = zipfile.ZipInfo(name)
                    item.create_system, item.external_attr, item.compress_type = 3, (stat.S_IFREG | 0o644) << 16, zipfile.ZIP_DEFLATED
                    z.writestr(item, data)
            if bundle.stat().st_size > 10 << 20:
                raise ValueError("compressed bundle exceeds the installer limit")
            pins = dict(seedManifestSHA=a["seed_sha256"], cudaApprovedSeed=a["seed_sha256"], cudaApprovedMedia=a["active_sha256"],
                        cudaReleaseMediaCount=a["active_files"], cudaApprovedNode=a["gui_sha256"], cudaReleaseNodeBytes=a["gui_bytes"],
                        cudaReleaseTermsVersion=a["terms_version"], cudaReleaseTermsSHA=a["terms_sha256"])
            pins.update({var: a["notices_sha256"][file] for file, var in NOTICE_VARS.items()})
            ldflags = "-H windowsgui -s -w" + "".join(f" -X main.{key}={value}" for key, value in pins.items())
            target = out / "AetherHubSetup-CUDA-UNSIGNED-CANDIDATE.exe"
            subprocess.run([str(tool), "build", "-trimpath", "-buildvcs=false", "-tags=" + SETUP_TAGS, "-ldflags=" + ldflags,
                            "-o", str(target), "./cmd/setup"], cwd=work, env=env, check=True)
            candidate = release.read_regular(target, 15 << 20)
            if not release.is_windows_amd64_installer(candidate):
                raise ValueError("installer output is not an AMD64 GUI PE")
            nt = struct.unpack_from("<I", candidate, 60)[0]
            if candidate[nt + 168:nt + 176] != b"\0" * 8:
                raise ValueError("output must have no embedded certificate table")
        (out / TERMS).write_bytes(terms)
        record = dict(status="UNSIGNED_CANDIDATE_NOT_FOR_DISTRIBUTION", profile="cuda", version=a["version"],
                      approval_index_sha256=args.expected_approval_sha256, payload_sha256=a["gui_sha256"], active_sha256=a["active_sha256"],
                      terms_version=a["terms_version"], terms_sha256=a["terms_sha256"], terms_bytes=len(terms),
                      installer=target.name, installer_sha256=release.sha(candidate), installer_bytes=len(candidate), sources=source_hashes)
        (out / "UNSIGNED-CANDIDATE-RECORD.json").write_bytes((json.dumps(record, indent=2, sort_keys=True) + "\n").encode("utf-8"))
    except BaseException:
        shutil.rmtree(out)
        raise
    return out


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--go", required=True, help="reviewed local Windows go.exe")
    p.add_argument("--approved-inputs", required=True, help="immutable local directory from the independent custodian")
    p.add_argument("--expected-approval-sha256", required=True, help="independently conveyed SHA-256 of assembly-approval.json")
    try:
        print(assemble(p.parse_args()))
    except (OSError, ValueError, subprocess.CalledProcessError) as exc:
        print(f"CUDA candidate not assembled: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
