"""Fixture-only review handoff. No files, cryptographic pins, or approval output."""

from dataclasses import dataclass
from enum import Enum, auto


class Sample(Enum):
    BASE = auto()
    CUDA_INTERNAL = auto()
    INNER_SIGNED = auto()
    INNER_OTHER = auto()
    OUTER_SIGNED = auto()
    OUTER_OTHER = auto()
    TERMS_FINAL = auto()
    TERMS_OLD = auto()
    TERMS_DRAFT = auto()
    PUBLISHER = auto()
    PUBLISHER_OTHER = auto()
    ACCOUNT_A = auto()
    ACCOUNT_B = auto()


@dataclass(frozen=True)
class SignedGuiWitness:
    image: Sample
    publisher: Sample
    timestamp_reviewed: bool


@dataclass(frozen=True)
class Handoff:
    profile: Sample
    inner: SignedGuiWitness
    outer: SignedGuiWitness
    bundled_inner: Sample
    shown_terms: Sample
    published_terms: Sample
    reviewed_outer: Sample


@dataclass(frozen=True)
class Consent:
    accepted: bool
    account: Sample
    artifact: Sample
    terms: Sample


def handoff_findings(case, receipt, requester):
    """Encode only fixture release handoff invariants, not authority or verification."""
    if (type(case) is not Handoff or type(case.inner) is not SignedGuiWitness
            or type(case.outer) is not SignedGuiWitness or type(receipt) is not Consent):
        return ("not-fixture",)
    findings = []
    if case.profile is not Sample.BASE:
        findings.append("base-only")
    if (case.inner.image is not Sample.INNER_SIGNED
            or case.outer.image is not Sample.OUTER_SIGNED
            or case.reviewed_outer is not case.outer.image
            or case.bundled_inner is not case.inner.image):
        findings.append("signed-byte-binding")
    if (case.inner.publisher is not Sample.PUBLISHER or case.outer.publisher is not Sample.PUBLISHER
            or case.inner.timestamp_reviewed is not True or case.outer.timestamp_reviewed is not True):
        findings.append("independent-publisher-and-timestamp")
    if case.shown_terms is not Sample.TERMS_FINAL or case.published_terms is not case.shown_terms:
        findings.append("terms-binding")
    if (receipt.accepted is not True or type(requester) is not Sample
            or requester not in (Sample.ACCOUNT_A, Sample.ACCOUNT_B)
            or receipt.account is not requester or receipt.artifact is not case.outer.image
            or receipt.terms is not case.published_terms):
        findings.append("fresh-same-account-consent")
    return tuple(findings)
