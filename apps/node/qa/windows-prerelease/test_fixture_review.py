import struct
import unittest
from dataclasses import replace

from fixture_review import Finding, FixtureCase, inert_fixture_header, inspect_fixture


class FixtureReviewTest(unittest.TestCase):
    def setUp(self):
        self.header = inert_fixture_header()
        self.case = FixtureCase(separate_lineage=True, rights_reviewed=True,
                                publisher_reviewed=True)

    def edit(self, offset, value, fmt='<H'):
        candidate = bytearray(self.header)
        struct.pack_into(fmt, candidate, offset, value)
        return bytes(candidate)

    def test_matching_fixture_exercises_checks_only(self):
        self.assertEqual(inspect_fixture(self.header, self.case), ())

    def test_no_actual_bytes_or_path_inputs(self):
        for candidate in (b'', self.header[:-1], self.header + b'overlay',
                          bytes(len(self.header)), bytearray(self.header),
                          'AetherHubSetup-CUDA-Internal.exe', self.edit(0x40, 0)):
            with self.subTest(candidate_type=type(candidate)):
                self.assertEqual(inspect_fixture(candidate, self.case), (Finding.FIXTURE_BOUNDARY,))

    def test_fixed_pe_framing(self):
        for offset, value, fmt in ((0, 0, '<H'), (0x3c, 0xffffffff, '<I'),
                                   (0x80, 0, '<H'), (0x94, 0, '<H')):
            with self.subTest(offset=offset):
                self.assertEqual(inspect_fixture(self.edit(offset, value, fmt), self.case),
                                 (Finding.PE_HEADER,))

    def test_amd64_pe32plus_executable_only(self):
        for offset, value in ((0x84, 0x14c), (0x84, 0xaa64), (0x96, 0x2022),
                              (0x96, 0x20), (0x98, 0x10b)):
            with self.subTest(offset=offset, value=value):
                self.assertEqual(inspect_fixture(self.edit(offset, value), self.case),
                                 (Finding.IMAGE_KIND,))

    def test_gui_only(self):
        self.assertEqual(inspect_fixture(self.edit(0x98 + 68, 3), self.case),
                         (Finding.SUBSYSTEM,))

    def test_executable_or_certificate_layout_is_not_a_fixture(self):
        for offset in (0x86, 0x98 + 16, 0x98 + 112 + 4 * 8, 0x98 + 112 + 4 * 8 + 4):
            with self.subTest(offset=offset):
                self.assertEqual(inspect_fixture(self.edit(offset, 1), self.case),
                                 (Finding.NOT_INERT,))

    def test_real_internal_marker_and_unknown_terms_fail(self):
        for terms in (b'NOT APPROVED FOR PUBLICATION', b'DRAFT', b'',
                      b'Unauthorized ' + FixtureCase.terms, None):
            with self.subTest(terms=terms):
                self.assertEqual(inspect_fixture(self.header, replace(self.case, terms=terms)),
                                 (Finding.TERMS,))

    def test_each_external_review_is_independent(self):
        expectations = {'separate_lineage': Finding.LINEAGE, 'rights_reviewed': Finding.RIGHTS,
                        'publisher_reviewed': Finding.TRUST}
        for field, expected in expectations.items():
            for unreviewed in (False, 1, 'yes'):
                with self.subTest(field=field, unreviewed=unreviewed):
                    case = replace(self.case, **{field: unreviewed})
                    self.assertEqual(inspect_fixture(self.header, case), (expected,))
        self.assertEqual(inspect_fixture(self.header, FixtureCase()), tuple(expectations.values()))
