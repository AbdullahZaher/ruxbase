import json
import unittest
from pathlib import Path


class TestUpstreamRequirements(unittest.TestCase):
    def test_v0423_registry_covers_every_immutable_id(self):
        root = Path(__file__).resolve().parent.parent
        registry = json.loads((root / "upstream/requirements-v0.42.3.json").read_text())
        requirements = registry["requirements"]
        self.assertEqual([row["id"] for row in requirements], [f"UPSYNC-{i:02}" for i in range(1, 43)])
        for row in requirements:
            with self.subTest(id=row["id"]):
                self.assertTrue(row["requirement"])
                self.assertTrue(row["status"])
                self.assertTrue(row["evidence"])
                for path in row["evidence"]:
                    self.assertTrue((root / path).exists(), path)
        self.assertEqual(registry["separate_gates"]["staging_soak"], "W11-05")
        self.assertEqual(registry["separate_gates"]["maintainer_release_authorization"], "W11-08")
        self.assertEqual(requirements[30]["status"], "PENDING_OWNER_REVIEW")
        self.assertEqual(requirements[31]["status"], "PENDING_PROTECTED_MERGE")
        self.assertEqual(requirements[38]["status"], "PENDING_OWNER_AUTHORIZATION")
