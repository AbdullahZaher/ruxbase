#!/usr/bin/env bash
# Generates reproducible release-candidate provenance metadata and verifies supply-chain integrity.
set -euo pipefail

COMMIT_SHA="$(git rev-parse HEAD)"
TREE_SHA="$(git rev-parse 'HEAD^{tree}')"
GO_VERSION="$(go version)"
NODE_VERSION="$(node --version 2>/dev/null || echo 'unavailable')"
GENERATED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

echo "Verifying Go module checksums..." >&2
go mod verify >&2

TMP_BIN="$(mktemp -t ruxbase-rc-bin.XXXXXX)"
trap 'rm -f "$TMP_BIN"' EXIT

echo "Building reproducible candidate binary (-trimpath)..." >&2
CGO_ENABLED=0 go build -trimpath -o "$TMP_BIN" ./examples/base

if command -v sha256sum >/dev/null 2>&1; then
  BIN_SHA="$(sha256sum "$TMP_BIN" | awk '{print $1}')"
else
  BIN_SHA="$(shasum -a 256 "$TMP_BIN" | awk '{print $1}')"
fi

python3 - "$COMMIT_SHA" "$TREE_SHA" "$GO_VERSION" "$NODE_VERSION" "$BIN_SHA" "$GENERATED_AT" <<'PY'
import json
import sys
from pathlib import Path

commit, tree, go_ver, node_ver, bin_sha, generated_at = sys.argv[1:7]
manifest = json.loads(Path("upstream/pocketbase.json").read_text(encoding="utf-8"))

payload = {
    "commit": commit,
    "tree": tree,
    "goVersion": go_ver,
    "nodeVersion": node_ver,
    "goModVerified": True,
    "reproducibleBinarySha256": bin_sha,
    "generatedAt": generated_at,
    "versionPolicy": manifest.get("version_policy"),
    "ruxbaseBaseVersion": manifest.get("ruxbase_base_version"),
    "ruxbaseMaintenanceRevision": manifest.get("ruxbase_maintenance_revision"),
    "ruxbaseDisplayVersion": manifest.get("ruxbase_display_version"),
    "publishedRuxbaseVersion": manifest.get("published_ruxbase_version"),
    "publishedUpstreamBaseline": manifest.get("published_upstream_baseline"),
    "upstreamIntegratedVersion": manifest.get("integrated_version"),
    "upstreamIntegratedCommit": manifest.get("integrated_commit"),
    "upstreamIntegratedTree": manifest.get("integrated_tree"),
    "lastReviewedUpstreamVersion": manifest.get("last_reviewed_upstream_version"),
    "lastCertifiedUpstreamVersion": manifest.get("last_certified_upstream_version"),
    "lastMergedUpstreamVersion": manifest.get("last_merged_upstream_version"),
    "releaseQualificationStatus": manifest.get("release_qualification_status"),
}
print(json.dumps(payload, indent=2))
PY
