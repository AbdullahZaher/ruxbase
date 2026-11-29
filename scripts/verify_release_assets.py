#!/usr/bin/env python3
"""Compare GitHub draft asset digests against the exact local publish set."""

import hashlib
import json
import sys
from pathlib import Path


def verify_assets(pages, paths):
    expected = {}
    for path in paths:
        if path.name in expected:
            raise ValueError(f"duplicate local asset: {path.name}")
        with path.open("rb") as source:
            expected[path.name] = "sha256:" + hashlib.file_digest(source, "sha256").hexdigest()

    actual = {}
    for page in pages:
        for asset in page:
            name = asset["name"]
            if name in actual or asset.get("state") != "uploaded":
                raise ValueError(f"duplicate or incomplete GitHub asset: {name}")
            actual[name] = asset.get("digest")

    if not expected or expected.keys() != actual.keys():
        raise ValueError("GitHub draft does not contain exactly the expected asset names")
    for name, digest in expected.items():
        if actual[name] != digest:
            raise ValueError(f"GitHub draft asset has a missing or different digest: {name}")


if __name__ == "__main__":
    try:
        verify_assets(json.load(sys.stdin), [Path(path) for path in sys.argv[1:]])
    except (ValueError, OSError, KeyError, TypeError) as exc:
        sys.exit(f"Release asset verification failed: {exc}")
    print("GitHub draft asset digests match the local publish set")
