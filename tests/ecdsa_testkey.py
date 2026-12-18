"""A test-only ECDSA P-256 key and a signer for it, to make signed hub releases in tests.

The public half is tests/fixtures/hubverify/test.pub (made with openssl). Never used outside
the tests: fm checks releases against the key shipped in the plugin.
"""
from __future__ import annotations

import hashlib
import secrets

from tests import helpers  # noqa: F401  (sys.path)
from taskgraph import hubverify

PRIVATE = 0x37f5393fc22d32a3de8d742a3bebfdc703125fd28064b5203f884fa63c9234e6
PUBLIC_PEM = (helpers.ROOT / "tests" / "fixtures" / "hubverify" / "test.pub").read_bytes()


def _der_int(v: int) -> bytes:
    b = v.to_bytes((v.bit_length() + 8) // 8, "big")  # a leading zero keeps it positive
    return b"\x02" + bytes([len(b)]) + b


def sign(data: bytes) -> bytes:
    """A DER ECDSA-SHA256 signature of `data`, as openssl dgst -sign makes."""
    n = hubverify.N
    e = int.from_bytes(hashlib.sha256(data).digest(), "big")
    while True:
        k = secrets.randbelow(n - 1) + 1
        x, _ = hubverify.point_mul(k, hubverify.G)
        r = x % n
        s = pow(k, -1, n) * (e + r * PRIVATE) % n
        if r and s:
            body = _der_int(r) + _der_int(s)
            return b"\x30" + bytes([len(body)]) + body
