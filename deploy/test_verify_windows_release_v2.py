import importlib.util
import json
import os
from pathlib import Path
import struct
import subprocess
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("release_v2", Path(__file__).with_name("verify-windows-release-v2.py"))
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)


def fixture_pe():
    raw = bytearray(1024)
    raw[:2] = b"MZ"
    struct.pack_into("<I", raw, 60, 128)
    struct.pack_into("<4sHHIIIHH", raw, 128, b"PE\0\0", 0x8664, 1, 0, 0, 0, 240, 2)
    struct.pack_into("<H", raw, 152, 0x20b)
    struct.pack_into("<I", raw, 152 + 16, 4096)
    struct.pack_into("<II", raw, 152 + 56, 8192, 512)
    struct.pack_into("<H", raw, 152 + 68, 2)
    struct.pack_into("<I", raw, 152 + 108, 16)
    struct.pack_into("<8sIIIIIIHHI", raw, 392, b".text", 32, 4096, 512, 512, 0, 0, 0, 0, 0x60000020)
    raw[512:532] = b"STRUCTURAL TEST ONLY"
    return bytes(raw)


class VerifyReleaseTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.parent = Path(temp.name)
        self.root = self.parent / "candidate"
        self.root.mkdir()
        self.installer = fixture_pe()
        self.terms = "Bilingual synthetic text. 仅供检查。\n".encode()
        self.obj = {"schema": 2, "version": "0.3.0", "profile": "base", "terms_version": "terms.1",
                    "sha256": release.sha(self.installer), "terms_sha256": release.sha(self.terms),
                    "size_bytes": len(self.installer)}
        self.write_candidate()

    def write_candidate(self):
        self.obj.update(sha256=release.sha(self.installer), terms_sha256=release.sha(self.terms),
                        size_bytes=len(self.installer))
        (self.root / release.INSTALLER).write_bytes(self.installer)
        (self.root / release.TERMS).write_bytes(self.terms)
        self.manifest(json.dumps(self.obj))

    def manifest(self, raw):
        (self.root / release.MANIFEST).write_bytes(raw.encode())
        self.pin = release.sha(raw.encode())

    def verify(self):
        release.verify_release(self.root, self.pin, "base", "0.3.0")

    def test_valid_and_independent_expectations(self):
        self.verify()
        for pin, profile, version in [("0" * 64, "base", "0.3.0"), (self.pin, "cuda", "0.3.0"),
                                      (self.pin, "base", "0.3.1")]:
            with self.subTest(profile=profile, version=version), self.assertRaises(ValueError):
                release.verify_release(self.root, pin, profile, version)
        with self.assertRaises(ValueError):
            release.verify_release(self.root, self.pin, "base", "0.3.0", "0" * 64)

    def test_manifest_exact_keys_and_types(self):
        valid = json.dumps(self.obj)
        for raw in [valid.replace('"schema"', '"SCHEMA"'), valid.replace('"schema"', r'"sch\u0065ma"'),
                    valid[:-1] + ',"schema": 2}',
                    valid[:-1] + r',"sch\u0065ma":2}', valid[:-1] + ',"Version": "0.3.0"}',
                    valid[:-1] + ',"unexpected": 1}', valid + '{}', valid.replace('"schema": 2', '"schema": 2.0'),
                    valid.replace('"schema": 2', '"schema": true'), valid.replace('"schema": 2', '"schema": null'),
                    valid.replace('"schema": 2, ', '')]:
            with self.subTest(raw=raw), self.assertRaises(ValueError):
                self.manifest(raw)
                self.verify()

    def test_nonfinal_or_bad_terms_with_matching_hash(self):
        for terms in [b"not approved for publication", b"FOR INTERNAL TESTING", b"Draft terms",
                      "禁止公开分发".encode(), b"\xff", b"a\0b", b" \n"]:
            with self.subTest(terms=terms), self.assertRaises(ValueError):
                self.terms = terms
                self.write_candidate()
                self.verify()
        self.terms = b"Non-production structural test text."
        self.obj["terms_version"] = "cuda-internal-1"
        self.write_candidate()
        with self.assertRaises(ValueError):
            self.verify()

    def test_hash_and_size_binding(self):
        (self.root / release.TERMS).write_bytes(b"changed terms")
        with self.assertRaises(ValueError):
            self.verify()
        self.write_candidate()
        self.obj["size_bytes"] -= 1
        self.manifest(json.dumps(self.obj))
        with self.assertRaises(ValueError):
            self.verify()

    def test_hollow_or_invalid_pe_with_matching_hash(self):
        good = fixture_pe()
        for bad in [good[:392], good[:512] + bytes(512), good[:513],
                    good[:428] + bytes(4) + good[432:], good[:132] + b"\x4c\x01" + good[134:]]:
            with self.subTest(size=len(bad)), self.assertRaises(ValueError):
                self.installer = bad
                self.write_candidate()
                self.verify()

    def test_inventory_exact_name(self):
        extra = self.root / "old.zip"
        extra.write_bytes(b"legacy")
        with self.assertRaises(ValueError):
            self.verify()
        extra.unlink()
        exact = self.root / release.MANIFEST
        exact.rename(self.root / "temporary")
        (self.root / "temporary").rename(self.root / "Manifest.json")
        with self.assertRaises(ValueError):
            self.verify()

    def test_hardlink_to_external_file(self):
        path = self.root / release.TERMS
        try:
            os.link(path, self.parent / "outside.txt")
        except OSError as exc:
            self.skipTest(f"hard links unavailable: {exc}")
        with self.assertRaises(ValueError):
            self.verify()

    @unittest.skipUnless(os.name == "nt", "directory junctions are Windows-only")
    def test_windows_directory_junction_ancestor(self):
        alias = self.parent / "junction"
        result = subprocess.run(["cmd.exe", "/d", "/c", "mklink", "/J", str(alias), str(self.root)],
                                capture_output=True)
        if result.returncode:
            self.skipTest("Windows directory junctions unavailable")
        self.addCleanup(alias.rmdir)
        with self.assertRaises(ValueError):
            release.verify_release(alias, self.pin, "base", "0.3.0")

    def test_symlink_and_ancestor(self):
        external = self.parent / "outside.txt"
        external.write_bytes(self.terms)
        path = self.root / release.TERMS
        path.unlink()
        try:
            path.symlink_to(external)
        except OSError as exc:
            self.skipTest(f"symlinks unavailable: {exc}")
        with self.assertRaises(ValueError):
            self.verify()
        alias = self.parent / "alias"
        alias.symlink_to(self.parent, target_is_directory=True)
        old = self.root
        self.root = alias / old.name
        with self.assertRaises(ValueError):
            self.verify()


if __name__ == "__main__":
    unittest.main()
