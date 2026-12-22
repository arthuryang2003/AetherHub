import json
from pathlib import Path
import re
import tempfile
import unittest
from unittest.mock import patch

import cuda_build_input_preflight as preflight


class CudaBuildInputPreflightTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        (self.root / preflight.DOWNLOADS).mkdir()
        (self.root / preflight.EVIDENCE).mkdir()
        self.terms = b"Synthetic terms test data only."
        self.terms_pin = preflight.release.sha(self.terms)
        (self.root / preflight.release.TERMS).write_bytes(self.terms)
        # Simulate byte identity without downloading any packages or producing
        # rights evidence that could be confused with actual legal records.
        fake = {}
        for key, (name, url, _, _) in preflight.OFFICIAL.items():
            raw = f"Synthetic test asset {key}".encode()
            fake[key] = (name, url, preflight.release.sha(raw), len(raw))
            (self.root / preflight.DOWNLOADS / name).write_bytes(raw)
        patcher = patch.object(preflight, "OFFICIAL", fake)
        patcher.start()
        self.addCleanup(patcher.stop)
        assets = preflight.expected_asset_records()
        names = preflight.REVIEW_RECORDS | {asset["license_evidence"] for asset in assets.values()}
        evidence = {}
        for name in names:
            data = f"Synthetic placeholder for a unit test; establishes no rights: {name}".encode()
            (self.root / preflight.EVIDENCE / name).write_bytes(data)
            evidence[name] = preflight.release.sha(data)
        self.index = {"schema": 1, "version": "0.3.1", "profile": "cuda", "terms_version": "terms.1",
                      "terms_sha256": self.terms_pin, "official_assets": assets, "evidence_sha256": evidence}
        self.write_index()

    def write_index(self, raw=None):
        if raw is None:
            raw = json.dumps(self.index)
        (self.root / preflight.INDEX).write_text(raw, encoding="utf-8")
        self.pin = preflight.release.sha(raw.encode())

    def check(self):
        preflight.check_inputs(self.root, self.pin, self.terms_pin, "0.3.1", "terms.1")

    def test_frozen_inventory_agrees_with_maintained_packer_source(self):
        source = Path(__file__).resolve().parents[2] / "cmd" / "setup" / "profile_maintained.go"
        text = source.read_text(encoding="utf-8")
        entries = re.findall(r'\{"([^\"]+)", "[^\"]+", "([^\"]+)", "([0-9a-f]{64})", ([0-9]+)\}', text)
        real = self._original_pins()
        self.assertEqual({(name, url, digest, int(size)) for name, url, digest, size in entries}, set(real.values()))
        self.assertEqual(sum(row[3] for row in real.values()), 71909745)

    @staticmethod
    def _original_pins():
        return ORIGINAL_PINS

    def test_exact_synthetic_inputs(self):
        self.check()
        with self.assertRaises(ValueError):
            preflight.check_inputs(self.root, "0" * 64, self.terms_pin, "0.3.1", "terms.1")

    def test_manifest_rejects_alternate_urls_or_aliases(self):
        good = json.dumps(self.index)
        self.index["official_assets"]["python"]["url"] = "https://mirror.example.invalid/python.zip"
        self.write_index()
        with self.assertRaises(ValueError):
            self.check()
        for raw in [good[:-1] + ',"schema": 1}', good.replace('"profile"', '"Profile"')]:
            self.write_index(raw)
            with self.assertRaises(ValueError):
                self.check()

    def test_dependency_bytes_match_pin(self):
        name = preflight.OFFICIAL["python"][0]
        path = self.root / preflight.DOWNLOADS / name
        data = path.read_bytes()
        path.write_bytes(bytes([data[0] ^ 1]) + data[1:])
        with self.assertRaises(ValueError):
            self.check()

    def test_evidence_must_be_present_bound_and_distinct(self):
        path = self.root / preflight.EVIDENCE / "python.license.txt"
        good = path.read_bytes()
        path.unlink()
        with self.assertRaises(ValueError):
            self.check()
        path.write_bytes(good + b" alteration")
        with self.assertRaises(ValueError):
            self.check()
        path.write_bytes(good)
        self.index["evidence_sha256"]["python.license.txt"] = self.index["evidence_sha256"]["numpy.license.txt"]
        self.write_index()
        with self.assertRaises(ValueError):
            self.check()

    def test_internal_installer_or_terms_never_accepted(self):
        extra = self.root / "AetherHubSetup-CUDA-Internal.exe"
        extra.write_bytes(b"Synthetic unwanted input")
        with self.assertRaises(ValueError):
            self.check()
        extra.unlink()
        self.terms = b"NOT APPROVED FOR PUBLICATION"
        self.terms_pin = preflight.release.sha(self.terms)
        self.index["terms_sha256"] = self.terms_pin
        (self.root / preflight.release.TERMS).write_bytes(self.terms)
        self.write_index()
        with self.assertRaises(ValueError):
            self.check()


ORIGINAL_PINS = preflight.OFFICIAL

if __name__ == "__main__":
    unittest.main()
