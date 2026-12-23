"""Every third-party component linked or embedded in a release has its license text in the tree."""

import shutil
import unittest
from pathlib import Path

from collect_third_party_licenses import ROOT, go_modules, license_files

LICENSES = ROOT / "THIRD-PARTY-LICENSES"
EMBEDDED = ("leaflet", "pocketbase-js-sdk", "uplot", "prismjs", "shablon", "ibm-plex-sans", "ibm-plex-mono")


class ThirdPartyLicenseTests(unittest.TestCase):
    @unittest.skipUnless(shutil.which("go"), "go is not installed")
    def test_every_linked_go_module_has_a_license_file(self):
        missing = [f"{path}@{version}" for path, version, _ in go_modules()
                   if not any((LICENSES / "go" / f"{path}@{version}").glob("*"))]
        self.assertEqual(missing, [], "run scripts/collect_third_party_licenses.py")

    @unittest.skipUnless(shutil.which("go"), "go is not installed")
    def test_licenses_of_code_bundled_inside_a_module_are_included(self):
        for module, version, directory in go_modules():
            source = Path(directory)
            for file in license_files(source):
                copy = LICENSES / "go" / f"{module}@{version}" / file.relative_to(source)
                with self.subTest(str(copy.relative_to(LICENSES))):
                    self.assertTrue(copy.is_file() and copy.read_bytes() == file.read_bytes())

    def test_the_unicode_notice_of_the_generated_regexp_tables_is_shipped(self):
        self.assertTrue(list((LICENSES / "go").glob("github.com/dlclark/regexp2/v2@*/internal/unicodegen/UNICODE-LICENSE.txt")))

    def test_the_attribution_of_the_ported_regexp_engine_is_shipped(self):
        self.assertTrue(list((LICENSES / "go").glob("github.com/dlclark/regexp2/v2@*/ATTRIB")))

    def test_the_go_standard_library_and_embedded_dashboard_assets_are_covered(self):
        self.assertTrue((LICENSES / "go/std/LICENSE").is_file())
        for name in EMBEDDED:
            with self.subTest(name):
                self.assertTrue(any((LICENSES / "dashboard" / name).glob("LICENSE*")), name)

    def test_release_archives_ship_both_license_trees(self):
        config = (ROOT / ".goreleaser.yaml").read_text()
        archives = config.split("\narchives:\n", 1)[1].split("\nchecksum:\n", 1)[0].split("\n  - id: ")
        self.assertEqual(len(archives), 2)
        for archive in archives:
            self.assertIn("- THIRD-PARTY-LICENSES/go/**/*", archive)
        self.assertIn("- THIRD-PARTY-LICENSES/dashboard/**/*", archives[0])


if __name__ == "__main__":
    unittest.main()
