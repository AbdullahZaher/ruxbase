#!/usr/bin/env bash
# Reject unexpected recovered runtime panics even when go test exits zero.
set -euo pipefail
test "$#" -eq 1
test -s "$1"
jq -e -s '
  all(.[];
    if .Action == "output" and ((.Output // "") | contains("RECOVERED FROM PANIC:")) then
      .Package == "github.com/AbdullahZaher/ruxbase/tools/routine" and
      .Test == "TestFireAndForget" and
      ((.Output // "") | endswith("RECOVERED FROM PANIC: test_recover\n"))
    else true end
  )
' "$1" >/dev/null || {
  echo "Unexpected recovered panic or invalid test evidence" >&2
  exit 1
}
