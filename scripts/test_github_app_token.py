"""App JWT minting: signature verifies with the public key; missing config fails closed."""

import base64
import json
import os
import subprocess
import tempfile
import unittest

import github_app_token
from github_app_token import app_jwt, check_token


def unb64(part):
    return base64.urlsafe_b64decode(part + "=" * (-len(part) % 4))


class AppTokenTests(unittest.TestCase):
    def test_jwt_is_rs256_signed_and_short_lived(self):
        with tempfile.TemporaryDirectory() as tmp:
            key, pub = os.path.join(tmp, "k.pem"), os.path.join(tmp, "p.pem")
            subprocess.run(["openssl", "genrsa", "-out", key, "2048"], check=True, capture_output=True)
            subprocess.run(["openssl", "rsa", "-in", key, "-pubout", "-out", pub], check=True, capture_output=True)
            with open(key) as fh:
                pem = fh.read()
            token = app_jwt("12345", pem, now=1_000_000)
            header, payload, sig = token.split(".")
            self.assertEqual(json.loads(unb64(header))["alg"], "RS256")
            claims = json.loads(unb64(payload))
            self.assertEqual(claims["iss"], "12345")
            self.assertLessEqual(claims["exp"] - claims["iat"], 600)
            sig_file = os.path.join(tmp, "sig")
            with open(sig_file, "wb") as fh:
                fh.write(unb64(sig))
            verify = subprocess.run(["openssl", "dgst", "-sha256", "-verify", pub, "-signature", sig_file],
                                    input=f"{header}.{payload}".encode(), capture_output=True)
            self.assertEqual(verify.returncode, 0, verify.stderr)

    def test_unconfigured_app_fails_closed(self):
        for app_id, key in (("", "-----BEGIN " "PRIVATE KEY-----"), ("123", ""), ("abc", "-----BEGIN RSA " "PRIVATE KEY-----")):
            with self.subTest(app_id=app_id), self.assertRaises(ValueError):
                app_jwt(app_id, key)

    def test_one_line_pem_with_literal_backslash_n_is_normalised(self):
        with tempfile.TemporaryDirectory() as tmp:
            key = os.path.join(tmp, "k.pem")
            subprocess.run(["openssl", "genrsa", "-out", key, "2048"], check=True, capture_output=True)
            with open(key) as fh:
                pem = fh.read()
            token = app_jwt("12345", pem.strip().replace("\n", "\\n"), now=1_000_000)
            self.assertEqual(token.count("."), 2)

    def test_malformed_pem_rejected_with_clear_error(self):
        with self.assertRaisesRegex(ValueError, "multi-line PEM"):
            app_jwt("123", "-----BEGIN " "PRIVATE KEY----- garbage -----END " "PRIVATE KEY-----")

    def test_token_permissions_must_be_exactly_statuses_write(self):
        check_token({"token": "t", "permissions": {"statuses": "write"}})
        check_token({"token": "t", "permissions": {"statuses": "write", "metadata": "read"}})
        for perms in ({"statuses": "write", "contents": "read"}, {"statuses": "read"}, {"contents": "write"},
                      {"statuses": "write", "metadata": "write"}, {}):
            with self.subTest(perms=perms), self.assertRaises(ValueError):
                check_token({"token": "t", "permissions": perms})
        with self.assertRaises(ValueError):
            check_token({"permissions": {"statuses": "write"}})

    def test_json_bodies_are_sent_with_json_content_type(self):
        seen = {}

        class Resp:
            def __enter__(self): return self
            def __exit__(self, *a): return False
            def read(self): return b"{}"

        def fake_urlopen(req, timeout):
            seen["type"] = req.get_header("Content-type")
            return Resp()
        original, github_app_token.urllib.request.urlopen = github_app_token.urllib.request.urlopen, fake_urlopen
        try:
            github_app_token.request("POST", "https://api.github.com/x", "jwt", {"a": 1})
        finally:
            github_app_token.urllib.request.urlopen = original
        self.assertEqual(seen["type"], "application/json")


if __name__ == "__main__":
    unittest.main()
