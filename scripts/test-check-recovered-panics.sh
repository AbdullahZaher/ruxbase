#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
temp="$(mktemp -d)"
trap 'rm -rf "$temp"' EXIT
printf '%s\n' '{"Action":"output","Package":"github.com/AbdullahZaher/ruxbase/tools/routine","Test":"TestFireAndForget","Output":"RECOVERED FROM PANIC: test_recover\n"}' > "$temp/allowed"
bash scripts/check-recovered-panics.sh "$temp/allowed"
printf '%s\n' '{"Action":"output","Package":"github.com/AbdullahZaher/ruxbase/apis","Test":"TestFireAndForget","Output":"RECOVERED FROM PANIC: test_recover\n"}' > "$temp/rejected"
if bash scripts/check-recovered-panics.sh "$temp/rejected"; then
  echo "Unexpected recovered panic was accepted" >&2
  exit 1
fi
printf '%s\n' '{"Action":"output","Package":"github.com/AbdullahZaher/ruxbase/tools/routine","Test":"TestFireAndForget","Output":"RECOVERED FROM PANIC: nil pointer\n"}' > "$temp/rejected"
if bash scripts/check-recovered-panics.sh "$temp/rejected"; then
  echo "Wrong panic reason was accepted" >&2
  exit 1
fi
