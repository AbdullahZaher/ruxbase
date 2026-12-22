#!/usr/bin/env bash
# Scan a commit range for committed secrets. Findings are fully redacted and no report is written.
set -euo pipefail

range=${1:-}
if [[ -z "$range" ]]; then
  echo "usage: $0 <git log range>" >&2
  exit 2
fi

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
config=${GITLEAKS_CONFIG_FILE:-$root/.gitleaks.toml}

"${GITLEAKS:-gitleaks}" git --config "$config" --redact=100 --no-banner --verbose --exit-code 1 --log-opts="$range" .
