#!/usr/bin/env python3
"""Decide what a release run may do for a tag: publish it, or only verify it.

Reads `gh api --paginate --slurp .../releases` from stdin and prints the mode.
A draft or a mutable release stops the run before anything is built.
"""

import json
import sys


def release_state(pages, tag):
    found = [release for page in pages for release in page if release["tag_name"] == tag]
    if not found:
        return "publish"
    if len(found) > 1:
        raise ValueError(f"more than one release exists for {tag}; inspect them before any rerun")
    if found[0]["draft"]:
        raise ValueError(f"a draft release already exists for {tag}; inspect it before any rerun")
    if found[0].get("immutable") is not True:
        raise ValueError(f"the published release for {tag} is not immutable")
    return "verify"


if __name__ == "__main__":
    try:
        print(release_state(json.load(sys.stdin), sys.argv[1]))
    except (ValueError, KeyError, TypeError, IndexError) as exc:
        sys.exit(f"Release state check failed: {exc}")
