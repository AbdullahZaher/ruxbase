import json
import unittest
from pathlib import Path

import require_tests

WORKFLOW = Path(__file__).resolve().parent.parent / ".github/workflows/release-qualification.yml"


def log(*events):
    return [json.dumps({"Action": action, "Test": test, "Package": "p"}) for action, test in events]


class RequireTestsTest(unittest.TestCase):
    def test_all_required_passed(self):
        self.assertEqual(require_tests.check(log(("pass", "TestA"), ("pass", "TestB")), ["TestA"]), 2)

    def test_any_failure_rejects(self):
        with self.assertRaisesRegex(require_tests.EvidenceError, "failed: TestB"):
            require_tests.check(log(("pass", "TestA"), ("fail", "TestB")), ["TestA"])

    def test_package_failure_without_a_test_rejects(self):
        with self.assertRaisesRegex(require_tests.EvidenceError, "failed: p"):
            require_tests.check(['{"Action":"fail","Package":"p"}'], ["TestA"])

    def test_skipped_or_missing_required_test_rejects(self):
        for events in (log(("skip", "TestA")), log(("pass", "TestB")), []):
            with self.assertRaisesRegex(require_tests.EvidenceError, "did not pass: TestA"):
                require_tests.check(events, ["TestA"])


class QualificationWorkflowTest(unittest.TestCase):
    def test_every_step_fails_on_a_failing_pipeline(self):
        # "shell: bash" runs with -eo pipefail; the default shell does not
        self.assertIn("\ndefaults:\n  run:\n    shell: bash\n", WORKFLOW.read_text())

    def test_every_go_test_run_is_checked(self):
        text = WORKFLOW.read_text()
        self.assertEqual(text.count("go test -json"), 3)
        self.assertEqual(text.count("scripts/require_tests.py"), 3)


if __name__ == "__main__":
    unittest.main()
