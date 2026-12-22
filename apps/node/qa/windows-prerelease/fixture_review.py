"""In-memory prerelease exercise. No file ingestion, execution, or approval output."""

import struct
from dataclasses import dataclass
from enum import Enum


_FIXTURE_TAG = b"AH-QA-ONLY:NO-IMAGE\0"
_PE_OFFSET = 0x80
_COFF = _PE_OFFSET + 4
_OPTIONAL = _COFF + 20
_OPTIONAL_SIZE = 240
_END = _OPTIONAL + _OPTIONAL_SIZE


class Finding(Enum):
    FIXTURE_BOUNDARY = "not an exact inert fixture envelope"
    PE_HEADER = "invalid DOS or PE framing"
    IMAGE_KIND = "expected AMD64 PE32+ executable, not a DLL"
    SUBSYSTEM = "expected Windows GUI subsystem"
    NOT_INERT = "header describes resources, executable content, or certificate data"
    TERMS = "publication-denied, unknown, or draft terms"
    LINEAGE = "no separate publication lineage in the fixture case"
    RIGHTS = "no explicit rights in the fixture case"
    TRUST = "no independent publisher review in the fixture case"


@dataclass(frozen=True)
class FixtureCase:
    terms: bytes = b"QA-FIXTURE: simulated final text only"
    separate_lineage: bool = False
    rights_reviewed: bool = False
    publisher_reviewed: bool = False


def inert_fixture_header():
    """Return a deliberately unloadable PE-shaped buffer, never an installer."""
    image = bytearray(_END)
    image[:2] = b"MZ"
    struct.pack_into('<I', image, 0x3C, _PE_OFFSET)
    image[0x40:0x40 + len(_FIXTURE_TAG)] = _FIXTURE_TAG
    image[_PE_OFFSET:_PE_OFFSET + 4] = b"PE\0\0"
    struct.pack_into('<H', image, _COFF, 0x8664)
    struct.pack_into('<HH', image, _COFF + 16, _OPTIONAL_SIZE, 0x22)
    struct.pack_into('<H', image, _OPTIONAL, 0x20B)
    struct.pack_into('<H', image, _OPTIONAL + 68, 2)
    struct.pack_into('<I', image, _OPTIONAL + 108, 16)
    return bytes(image)


def inspect_fixture(image, case):
    """Return synthetic findings, not an artifact identity or authorization.

    These checks intentionally refuse conventional executable images: no sections,
    entry point, data directories, overlay, or other non-fixture bytes are allowed.
    This is not a general PE parser and cannot establish publisher trust.
    """
    if type(image) is not bytes or len(image) != _END:
        return (Finding.FIXTURE_BOUNDARY,)
    if image[0x40:0x40 + len(_FIXTURE_TAG)] != _FIXTURE_TAG:
        return (Finding.FIXTURE_BOUNDARY,)
    if (image[:2] != b"MZ" or struct.unpack_from('<I', image, 0x3C)[0] != _PE_OFFSET
            or image[_PE_OFFSET:_PE_OFFSET + 4] != b"PE\0\0"):
        return (Finding.PE_HEADER,)
    machine, sections = struct.unpack_from('<HH', image, _COFF)
    opt_size, flags, magic = struct.unpack_from('<HHH', image, _COFF + 16)
    if opt_size != _OPTIONAL_SIZE:
        return (Finding.PE_HEADER,)
    if machine != 0x8664 or magic != 0x20B or not flags & 0x02 or flags & 0x2000:
        return (Finding.IMAGE_KIND,)
    if struct.unpack_from('<H', image, _OPTIONAL + 68)[0] != 2:
        return (Finding.SUBSYSTEM,)
    # Exact comparison also catches nonzero code/entrypoint, any certificate
    # directory, section flags, and bytes in unexpected header fields.
    if sections != 0 or image != inert_fixture_header():
        return (Finding.NOT_INERT,)
    findings = []
    # Exact synthetic text only, never a permissive words-based approval test.
    if case.terms != FixtureCase.terms:
        findings.append(Finding.TERMS)
    if case.separate_lineage is not True:
        findings.append(Finding.LINEAGE)
    if case.rights_reviewed is not True:
        findings.append(Finding.RIGHTS)
    if case.publisher_reviewed is not True:
        findings.append(Finding.TRUST)
    return tuple(findings)
