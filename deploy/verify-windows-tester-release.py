#!/usr/bin/env python3
"""Read-only, offline integrity check of the multiuser opt-in unsigned tester bundle."""

import argparse
import importlib.util
from pathlib import Path
import struct
import sys

SPEC = importlib.util.spec_from_file_location('signed_release_checks', Path(__file__).with_name('verify-windows-release-v2.py'))
v2 = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(v2)

PACKAGE = 'aether-node-windows-amd64-cuda-unsigned-test.exe'
POLICY = 'active-registered-opt-in-v1'
TERMS_HEADER = ('AETHERHUB CUDA UNSIGNED OPT-IN TEST\nTerms provenance: TEST FINAL\n'
                'Distribution policy: ' + POLICY + '\n')


NON_DISTRIBUTABLE = ('not approved for publication', 'not for distribution', 'do not distribute',
                     'internal-only', '仅供内部', '未批准发布', '禁止分发', '不得发布')


def final_tester_terms(raw):
    text = raw.decode('utf-8').replace('\r\n', '\n')
    lower = text.lower()
    return (text.startswith(TERMS_HEADER) and bool(text[len(TERMS_HEADER):].strip()) and
            not any(ord(c) < 32 and c not in '\n\r\t' for c in text) and not v2.NONFINAL_TERMS.search(lower) and
            not any(phrase in lower for phrase in NON_DISTRIBUTABLE) and
            'unsigned test' in lower and '未签名测试' in text and 'SmartScreen' in text)


def verify(root, manifest_pin, policy):
    if not v2.DIGEST.fullmatch(manifest_pin) or policy != POLICY:
        raise ValueError('independent exact manifest SHA-256 and multiuser opt-in policy are required')
    root = v2.physical_dir(root)
    names = {PACKAGE, v2.TERMS, v2.MANIFEST}
    if {p.name for p in root.iterdir()} != names:
        raise ValueError('unexpected tester release inventory')
    manifest = v2.read_regular(root / v2.MANIFEST, 8192)
    if v2.sha(manifest) != manifest_pin:
        raise ValueError('tester manifest differs from independent pin')
    data = v2.strict_json(manifest)
    fields = {'schema': int, 'version': str, 'profile': str, 'terms_version': str,
              'terms_sha256': str, 'sha256': str, 'size_bytes': int, 'unsigned': bool,
              'distribution_policy': str, 'terms_size_bytes': int}
    if (type(data) is not dict or data.keys() != fields.keys() or
            any(type(data[k]) is not t for k, t in fields.items()) or
            data['schema'] != 4 or data['profile'] != 'cuda-unsigned-test' or data['unsigned'] is not True or
            data['distribution_policy'] != policy or not v2.VERSION.fullmatch(data['version']) or
            not v2.TERMS_VERSION.fullmatch(data['terms_version']) or
            not data['terms_version'].startswith('cuda-unsigned-test-') or
            data['terms_version'] == 'cuda-unsigned-test-' or
            not 0 < data['size_bytes'] <= v2.LIMIT or not 0 < data['terms_size_bytes'] <= 32768):
        raise ValueError('invalid tester manifest schema, profile, version, policy, or size')
    terms = v2.read_regular(root / v2.TERMS, 32768)
    if (len(terms) != data['terms_size_bytes'] or v2.sha(terms) != data['terms_sha256'] or
            not final_tester_terms(terms)):
        raise ValueError('tester terms sizing, digest, or disclosures mismatch')
    installer = v2.read_regular(root / PACKAGE, v2.LIMIT)
    if (len(installer) != data['size_bytes'] or v2.sha(installer) != data['sha256'] or
            not v2.is_windows_amd64_installer(installer)):
        raise ValueError('installer length, digest or PE shape mismatch')
    opt = struct.unpack_from('<I', installer, 60)[0] + 24
    count = struct.unpack_from('<I', installer, opt+108)[0]
    if count > 4 and any(struct.unpack_from('<II', installer, opt+112+4*8)):
        raise ValueError('tester EXE must not contain an Authenticode certificate table')
    if {p.name for p in v2.physical_dir(root).iterdir()} != names:
        raise ValueError('tester release directory changed')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('release_directory')
    parser.add_argument('--expected-manifest-sha256', required=True)
    parser.add_argument('--expected-distribution-policy', required=True)
    args = parser.parse_args()
    try:
        verify(args.release_directory, args.expected_manifest_sha256, args.expected_distribution_policy)
    except (OSError, ValueError) as exc:
        print(f'Windows tester integrity check failed: {exc}', file=sys.stderr)
        return 1
    print('Offline tester byte checks complete; no grant of approval, licensing rights or OS trust.')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
