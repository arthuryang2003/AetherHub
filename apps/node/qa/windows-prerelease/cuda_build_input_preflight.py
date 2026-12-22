#!/usr/bin/env python3
"""Read-only CUDA build-input preflight; never builds, downloads, signs or approves.

Use an immutable local review directory containing windows-terms.txt,
evidence-index.json, official-downloads/, and evidence/. Obtain expected
version/terms version and both SHA-256 pins from an independent custodian.
The exact index shape is defined by check_inputs below. Evidence is opaque
documentary text: identity and presence are checked, authority is not.
"""

import argparse
import importlib.util
from pathlib import Path
import sys

_RELEASE_CHECKER = Path(__file__).resolve().parents[4] / "deploy" / "verify-windows-release-v2.py"
_spec = importlib.util.spec_from_file_location("release_v2", _RELEASE_CHECKER)
release = importlib.util.module_from_spec(_spec)
_write_bytecode = sys.dont_write_bytecode
try:
    sys.dont_write_bytecode = True
    _spec.loader.exec_module(release)
finally:
    sys.dont_write_bytecode = _write_bytecode

# Frozen independently here from cmd/setup/profile_maintained.go, selected by
# pack-windows-internal-cuda.ps1. This copies only public dependency metadata,
# never an internal installer, ZIP, application binaries, or internal terms.
# Changes require separate input review; the index cannot override these pins.
OFFICIAL = {
    "python": (
        "python-3.13.17-embed-amd64.zip",
        "https://www.python.org/ftp/python/3.13.17/python-3.13.17-embed-amd64.zip",
        "9e35319bffedab8b36ad44d8f377cb4f1733bcec257a0b6d04d94f01486ddb38", 11441267),
    "numpy": (
        "numpy-2.5.5-cp313-cp313-win_amd64.whl",
        "https://files.pythonhosted.org/packages/45/74/bb9161943fb65caf24e4bb04c788f5c7815e6cb78ac595e7f46781033c82/numpy-2.5.5-cp313-cp313-win_amd64.whl",
        "e0608d1585557b68dcb6a70a41654f7536567960afad79d91752d2863b242b68", 12573354),
    "opencv-headless": (
        "opencv_python_headless-5.1.0.95-cp37-abi3-win_amd64.whl",
        "https://files.pythonhosted.org/packages/26/d1/a52c8d8e1cecf86725930170dfba1c7c1f59674ac8f131e96583aa41433d/opencv_python_headless-5.1.0.95-cp37-abi3-win_amd64.whl",
        "2fd11ce2e88feb28869ad5762a31546ce0062e7c55c130c425ccd3918a19e4fa", 47789463),
    "tqdm": (
        "tqdm-4.70.2-py3-none-any.whl",
        "https://files.pythonhosted.org/packages/62/3b/1be88874b4a3ba59026e1eb28bf3a1e9b56641162e86cbfd38baeb3282d9/tqdm-4.70.2-py3-none-any.whl",
        "5420da0446299e28e4ffacbf567e78f76c304202c830ce2d8333284137ec592e", 80326),
    "colorama": (
        "colorama-0.4.6-py2.py3-none-any.whl",
        "https://files.pythonhosted.org/packages/d1/d6/3965ed04c63042e047cb6a3e6ed1a63a35087b6a609aa3a15ed8ac56c221/colorama-0.4.6-py2.py3-none-any.whl",
        "4f1d9991f5acc0ca119f9d443620b77f9d6b33703e51011c16baf57afb285fc6", 25335),
}

INDEX = "evidence-index.json"
DOWNLOADS = "official-downloads"
EVIDENCE = "evidence"
TESTER_DISTRIBUTION_POLICY = "active-registered-opt-in-v1"
TESTER_DISTRIBUTION_EVIDENCE = "unsigned-active-registered-opt-in-distribution-approval.txt"
ESPEAK_OFFICIAL_SOURCE_SHA256 = "bb4338102ff3b49a81423da8a1a158b420124b055b60fa76cfb4b18677130a23"
CUDA_117_DEVICE_CODE_EULA_SHA256 = "b9ee12782ca117b887588d99ae1b8c24deb59105e05417fe28ffbd7a55896dd1"
ESPEAK_SOURCE_FILES = {"espeak-ng-1.52.0.tar.gz": 24 << 20, "espeak-ng-build-changes.patch": 128 << 10,
                      "espeak-ng-build-recipe.txt": 128 << 10}
REVIEW_RECORDS = {"source-provenance.txt", "product-distribution-rights.txt",
                  "sapi-voice-and-relay-rights.txt", "renderer-model-media-rights.txt"}


def _inventory(path, expected):
    physical = release.physical_dir(path)
    if {entry.name for entry in physical.iterdir()} != expected:
        raise ValueError(f"unexpected or missing review inputs in {physical.name}")
    return physical


def expected_asset_records():
    return {key: {"filename": name, "url": url, "sha256": digest, "size_bytes": size,
                  "license_evidence": f"{key}.license.txt"}
            for key, (name, url, digest, size) in OFFICIAL.items()}


def check_inputs(root, expected_index_sha256, expected_terms_sha256, expected_version, expected_terms_version,
                 *, unsigned_test=False):
    profile = "cuda-unsigned-test" if unsigned_test else "cuda"
    schema = 2 if unsigned_test else 1
    if (not release.DIGEST.fullmatch(expected_index_sha256) or not release.DIGEST.fullmatch(expected_terms_sha256) or
            not release.VERSION.fullmatch(expected_version) or not release.TERMS_VERSION.fullmatch(expected_terms_version)):
        raise ValueError("independent evidence and terms digests and exact version expectations are required")
    root_names = {release.TERMS, INDEX, DOWNLOADS, EVIDENCE}
    if unsigned_test:
        root_names.update({"espeak-source", "cuda-device-code"})
    root = _inventory(root, root_names)
    expected_assets = expected_asset_records()
    evidence_names = REVIEW_RECORDS | {row["license_evidence"] for row in expected_assets.values()}
    if unsigned_test:
        evidence_names = (evidence_names - {"sapi-voice-and-relay-rights.txt"}) | {
            TESTER_DISTRIBUTION_EVIDENCE, "espeak-voice-and-relay-rights.txt", "espeak-gpl-corresponding-source-and-notices.txt",
            "cuda-device-code-license-and-notices.txt"}
    evidence = _inventory(root / EVIDENCE, evidence_names)
    downloads = _inventory(root / DOWNLOADS, {row["filename"] for row in expected_assets.values()})
    raw = release.read_regular(root / INDEX, 32 * 1024)
    if release.sha(raw) != expected_index_sha256:
        raise ValueError("evidence index digest mismatch")
    index = release.strict_json(raw)
    fields = {"schema", "profile", "version", "terms_version", "terms_sha256", "official_assets", "evidence_sha256"}
    if unsigned_test:
        fields.update({"distribution_policy", "espeak_source_sha256"})
    if (type(index) is not dict or index.keys() != fields or type(index["schema"]) is not int or
            index["schema"] != schema or index["profile"] != profile or
            (unsigned_test and index["distribution_policy"] != TESTER_DISTRIBUTION_POLICY) or index["version"] != expected_version or
            index["terms_version"] != expected_terms_version or index["terms_sha256"] != expected_terms_sha256):
        raise ValueError("evidence index does not bind the expected CUDA candidate and terms")
    if unsigned_test:
        cuda_eula = _inventory(root / "cuda-device-code", {"CUDA-11.7-EULA.txt"})
        if release.sha(release.read_regular(cuda_eula / "CUDA-11.7-EULA.txt", 256 << 10)) != CUDA_117_DEVICE_CODE_EULA_SHA256:
            raise ValueError("exact CUDA Toolkit 11.7 device-code EULA is required for review")
        corresponding = _inventory(root / "espeak-source", set(ESPEAK_SOURCE_FILES))
        source_pins = index["espeak_source_sha256"]
        if (type(source_pins) is not dict or source_pins.keys() != ESPEAK_SOURCE_FILES.keys() or
                any(type(pin) is not str or not release.DIGEST.fullmatch(pin) for pin in source_pins.values()) or
                source_pins["espeak-ng-1.52.0.tar.gz"] != ESPEAK_OFFICIAL_SOURCE_SHA256):
            raise ValueError("exact eSpeak upstream source, corresponding build changes, and recipe are required")
        for name, limit in ESPEAK_SOURCE_FILES.items():
            payload = release.read_regular(corresponding / name, limit)
            if release.sha(payload) != source_pins[name]:
                raise ValueError(f"eSpeak corresponding source digest mismatch: {name}")
    assets = index["official_assets"]
    if assets != expected_assets or any(type(row["size_bytes"]) is not int for row in assets.values()):
        raise ValueError("official CUDA dependency names, URLs, sizes, digests, or evidence references changed")
    terms = release.read_regular(root / release.TERMS, 32 * 1024)
    if unsigned_test:
        validate_unsigned_test_terms(terms, expected_terms_version)
    else:
        release.validate_terms(terms, expected_terms_version)
    if release.sha(terms) != expected_terms_sha256:
        raise ValueError("final terms digest mismatch")
    pins = index["evidence_sha256"]
    if (type(pins) is not dict or pins.keys() != evidence_names or
            any(type(pin) is not str or not release.DIGEST.fullmatch(pin) for pin in pins.values()) or
            len(set(pins.values())) != len(pins)):
        raise ValueError("distinct pinned documentary references for all scopes are required")
    for name, digest in pins.items():
        record = release.read_regular(evidence / name, 128 * 1024)
        # Do not treat record text as a decision. Only require readable, nonempty
        # documentary content (no executable, binary blob, or path redirection).
        text = record.decode("utf-8")
        if release.sha(record) != digest or not text.strip() or "\x00" in text:
            raise ValueError(f"unmatched or empty evidence reference: {name}")
    for name, _, digest, size in OFFICIAL.values():
        archive = release.read_regular(downloads / name, size)
        if len(archive) != size or release.sha(archive) != digest:
            raise ValueError(f"official dependency bytes mismatch: {name}")
    _inventory(root, root_names)
    _inventory(evidence, evidence_names)
    _inventory(downloads, {row["filename"] for row in expected_assets.values()})


def validate_unsigned_test_terms(raw, version):
    if (not release.TERMS_VERSION.fullmatch(version) or
            not version.startswith("cuda-unsigned-test-") or len(version) == len("cuda-unsigned-test-")):
        raise ValueError("explicit final unsigned test terms version is required")
    text = raw.decode("utf-8").replace("\r\n", "\n")
    heading = ("AETHERHUB CUDA UNSIGNED OPT-IN TEST\nTerms provenance: TEST FINAL\n"
               f"Distribution policy: {TESTER_DISTRIBUTION_POLICY}\n")
    if (not text.startswith(heading) or not text[len(heading):].strip() or "unsigned test" not in text.lower() or
            "未签名测试" not in text or "SmartScreen" not in text or any(
            phrase in text.lower() for phrase in ("not approved for publication", "not for distribution", "do not distribute",
                                                    "internal-only", "仅供内部", "未批准发布", "禁止分发", "不得发布"))):
        raise ValueError("terms are not final for the approved registered-user opt-in test policy")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input_directory")
    parser.add_argument("--expected-evidence-index-sha256", required=True)
    parser.add_argument("--expected-terms-sha256", required=True)
    parser.add_argument("--expected-version", required=True)
    parser.add_argument("--expected-terms-version", required=True)
    args = parser.parse_args()
    try:
        check_inputs(args.input_directory, args.expected_evidence_index_sha256, args.expected_terms_sha256,
                     args.expected_version, args.expected_terms_version)
    except (OSError, ValueError) as exc:
        print(f"CUDA build input preflight failed: {exc}", file=sys.stderr)
        return 1
    print("CUDA build input checks passed. Rights, source claims, signatures and release approval are NOT verified.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
