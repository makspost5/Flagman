"""The signature of a hub release: fm checks it before it installs a hub (fm hub install).

A release lists the SHA-256 of its files in SHA256SUMS and signs that file with the project's
cosign key: SHA256SUMS.sig is the base64 of a DER ECDSA P-256 signature over SHA-256 of the
file, the same that `openssl dgst -sha256 -verify` checks (docs/hub/releases.md). The public
key ships with the plugin (hub-signing.pub, the same as hub/cosign.pub in the repository), so
a release replaced on GitHub does not pass.

Python's standard library has no ECDSA, so the check is done here. It only verifies: no secret
is involved, so it need not run in constant time.
"""
from __future__ import annotations

import base64
import binascii
import hashlib
import re
from pathlib import Path

KEY_FILE = Path(__file__).with_name("hub-signing.pub")


class VerifyError(Exception):
    """The release does not check out."""


# NIST P-256 (SEC 2, secp256r1)
P = 0xFFFFFFFF00000001000000000000000000000000FFFFFFFFFFFFFFFFFFFFFFFF
N = 0xFFFFFFFF00000000FFFFFFFFFFFFFFFFBCE6FAADA7179E84F3B9CAC2FC632551
B = 0x5AC635D8AA3A93E7B3EBBD55769886BC651D06B0CC53B0F63BCE3C3E27D2604B
G = (0x6B17D1F2E12C4247F8BCE6E563A440F277037D812DEB33A0F4A13945D898C296,
     0x4FE342E2FE1A7F9B8EE7EB4A7C0F9E162BCE33576B315ECECBB6406837BF51F5)

# SubjectPublicKeyInfo of an uncompressed P-256 key, up to the point: SEQUENCE { SEQUENCE {
# id-ecPublicKey, prime256v1 }, BIT STRING (no unused bits) 04 X Y }
_SPKI_HEAD = bytes.fromhex("3059301306072a8648ce3d020106082a8648ce3d030107034200")


def _on_curve(x: int, y: int) -> bool:
    return 0 <= x < P and 0 <= y < P and (y * y - (x * x * x - 3 * x + B)) % P == 0


# points in Jacobian coordinates (X, Y, Z); Z == 0 is the point at infinity
def _double(p):
    x, y, z = p
    if z == 0 or y == 0:
        return (1, 1, 0)
    yy = y * y % P
    s = 4 * x * yy % P
    m = 3 * (x - z * z) * (x + z * z) % P  # a = -3
    x3 = (m * m - 2 * s) % P
    y3 = (m * (s - x3) - 8 * yy * yy) % P
    z3 = 2 * y * z % P
    return (x3, y3, z3)


def _add(p, q):
    if p[2] == 0:
        return q
    if q[2] == 0:
        return p
    x1, y1, z1 = p
    x2, y2, z2 = q
    z1z1, z2z2 = z1 * z1 % P, z2 * z2 % P
    u1, u2 = x1 * z2z2 % P, x2 * z1z1 % P
    s1, s2 = y1 * z2 * z2z2 % P, y2 * z1 * z1z1 % P
    if u1 == u2:
        return _double(p) if s1 == s2 else (1, 1, 0)
    h, r = (u2 - u1) % P, (s2 - s1) % P
    hh = h * h % P
    hhh = h * hh % P
    v = u1 * hh % P
    x3 = (r * r - hhh - 2 * v) % P
    y3 = (r * (v - x3) - s1 * hhh) % P
    z3 = h * z1 * z2 % P
    return (x3, y3, z3)


def _affine(p):
    if p[2] == 0:
        return None
    zi = pow(p[2], -1, P)
    zi2 = zi * zi % P
    return (p[0] * zi2 % P, p[1] * zi2 * zi % P)


def _mul(k: int, point) -> tuple:
    acc = (1, 1, 0)
    for bit in bin(k)[2:]:
        acc = _double(acc)
        if bit == "1":
            acc = _add(acc, point)
    return acc


def point_mul(k: int, point: tuple) -> tuple | None:
    """k times the affine point; None for the point at infinity."""
    return _affine(_mul(k, (point[0], point[1], 1)))


def _public_point(pem: bytes) -> tuple:
    text = pem.decode("ascii", "replace")
    m = re.search(r"-----BEGIN PUBLIC KEY-----(.*?)-----END PUBLIC KEY-----", text, re.S)
    if not m:
        raise VerifyError("the signing key is not a PEM public key")
    try:
        der = base64.b64decode("".join(m.group(1).split()), validate=True)
    except (binascii.Error, ValueError):
        raise VerifyError("the signing key is not valid base64") from None
    if len(der) != len(_SPKI_HEAD) + 65 or not der.startswith(_SPKI_HEAD) or der[len(_SPKI_HEAD)] != 4:
        raise VerifyError("the signing key is not an uncompressed ECDSA P-256 key")
    body = der[len(_SPKI_HEAD) + 1:]
    x, y = int.from_bytes(body[:32], "big"), int.from_bytes(body[32:], "big")
    if not _on_curve(x, y):
        raise VerifyError("the signing key is not a point of P-256")
    return (x, y)


def _der_ints(sig: bytes) -> tuple | None:
    """(r, s) of a DER SEQUENCE { INTEGER r, INTEGER s }, or None."""
    if len(sig) < 8 or sig[0] != 0x30 or sig[1] != len(sig) - 2:
        return None
    out, i = [], 2
    for _ in range(2):
        if i + 2 > len(sig) or sig[i] != 0x02:
            return None
        n = sig[i + 1]
        body = sig[i + 2:i + 2 + n]
        if n == 0 or len(body) != n or body[0] & 0x80 or (n > 1 and body[0] == 0 and not body[1] & 0x80):
            return None
        out.append(int.from_bytes(body, "big"))
        i += 2 + n
    return tuple(out) if i == len(sig) else None


def verify(pem: bytes, data: bytes, sig_der: bytes) -> bool:
    """Whether sig_der is an ECDSA P-256 / SHA-256 signature of data by the key in pem.
    A bad signature is False; a key that is not a P-256 public key raises VerifyError."""
    q = _public_point(pem)
    rs = _der_ints(sig_der)
    if rs is None:
        return False
    r, s = rs
    if not (1 <= r < N and 1 <= s < N):
        return False
    e = int.from_bytes(hashlib.sha256(data).digest(), "big")
    w = pow(s, -1, N)
    point = _affine(_add(_mul(e * w % N, (G[0], G[1], 1)), _mul(r * w % N, (q[0], q[1], 1))))
    return point is not None and point[0] % N == r


_SUMS_LINE = re.compile(r"^([0-9a-fA-F]{64}) [ *](\S.*)$")


def parse_sums(text: str) -> dict:
    """SHA256SUMS in the format of sha256sum: {file name: lower-case hex digest}."""
    out = {}
    for line in text.splitlines():
        if not line.strip():
            continue
        m = _SUMS_LINE.match(line.rstrip("\r"))
        if not m:
            raise VerifyError("SHA256SUMS has a line that is not 'HASH  NAME': %r" % line[:80])
        out[m.group(2)] = m.group(1).lower()
    return out


def check_release(sums: bytes, sig_b64: bytes, name: str, archive: bytes) -> None:
    """Check SHA256SUMS against its signature with the key in KEY_FILE, then the archive
    `name` against SHA256SUMS. Raises VerifyError with the reason."""
    try:
        sig = base64.b64decode(b"".join(sig_b64.split()), validate=True)
    except (binascii.Error, ValueError):
        raise VerifyError("SHA256SUMS.sig is not a base64 signature") from None
    if not verify(KEY_FILE.read_bytes(), sums, sig):
        raise VerifyError("the signature of SHA256SUMS does not match the Flagman release key")
    try:
        listed = parse_sums(sums.decode("utf-8"))
    except UnicodeDecodeError:
        raise VerifyError("SHA256SUMS is not text") from None
    if name not in listed:
        raise VerifyError("%s is not listed in SHA256SUMS" % name)
    if hashlib.sha256(archive).hexdigest() != listed[name]:
        raise VerifyError("the SHA-256 of %s differs from SHA256SUMS" % name)
