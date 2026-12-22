"""Extract one verified eSpeak NG Windows release without running its installer."""

import argparse
import ctypes as c
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tempfile


# Verified against the Microsoft WinGet manifest for eSpeak-NG.eSpeak-NG 1.52.0 / x64.
SHA256 = "7f673c709ea5dd579d3b5ebb98688cc575328a6ab7438d2bc405b88cedaeafb9"


def component_name(name):
    if not name or name in (".", "..") or any(ch in name for ch in "\\/:"):
        raise ValueError(f"unexpected MSI path component: {name!r}")
    return name


def extract(msi, source, stage):
    def call(name, *args):
        code = getattr(msi, name)(*args)
        if code:
            raise OSError(code, name)

    def rows(query, count):
        view = c.c_uint()
        call("MsiDatabaseOpenViewW", db, c.c_wchar_p(query), c.byref(view))
        try:
            call("MsiViewExecute", view, 0)
            while True:
                record = c.c_uint()
                code = msi.MsiViewFetch(view, c.byref(record))
                if code == 259:  # ERROR_NO_MORE_ITEMS
                    break
                if code:
                    raise OSError(code, "MsiViewFetch")
                try:
                    fields = []
                    for index in range(1, count + 1):
                        buf = c.create_unicode_buffer(1024)
                        length = c.c_uint(len(buf))
                        call("MsiRecordGetStringW", record, index, buf, c.byref(length))
                        fields.append(buf.value)
                    yield record, fields
                finally:
                    call("MsiCloseHandle", record)
        finally:
            call("MsiCloseHandle", view)

    db = c.c_uint()
    call("MsiOpenDatabaseW", c.c_wchar_p(str(source)), None, c.byref(db))  # MSIDBOPEN_READONLY
    try:
        cabinet = stage / "payload.cab"
        for record, _ in rows("SELECT * FROM `_Streams` WHERE `Name` = 'cab1.cab'", 1):
            with cabinet.open("xb") as out:
                buffer = c.create_string_buffer(65536)
                while True:
                    length = c.c_uint(len(buffer))
                    call("MsiRecordReadStream", record, 2, buffer, c.byref(length))
                    if not length.value:
                        break
                    out.write(buffer.raw[:length.value])
        files = stage / "files"
        files.mkdir()
        expand = Path(os.environ["SystemRoot"]) / "System32" / "expand.exe"
        subprocess.run([str(expand), "-F:*", cabinet.name, files.name], cwd=stage,
                       check=True, capture_output=True, timeout=30)
        directories = {key: (parent, name) for _, (key, parent, name) in
                       rows("SELECT `Directory`, `Directory_Parent`, `DefaultDir` FROM `Directory`", 3)}
        components = {key: directory for _, (key, directory) in
                      rows("SELECT `Component`, `Directory_` FROM `Component`", 2)}
        runtime = stage / "runtime"
        runtime.mkdir()

        def directory_path(key, depth=0):
            if key == "INSTALLDIR":
                return runtime
            if depth > 12:
                raise ValueError("unexpected MSI directory depth or cycle")
            parent, name = directories[key]
            leaf = component_name(name.split(":", 1)[0].split("|")[-1].strip())
            return directory_path(parent, depth + 1) / leaf

        count = 0
        for _, (key, comp, name, size) in rows(
            "SELECT `File`, `Component_`, `FileName`, `FileSize` FROM `File`", 4
        ):
            item = files / component_name(key)
            if not item.is_file() or item.stat().st_size != int(size):
                raise ValueError(f"incorrect extracted MSI file: {item.name}")
            dest = directory_path(components[comp]) / component_name(name.split("|")[-1].strip())
            dest.parent.mkdir(parents=True, exist_ok=True)
            with item.open("rb") as payload, dest.open("xb") as output:
                shutil.copyfileobj(payload, output)
            count += 1
        if count != 443 or not (runtime / "espeak-ng-data" / "cmn_dict").is_file():
            raise ValueError("unexpected release payload")
        return runtime
    finally:
        call("MsiCloseHandle", db)


def main():
    if os.name != "nt":
        raise SystemExit("This extraction helper requires Windows.")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("msi", type=Path, help="the official, locally downloaded 1.52.0 x64 MSI")
    parser.add_argument("destination", type=Path, help="a new directory in an existing private parent")
    args = parser.parse_args()
    package = args.msi.resolve(strict=True)
    dest = args.destination.absolute()
    if dest.exists() or dest.is_symlink():
        raise SystemExit("destination must not exist")
    with tempfile.TemporaryDirectory(prefix="aetherhub-espeak-", dir=dest.parent) as temp:
        stage = Path(temp)
        # Extract exactly the private copy that was hashed.
        copy = stage / "source.msi"
        shutil.copyfile(package, copy)
        if hashlib.sha256(copy.read_bytes()).hexdigest() != SHA256:
            raise SystemExit("unexpected MSI SHA-256; nothing extracted")
        runtime = extract(c.WinDLL("msi.dll", winmode=0x800), copy, stage)
        runtime.rename(dest)
    print(dest)


if __name__ == "__main__":
    main()
