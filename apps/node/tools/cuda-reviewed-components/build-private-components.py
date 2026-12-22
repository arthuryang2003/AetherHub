#!/usr/bin/env python3
"""Rebuild first-party tester components for private review; no installer or approval."""
import argparse
import hashlib
from pathlib import Path, PurePosixPath
import os
import re
import shutil
import subprocess
import tarfile
import tempfile

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[3]
ESPEAK = "espeak-ng-1.52.0"
ESPEAK_SHA = "bb4338102ff3b49a81423da8a1a158b420124b055b60fa76cfb4b18677130a23"
DATA = ("cmn_dict", "en_dict", "intonations", "lang/gmw/en", "lang/sit/cmn", "phondata", "phonindex", "phontab")


def call(tool, *args, cwd, env=None):
    subprocess.run([str(tool), *map(str, args)], cwd=cwd, env=env, check=True)


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def extract(archive, dest):
    if sha(archive) != ESPEAK_SHA:
        raise ValueError("expected exact upstream eSpeak NG 1.52.0 source archive")
    with tarfile.open(archive, "r:gz") as tar:
        for item in tar:
            path = PurePosixPath(item.name)
            if not path.parts or path.parts[0] != ESPEAK or ".." in path.parts or any(":" in p or "\\" in p for p in path.parts):
                raise ValueError("unexpected official-source archive path")
            target = dest.joinpath(*path.parts)
            if item.isdir():
                target.mkdir(parents=True, exist_ok=True)
            elif item.isfile():
                target.parent.mkdir(parents=True, exist_ok=True)
                with tar.extractfile(item) as source, target.open("xb") as output:
                    shutil.copyfileobj(source, output)
            elif item.issym() and str(path) == ESPEAK + "/src/include/espeak/speak_lib.h" and item.linkname == "../espeak-ng/speak_lib.h":
                continue
            else:
                raise ValueError("unexpected official-source archive entry")
    src = dest / ESPEAK
    shutil.copyfile(src / "src/include/espeak-ng/speak_lib.h", src / "src/include/espeak/speak_lib.h")
    deps = src / "cmake/deps.cmake"
    text = deps.read_text(encoding="utf-8")
    check = "if (SONIC_LIB AND SONIC_INC)"
    if text.count(check) != 1:
        raise ValueError("unexpected upstream dependency rules")
    deps.write_bytes(text.replace(check, "if (DEFINED USE_LIBSONIC AND NOT USE_LIBSONIC)\n  set(HAVE_LIBSONIC OFF)\nelseif (SONIC_LIB AND SONIC_INC)").encode())
    data = src / "cmake/data.cmake"
    text, count = re.subn(r"list\(APPEND _dict_compile_list[^)]*\)", "list(APPEND _dict_compile_list cmn en)", data.read_text(encoding="utf-8"), count=1)
    if count != 1:
        raise ValueError("unexpected upstream voice rules")
    data.write_bytes(text.encode())
    return src


def build(args):
    if os.name != "nt":
        raise ValueError("use a Windows x64 Visual Studio development environment")
    sandbox = REPO / ".aether"
    sandbox.mkdir(exist_ok=True)
    if sandbox.resolve() != sandbox or getattr(sandbox.lstat(), "st_file_attributes", 0) & 0x400:
        raise ValueError("build workspace must be a physical ignored directory")
    out = Path(tempfile.mkdtemp(prefix="windows-reviewed-components-", dir=sandbox))
    src = extract(Path(args.espeak_source), out)
    call(args.cmake, "-S", ESPEAK, "-B", "build", "-G", "Ninja", "-DCMAKE_BUILD_TYPE=Release", "-DBUILD_TESTING=OFF",
         "-DUSE_MBROLA=OFF", "-DUSE_LIBSONIC=OFF", "-DUSE_LIBPCAUDIO=OFF", "-DUSE_ASYNC=OFF", "-DUSE_SPEECHPLAYER=OFF",
         "-DFETCHCONTENT_FULLY_DISCONNECTED=ON", cwd=out)
    call(args.cmake, "--build", "build", "--target", "espeak-ng-bin", "espeak-ng-data/phondata", cwd=out)
    build_dir = out / "build"
    data_build = build_dir / "dictsource"
    data_build.mkdir(exist_ok=True)
    data_env = dict(os.environ, ESPEAK_DATA_PATH="..")
    for lang in ("cmn", "en"):
        for suffix in ("_rules", "_list", "_emoji"):
            n = lang + suffix
            shutil.copyfile(src / "dictsource" / n, data_build / n)
        extra = src / "dictsource/extra" / (lang + "_listx")
        if extra.is_file():
            shutil.copyfile(extra, data_build / extra.name)
        # The compiler subcommand receives an ASCII-relative data path because
        # upstream 1.52's Windows narrow CRT cannot handle all Unicode paths.
        call(build_dir / "src/espeak-ng.exe", "--compile=" + lang, cwd=data_build, env=data_env)

    voice_stage = out / "voice-adapter-src"
    voice_stage.mkdir()
    voice_out = out / "voice-PRIVATE"
    runtime = voice_out / "espeak-runtime"
    runtime.mkdir(parents=True)
    shutil.copyfile(build_dir / "src/espeak-ng.exe", runtime / "espeak-ng.exe")
    for n in DATA:
        dest = runtime / "espeak-ng-data" / n
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(build_dir / "espeak-ng-data" / n, dest)
    files = sorted((p for p in runtime.rglob("*") if p.is_file()), key=lambda p: p.relative_to(runtime).as_posix())
    rows = (f"{sha(p)}  {p.relative_to(runtime).as_posix()}\n" for p in files)
    (voice_stage / "voice-runtime.sha256").write_bytes("".join(rows).encode("ascii"))
    shutil.copyfile(HERE / "voice/main_windows_amd64.go", voice_stage / "main_windows_amd64.go")
    for n in ("COPYING", "COPYING.APACHE", "COPYING.BSD2", "COPYING.UCD"):
        shutil.copyfile(src / n, voice_out / n)

    driver_stage = out / "driver-src"
    driver_stage.mkdir()
    for n in ("avatar-kernels.cu", "main_windows_amd64.go"):
        shutil.copyfile(HERE / "driver" / n, driver_stage / n)
    call(args.nvcc, "-O2", "--cubin", "-arch=sm_86", "-std=c++14", "avatar-kernels.cu", "-o", "avatar-sm86.cubin", cwd=driver_stage)
    go_env = dict(os.environ, GOENV="off", GOWORK="off", GOFLAGS="", GOTOOLCHAIN="local", GOPROXY="off", GOSUMDB="off",
                  GOOS="windows", GOARCH="amd64", GOAMD64="v1", CGO_ENABLED="0")
    for stage, target in ((driver_stage, out / "avatar-PRIVATE.exe"), (voice_stage, voice_out / "aetherhub-system-voice.exe")):
        call(args.go, "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", target, "main_windows_amd64.go", cwd=stage, env=go_env)
    print(out)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--espeak-source", required=True, help="the pinned official eSpeak NG 1.52.0 tar.gz")
    p.add_argument("--go", required=True, help="reviewed local Go 1.27.5 executable")
    p.add_argument("--nvcc", required=True, help="reviewed CUDA 11.7 NVCC executable")
    p.add_argument("--cmake", default="cmake", help="existing CMake; Ninja and MSVC must also be installed")
    build(p.parse_args())
