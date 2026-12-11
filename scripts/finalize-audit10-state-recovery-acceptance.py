#!/usr/bin/env python3
"""Write the DEV_STATE_RECOVERY_ACCEPTED disposition for one hosted export.

Diagnostic only. Never changes a counter, outcome, gate, exit code or
qualificationPass; always exits 0 after writing a fail-closed result.
"""
import importlib.util
import json
import pathlib
import sys

spec = importlib.util.spec_from_file_location(
    "chains", pathlib.Path(__file__).with_name("compare-audit10-archive-chains.py"))
chains = importlib.util.module_from_spec(spec)
spec.loader.exec_module(chains)


def main():
    if len(sys.argv) not in (2, 3) or (len(sys.argv) == 3 and sys.argv[2] != "--verify-checksums"):
        print("usage: finalize-audit10-state-recovery-acceptance.py EXPORT_DIR [--verify-checksums]", file=sys.stderr)
        return 2
    print(json.dumps(chains.finalize_acceptance(sys.argv[1], len(sys.argv) == 3), sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
