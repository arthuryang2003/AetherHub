#!/usr/bin/env python3
"""Read-only, offline check of a Windows v2 release in an immutable local directory.

Does not check Authenticode or grant approval.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import struct
import sys

INSTALLER = "aether-node-windows-amd64.exe"
TERMS = "windows-terms.txt"
MANIFEST = "manifest.json"
LIMIT = 16 * 1024 * 1024
VERSION = re.compile(r"(?:0|[1-9][0-9]{0,3})(?:\.(?:0|[1-9][0-9]{0,3})){2}")
TERMS_VERSION = re.compile(r"[a-z0-9][a-z0-9.-]{0,63}")
DIGEST = re.compile(r"[0-9a-f]{64}")
NONFINAL_VERSION = re.compile(r"(?:^|[.-])(?:draft|internal|fixture|test)[0-9]*(?:[.-]|$)")
NONFINAL_TERMS = re.compile(
    r"not approved for (?:public )?(?:release|distribution|publication)|"
    r"not for (?:public )?(?:release|distribution|publication)|"
    r"internal[ -]only|for internal (?:use|testing)|internal (?:test|terms)|"
    r"working draft|draft terms|terms draft|\(draft\)|\[draft\]|"
    r"^[ \t#*_]*(?:draft|internal)[ \t#*_.:—-]*\r?$|"
    r"\[release approval required\]|未批准发布|禁止公开分发|内部测试条款|条款草案|仅供内部",
    re.MULTILINE,
)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def unique_object(pairs):
    obj = {}
    for key, value in pairs:
        if key in obj:
            raise ValueError("duplicate JSON key")
        obj[key] = value
    return obj


def _invalid_constant(_):
    raise ValueError("non-JSON numeric constant")


def strict_json(raw):
    try:
        text = raw.decode("utf-8")
        value = json.loads(text, object_pairs_hook=unique_object, parse_constant=_invalid_constant)
        # These schemas have fixed ASCII key names. Reject alternate on-wire
        # spellings even when they decode to the same otherwise valid key.
        for token in re.finditer(r'"(?:[^"\\]|\\.)*"', text):
            if "\\" in token[0] and text[token.end():].lstrip(" \t\r\n").startswith(":"):
                raise ValueError("escaped JSON key")
        return value
    except RecursionError as exc:
        raise ValueError("excessively nested JSON") from exc


def _nonphysical(info):
    return stat.S_ISLNK(info.st_mode) or bool(
        getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT
    )


def physical_dir(directory):
    path = Path(directory)
    if ".." in path.parts:
        raise ValueError("parent traversal is not accepted")
    path = path.absolute()
    if os.name == "nt" and (not re.fullmatch(r"[A-Za-z]:", path.drive) or
                            any(":" in part or part.endswith((" ", ".")) for part in path.parts[1:])):
        raise ValueError("expected a canonical local Windows path")
    for component in (*reversed(path.parents), path):
        info = component.lstat()
        if _nonphysical(info) or not stat.S_ISDIR(info.st_mode):
            raise ValueError("input path contains a link, reparse point, or non-directory")
    return path


def read_regular(path, limit):
    def check(info):
        if (_nonphysical(info) or not stat.S_ISREG(info.st_mode) or
                info.st_nlink != 1 or not 0 < info.st_size <= limit):
            raise ValueError(f"invalid file type, link count, or size: {path.name}")

    before = path.lstat()
    check(before)
    flags = os.O_RDONLY | getattr(os, "O_BINARY", 0) | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
    with os.fdopen(os.open(path, flags), "rb") as stream:
        opened = os.fstat(stream.fileno())
        check(opened)
        if not os.path.samestat(before, opened):
            raise ValueError(f"input changed before reading: {path.name}")
        raw = stream.read(limit + 1)
        after = os.fstat(stream.fileno())
    current = path.lstat()
    check(after)
    check(current)
    if (not os.path.samestat(opened, current) or len(raw) != opened.st_size or
            opened.st_size != after.st_size or opened.st_size != current.st_size or
            opened.st_mtime_ns != after.st_mtime_ns or opened.st_mtime_ns != current.st_mtime_ns):
        raise ValueError(f"input changed while reading: {path.name}")
    return raw


def validate_terms(raw, version):
    if not TERMS_VERSION.fullmatch(version) or NONFINAL_VERSION.search(version):
        raise ValueError("terms version is invalid or non-final")
    text = raw.decode("utf-8")
    if (not text.strip() or any(ord(c) < 32 and c not in "\n\r\t" for c in text) or
            NONFINAL_TERMS.search(text.lower())):
        raise ValueError("terms text is empty, invalid, or marked non-final")


def is_windows_amd64_installer(raw):
    def u16(offset):
        return struct.unpack_from("<H", raw, offset)[0]

    def u32(offset):
        return struct.unpack_from("<I", raw, offset)[0]

    if len(raw) < 64 or raw[:2] != b"MZ":
        return False
    nt = u32(60)
    if nt < 64 or nt + 24 > len(raw) or raw[nt:nt+4] != b"PE\0\0":
        return False
    machine, count = u16(nt + 4), u16(nt + 6)
    optional, flags = u16(nt + 20), u16(nt + 22)
    opt = nt + 24
    table = opt + optional
    end = table + count * 40
    if (machine != 0x8664 or not 1 <= count <= 96 or not flags & 2 or flags & 0x2000 or
            optional < 112 or end > len(raw) or u16(opt) != 0x20b or u16(opt + 68) != 2 or
            u32(opt + 108) > (optional - 112) // 8):
        return False
    entry, image, headers = u32(opt + 16), u32(opt + 56), u32(opt + 60)
    if not end <= headers <= len(raw) or not headers <= entry < image:
        return False
    backing = 0
    for offset in range(table, end, 40):
        vsize, addr, size, start = struct.unpack_from("<IIII", raw, offset + 8)
        characteristics = u32(offset + 36)
        if size and (start < headers or start + size > len(raw)):
            return False
        if addr <= entry < addr + max(vsize, size):
            delta = entry - addr
            if (characteristics & 0x20000020 != 0x20000020 or delta >= size or
                    (vsize and delta >= vsize) or not any(raw[start+delta:start+size])):
                return False
            backing += 1
    return backing == 1


def verify_release(root, expected_manifest_sha256, expected_profile, expected_version,
                   expected_installer_sha256=None, expected_terms_sha256=None):
    """Check against caller-supplied independent pins; never derive expected values here."""
    if (not DIGEST.fullmatch(expected_manifest_sha256) or expected_profile not in ("base", "cuda") or
            not VERSION.fullmatch(expected_version)):
        raise ValueError("independent manifest digest, profile, and version are required")
    for expected in (expected_installer_sha256, expected_terms_sha256):
        if expected is not None and not DIGEST.fullmatch(expected):
            raise ValueError("expected digests must be lowercase SHA-256 hex")
    directory = physical_dir(root)
    names = {MANIFEST, TERMS, INSTALLER}
    if {path.name for path in directory.iterdir()} != names:
        raise ValueError("release directory must contain exactly the three fixed filenames")
    raw = read_regular(directory / MANIFEST, 8192)
    if sha(raw) != expected_manifest_sha256:
        raise ValueError("manifest differs from independent digest")
    obj = strict_json(raw)
    fields = {"schema": int, "version": str, "profile": str, "terms_version": str,
              "terms_sha256": str, "sha256": str, "size_bytes": int}
    if (type(obj) is not dict or obj.keys() != fields.keys() or
            any(type(obj[key]) is not kind for key, kind in fields.items()) or obj["schema"] != 2 or
            obj["profile"] != expected_profile or obj["version"] != expected_version or
            not 1 <= obj["size_bytes"] <= LIMIT or not DIGEST.fullmatch(obj["sha256"]) or
            not DIGEST.fullmatch(obj["terms_sha256"])):
        raise ValueError("invalid or unexpected Core v2 manifest")
    terms = read_regular(directory / TERMS, 32 * 1024)
    validate_terms(terms, obj["terms_version"])
    if sha(terms) != obj["terms_sha256"] or (expected_terms_sha256 is not None and
                                             obj["terms_sha256"] != expected_terms_sha256):
        raise ValueError("terms digest mismatch")
    installer = read_regular(directory / INSTALLER, LIMIT)
    if (len(installer) != obj["size_bytes"] or sha(installer) != obj["sha256"] or
            (expected_installer_sha256 is not None and obj["sha256"] != expected_installer_sha256) or
            not is_windows_amd64_installer(installer)):
        raise ValueError("installer length, digest, or PE structure mismatch")
    if {path.name for path in physical_dir(directory).iterdir()} != names:
        raise ValueError("release directory changed")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("release_directory")
    parser.add_argument("--expected-manifest-sha256", required=True)
    parser.add_argument("--expected-profile", choices=("base", "cuda"), required=True)
    parser.add_argument("--expected-version", required=True)
    parser.add_argument("--expected-installer-sha256")
    parser.add_argument("--expected-terms-sha256")
    args = parser.parse_args()
    try:
        verify_release(args.release_directory, args.expected_manifest_sha256, args.expected_profile,
                       args.expected_version, args.expected_installer_sha256, args.expected_terms_sha256)
    except (OSError, ValueError) as exc:
        print(f"Windows release check failed: {exc}", file=sys.stderr)
        return 1
    print("Offline v2 checks passed. Signature, release rights and approval are not verified.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
