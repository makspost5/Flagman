"""Tests for hubverify: the signature of a hub release, checked by fm before it installs one."""
from __future__ import annotations

import base64
import hashlib
import time
import unittest
from unittest import mock

from tests import ecdsa_testkey, helpers
from taskgraph import hubverify

FIX = helpers.ROOT / "tests" / "fixtures" / "hubverify"
REPO_KEY = (helpers.ROOT / "hub" / "cosign.pub").read_bytes()


class VerifyTests(unittest.TestCase):
    def setUp(self):
        self.pub = (FIX / "test.pub").read_bytes()
        self.data = (FIX / "data.bin").read_bytes()
        self.sig = (FIX / "data.sig").read_bytes()

    def test_openssl_vector(self):
        self.assertTrue(hubverify.verify(self.pub, self.data, self.sig))

    def test_tampered_data(self):
        self.assertFalse(hubverify.verify(self.pub, self.data + b"x", self.sig))

    def test_tampered_sig(self):
        bad = bytearray(self.sig)
        bad[-1] ^= 1
        self.assertFalse(hubverify.verify(self.pub, self.data, bytes(bad)))

    def test_other_key(self):
        self.assertFalse(hubverify.verify(REPO_KEY, self.data, self.sig))

    def test_bad_der(self):
        for junk in (b"", b"\x30\x00", b"\x30\x06\x02\x01\x00\x02\x01\x01", b"garbage" * 10,
                     self.sig[:-3]):
            self.assertFalse(hubverify.verify(self.pub, self.data, junk), junk)

    def test_bad_key(self):
        with self.assertRaises(hubverify.VerifyError):
            hubverify.verify(b"-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n",
                             self.data, self.sig)

    def test_real_release(self):
        sums = (FIX / "rc3" / "SHA256SUMS").read_bytes()
        sig = base64.b64decode((FIX / "rc3" / "SHA256SUMS.sig").read_bytes())
        self.assertTrue(hubverify.verify(REPO_KEY, sums, sig))
        self.assertFalse(hubverify.verify(REPO_KEY, sums.replace(b"c9", b"c8", 1), sig))

    def test_bundled_key_is_the_repo_key(self):
        self.assertEqual(hubverify.KEY_FILE.read_bytes(), REPO_KEY)

    def test_testkey_roundtrip(self):
        self.assertTrue(hubverify.verify(ecdsa_testkey.PUBLIC_PEM, b"abc", ecdsa_testkey.sign(b"abc")))

    def test_fast_enough(self):
        start = time.monotonic()
        for _ in range(3):
            hubverify.verify(self.pub, self.data, self.sig)
        self.assertLess(time.monotonic() - start, 5)


class SumsTests(unittest.TestCase):
    def test_parse_sums(self):
        h = "a" * 64
        got = hubverify.parse_sums(f"{h}  one.tar.gz\n{h.upper()} *two.zip\n\n")
        self.assertEqual(got, {"one.tar.gz": h, "two.zip": h})

    def test_parse_sums_junk(self):
        for junk in ("not a line\n", "abc  short.tar.gz\n", "a" * 64 + "  \n"):
            with self.assertRaises(hubverify.VerifyError):
                hubverify.parse_sums(junk)

    def test_parse_real_sums(self):
        names = hubverify.parse_sums((FIX / "rc3" / "SHA256SUMS").read_text())
        self.assertIn("flagman-hub_2.0.0-rc.3_windows_amd64.zip", names)


class CheckReleaseTests(unittest.TestCase):
    def setUp(self):
        p = mock.patch.object(hubverify, "KEY_FILE", FIX / "test.pub")
        p.start()
        self.addCleanup(p.stop)
        self.archive = b"the archive"
        self.name = "flagman-hub_2.0.0_linux_amd64.tar.gz"
        self.sums = (f"{hashlib.sha256(self.archive).hexdigest()}  {self.name}\n"
                     f"{'0' * 64}  other.zip\n").encode()

    def sig(self, data: bytes) -> bytes:
        return base64.b64encode(ecdsa_testkey.sign(data))

    def test_ok(self):
        hubverify.check_release(self.sums, self.sig(self.sums), self.name, self.archive)

    def test_signature_not_of_these_sums(self):
        with self.assertRaisesRegex(hubverify.VerifyError, "signature"):
            hubverify.check_release(self.sums, self.sig(b"other"), self.name, self.archive)

    def test_signature_not_base64(self):
        with self.assertRaisesRegex(hubverify.VerifyError, "signature"):
            hubverify.check_release(self.sums, b"%%%", self.name, self.archive)

    def test_name_not_listed(self):
        with self.assertRaisesRegex(hubverify.VerifyError, "not listed"):
            hubverify.check_release(self.sums, self.sig(self.sums), "flagman-hub_2.0.0_x.zip", self.archive)

    def test_hash_mismatch(self):
        with self.assertRaisesRegex(hubverify.VerifyError, "SHA-256"):
            hubverify.check_release(self.sums, self.sig(self.sums), self.name, self.archive + b"!")

    def test_real_key_refuses_test_signature(self):
        with mock.patch.object(hubverify, "KEY_FILE", helpers.ROOT / "hub" / "cosign.pub"):
            with self.assertRaisesRegex(hubverify.VerifyError, "signature"):
                hubverify.check_release(self.sums, self.sig(self.sums), self.name, self.archive)


if __name__ == "__main__":
    unittest.main()
