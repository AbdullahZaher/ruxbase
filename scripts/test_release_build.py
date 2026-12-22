"""Release binaries must not carry build-machine paths."""

import re
import unittest
from pathlib import Path

CONFIG = (Path(__file__).resolve().parent.parent / ".goreleaser.yaml").read_text()


class ReleaseBuildTests(unittest.TestCase):
    def test_every_release_build_trims_source_paths(self):
        builds = re.split(r"(?m)^  - id: ", CONFIG.split("\nbuilds:\n", 1)[1].split("\nrelease:\n", 1)[0])[1:]
        self.assertEqual(len(builds), 2)
        for build in builds:
            with self.subTest(build=build.split("\n", 1)[0]):
                self.assertRegex(build, r"(?m)^    flags:\n      - -trimpath$")


if __name__ == "__main__":
    unittest.main()
