"""App JWT minting: signature verifies with the public key; missing config fails closed."""

import base64
import json
import os
import subprocess
import tempfile
import unittest

from github_app_token import app_jwt


def unb64(part):
    return base64.urlsafe_b64decode(part + "=" * (-len(part) % 4))


class AppTokenTests(unittest.TestCase):
    def test_jwt_is_rs256_signed_and_short_lived(self):
        with tempfile.TemporaryDirectory() as tmp:
            key, pub = os.path.join(tmp, "k.pem"), os.path.join(tmp, "p.pem")
            subprocess.run(["openssl", "genrsa", "-out", key, "2048"], check=True, capture_output=True)
            subprocess.run(["openssl", "rsa", "-in", key, "-pubout", "-out", pub], check=True, capture_output=True)
            token = app_jwt("12345", open(key).read(), now=1_000_000)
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
        for app_id, key in (("", "-----BEGIN PRIVATE KEY-----"), ("123", ""), ("abc", "-----BEGIN RSA PRIVATE KEY-----")):
            with self.subTest(app_id=app_id), self.assertRaises(ValueError):
                app_jwt(app_id, key)


if __name__ == "__main__":
    unittest.main()
