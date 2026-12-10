#!/usr/bin/env python3
"""Mint a short-lived, statuses-only installation token for the agent-certification GitHub App.

Used by .github/workflows/agent-certification.yml from the main-only `agent-certification`
environment, so pull request code never sees the App key. Reads AGENT_CERT_APP_ID and
AGENT_CERT_APP_PRIVATE_KEY; prints the token on stdout. Any failure exits non-zero.
"""

from __future__ import annotations

import base64
import json
import os
import subprocess
import sys
import tempfile
import time
import urllib.request

API = os.environ.get("GITHUB_API_URL", "https://api.github.com")


def b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def signing_input(app_id: str, now: int) -> bytes:
    header = b64url(json.dumps({"alg": "RS256", "typ": "JWT"}, separators=(",", ":")).encode())
    payload = b64url(json.dumps({"iat": now - 60, "exp": now + 540, "iss": app_id}, separators=(",", ":")).encode())
    return f"{header}.{payload}".encode()


def app_jwt(app_id: str, private_key: str, now: int | None = None) -> str:
    # Secret stores sometimes hold the PEM on one line with literal backslash-n sequences.
    private_key = private_key.replace("\\n", "\n").strip() + "\n" if private_key else private_key
    lines = private_key.splitlines()
    if not app_id.isdigit() or len(lines) < 3 or not lines[0].startswith("-----BEGIN ") or "PRIVATE KEY-----" not in lines[0] \
            or not lines[-1].startswith("-----END "):
        raise ValueError("agent-certification App ID or private key is not configured as a multi-line PEM")
    unsigned = signing_input(app_id, int(time.time()) if now is None else now)
    with tempfile.NamedTemporaryFile("w", delete=True) as key:
        os.chmod(key.name, 0o600)
        key.write(private_key)
        key.flush()
        signature = subprocess.run(["openssl", "dgst", "-sha256", "-sign", key.name], input=unsigned,
                                   capture_output=True, check=True, timeout=30).stdout
    return f"{unsigned.decode()}.{b64url(signature)}"


def request(method, url, token, body=None):
    headers = {"Authorization": f"Bearer {token}", "Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28"}
    if body is not None:
        headers["Content-Type"] = "application/json"  # urllib would otherwise label the JSON as form data
    req = urllib.request.Request(url, method=method, data=None if body is None else json.dumps(body).encode(), headers=headers)
    with urllib.request.urlopen(req, timeout=30) as resp:
        return json.loads(resp.read() or b"{}")


def main():
    repo = os.environ["GITHUB_REPOSITORY"]
    jwt = app_jwt(os.environ.get("AGENT_CERT_APP_ID", ""), os.environ.get("AGENT_CERT_APP_PRIVATE_KEY", ""))
    installation = request("GET", f"{API}/repos/{repo}/installation", jwt)
    token = request("POST", f"{API}/app/installations/{installation['id']}/access_tokens", jwt, {
        "repositories": [repo.split("/", 1)[1]], "permissions": {"statuses": "write"}})
    check_token(token)
    print(token["token"])


def check_token(token):
    perms = token.get("permissions") or {}
    # GitHub always adds metadata:read to installation tokens; anything else must be absent.
    if not token.get("token") or {k: v for k, v in perms.items() if k != "metadata"} != {"statuses": "write"} \
            or perms.get("metadata", "read") != "read":
        raise ValueError("App token is missing or broader than statuses:write")


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:  # fail closed, never print key material
        print(f"agent-certification App token: FAIL ({type(exc).__name__})", file=sys.stderr)
        raise SystemExit(1)
