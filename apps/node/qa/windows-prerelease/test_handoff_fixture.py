import unittest
from dataclasses import replace

from handoff_fixture import Consent, Handoff, Sample as S, SignedGuiWitness, handoff_findings


class HandoffFixtureTest(unittest.TestCase):
    def setUp(self):
        inner = SignedGuiWitness(S.INNER_SIGNED, S.PUBLISHER, True)
        outer = SignedGuiWitness(S.OUTER_SIGNED, S.PUBLISHER, True)
        self.bundle = Handoff(S.BASE, inner, outer, S.INNER_SIGNED, S.TERMS_FINAL,
                              S.TERMS_FINAL, S.OUTER_SIGNED)
        self.consent = Consent(True, S.ACCOUNT_A, S.OUTER_SIGNED, S.TERMS_FINAL)

    def review(self, bundle=None, consent=None, requester=S.ACCOUNT_A):
        return handoff_findings(self.bundle if bundle is None else bundle,
                                self.consent if consent is None else consent, requester)

    def test_complete_fixture(self):
        self.assertEqual(self.review(), ())

    def test_base_only_rejects_internal_cuda(self):
        self.assertEqual(self.review(replace(self.bundle, profile=S.CUDA_INTERNAL)), ('base-only',))

    def test_review_is_bound_to_signed_inner_and_outer(self):
        for change in ({'bundled_inner': S.INNER_OTHER}, {'reviewed_outer': S.OUTER_OTHER},
                       {'inner': replace(self.bundle.inner, image=S.INNER_OTHER)}):
            with self.subTest(change=change):
                self.assertEqual(self.review(replace(self.bundle, **change)), ('signed-byte-binding',))

    def test_publisher_and_timestamp_both_layers(self):
        for field in ('inner', 'outer'):
            for mutation in ({'publisher': S.PUBLISHER_OTHER}, {'timestamp_reviewed': False}):
                with self.subTest(field=field, mutation=mutation):
                    changed = replace(getattr(self.bundle, field), **mutation)
                    self.assertEqual(self.review(replace(self.bundle, **{field: changed})),
                                     ('independent-publisher-and-timestamp',))

    def test_terms_need_exact_final_copy_in_installer_and_web(self):
        self.assertEqual(self.review(replace(self.bundle, shown_terms=S.TERMS_OLD)), ('terms-binding',))
        draft = replace(self.bundle, shown_terms=S.TERMS_DRAFT, published_terms=S.TERMS_DRAFT)
        self.assertEqual(self.review(draft, replace(self.consent, terms=S.TERMS_DRAFT)), ('terms-binding',))

    def test_consent_bound_to_requester_outer_terms_and_acceptance(self):
        for mutation in ({'account': S.ACCOUNT_B}, {'artifact': S.OUTER_OTHER},
                         {'terms': S.TERMS_OLD}, {'accepted': False}, {'accepted': 1}):
            with self.subTest(mutation=mutation):
                self.assertEqual(self.review(consent=replace(self.consent, **mutation)),
                                 ('fresh-same-account-consent',))
        self.assertEqual(self.review(requester=S.ACCOUNT_B), ('fresh-same-account-consent',))

    def test_missing_or_non_fixture_metadata(self):
        self.assertEqual(handoff_findings(self.bundle, {}, S.ACCOUNT_A), ('not-fixture',))
        self.assertEqual(self.review(replace(self.bundle, inner=None)), ('not-fixture',))
