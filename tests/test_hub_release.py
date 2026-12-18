"""The hub release script (tools/hub_release.py): names, checksums, archives, signatures.

The steps that run docker, cosign, syft and grype are covered by the hub-release workflow,
which runs the whole release against a local registry on every change to it.
"""
from __future__ import annotations

import base64
import hashlib
import importlib.util
import io
import json
import tarfile
import tempfile
import unittest
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location("hub_release", ROOT / "tools" / "hub_release.py")
hub_release = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(hub_release)
ReleaseError = hub_release.ReleaseError


class PublicKeyTests(unittest.TestCase):
    def test_public_key_and_its_documented_fingerprint(self):
        key = (ROOT / "hub" / "cosign.pub").read_bytes()
        self.assertTrue(key.startswith(b"-----BEGIN PUBLIC KEY-----\n"))
        self.assertTrue(key.endswith(b"-----END PUBLIC KEY-----\n"))
        self.assertEqual(key.count(b"-----BEGIN"), 1)
        self.assertNotIn(b"PRIVATE", key)
        self.assertNotIn(b"\r", key)
        digest = hashlib.sha256(key).hexdigest()
        docs = (ROOT / "docs" / "hub" / "releases.md").read_text(encoding="utf-8")
        self.assertIn(f"{digest}  cosign.pub", docs)


def buildinfo(version: bytes, at: int = 64) -> bytes:
    """A blob with Go build info at offset at, the way the linker writes it since Go 1.18."""
    header = hub_release.BUILDINFO_MAGIC + bytes([8, 2]) + bytes(16)
    return b"\x00" * at + header + bytes([len(version)]) + version + b"\x00" * 40


class ToolchainTests(unittest.TestCase):
    def test_the_dockerfile_go_mod_and_ci_name_the_same_toolchain(self):
        image, go = hub_release.build_toolchain((ROOT / "hub" / "Dockerfile").read_text(encoding="utf-8"))
        self.assertRegex(image, r"^golang:\d+\.\d+\.\d+-[0-9a-z.]+@sha256:[0-9a-f]{64}$")
        gomod = (ROOT / "hub" / "go.mod").read_text(encoding="utf-8")
        self.assertIn(f"\ntoolchain {go}\n", gomod, "go.mod's toolchain line must match hub/Dockerfile")
        ci = (ROOT / ".github" / "workflows" / "hub.yml").read_text(encoding="utf-8")
        self.assertIn(hub_release.GOVULNCHECK, ci)

    def test_build_stage_must_name_the_patch_and_the_digest(self):
        for line in ("FROM --platform=$BUILDPLATFORM golang:1.27-trixie@sha256:" + "a" * 64 + " AS build",
                     "FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie AS build",
                     "FROM golang:1.27.5-trixie@sha256:" + "a" * 64 + " AS build"):
            with self.assertRaises(ReleaseError, msg=line):
                hub_release.build_toolchain(line + "\n")
        self.assertEqual(hub_release.build_toolchain(
            "# x\nFROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:" + "b" * 64 + " AS build\n")[1],
            "go1.27.5")

    def test_binary_go_version(self):
        self.assertEqual(hub_release.binary_go_version(buildinfo(b"go1.27.5")), "go1.27.5")
        self.assertEqual(hub_release.binary_go_version(buildinfo(b"go1.28rc1", at=4096)), "go1.28rc1")
        # the magic off a 16-byte boundary is a string in the program, not the build info
        decoy = b"\x00" * 3 + hub_release.BUILDINFO_MAGIC + bytes([8, 2]) + bytes(16) + b"\x08go1.20.1"
        data = decoy + b"\x00" * (128 - len(decoy)) + buildinfo(b"go1.27.5", at=0)
        self.assertEqual(hub_release.binary_go_version(data), "go1.27.5")
        for bad in (b"no build info here" * 10, buildinfo(b"go1.27.5")[:80],
                    buildinfo(b"not-a-version"), buildinfo(b"go1.27.5").replace(bytes([8, 2]), bytes([8, 0]), 1)):
            with self.assertRaises(ReleaseError):
                hub_release.binary_go_version(bad)


class VersionTests(unittest.TestCase):
    def test_versions(self):
        for good in ["2.0.0", "10.20.30", "2.0.0-rc.1", "0.0.0-dev.abc1234"]:
            hub_release.check_version(good)
        for bad in ["v2.0.0", "2.0", "2.0.0.1", "02.0.0", "2.0.0-", "2.0.0 ", "2.0.0+build", "2.0.0-a/b", ""]:
            with self.assertRaises(ReleaseError, msg=bad):
                hub_release.check_version(bad)

    def test_image_tags(self):
        self.assertEqual(hub_release.image_tags("2.1.3"), ["2.1.3", "2.1"])
        self.assertEqual(hub_release.image_tags("2.1.0-rc.1"), ["2.1.0-rc.1"])

    def test_names(self):
        self.assertEqual(hub_release.binary_archive("2.0.0", "linux/amd64"), "flagman-hub_2.0.0_linux_amd64.tar.gz")
        self.assertEqual(hub_release.binary_archive("2.0.0", "windows/amd64"), "flagman-hub_2.0.0_windows_amd64.zip")
        self.assertEqual(hub_release.image_archive("2.0.0", "linux/arm64"), "flagman-hub_2.0.0_image_linux_arm64.tar")
        self.assertEqual(hub_release.image_sbom("2.0.0", "linux/arm64"), "flagman-hub_2.0.0_image_linux_arm64.cdx.json")
        self.assertEqual(hub_release.bundle_name("2.0.0"), "flagman-hub_2.0.0_offline.tar.gz")


class ChecksumTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self._tmp.name)
        (self.dir / "b.tar.gz").write_bytes(b"bbb")
        (self.dir / "a.zip").write_bytes(b"aaa")

    def tearDown(self):
        self._tmp.cleanup()

    def write_sums(self):
        (self.dir / "SHA256SUMS").write_text(hub_release.checksums(self.dir, ["b.tar.gz", "a.zip"]), encoding="ascii")

    def test_sha256sum_format_sorted(self):
        self.write_sums()
        text = (self.dir / "SHA256SUMS").read_text(encoding="ascii")
        self.assertEqual(text.splitlines()[0],
                         "9834876dcfb05cb167a5c24953eba58c4ac89b1adf57f28f2f9d09af107ee8f0  a.zip")
        self.assertEqual(hub_release.check_checksums(self.dir), ["a.zip", "b.tar.gz"])

    def test_tampered_or_missing_file_fails(self):
        self.write_sums()
        (self.dir / "a.zip").write_bytes(b"aab")
        with self.assertRaisesRegex(ReleaseError, "a.zip: checksum"):
            hub_release.check_checksums(self.dir)
        (self.dir / "a.zip").unlink()
        with self.assertRaisesRegex(ReleaseError, "missing"):
            hub_release.check_checksums(self.dir)

    def test_bad_lines_and_paths_refused(self):
        h = "0" * 64
        for bad in [f"{h} a.zip", f"{h}  ../a.zip", f"{h}  sub/a.zip", f"{h}  ..\\a.zip", f"{h[:-1]}  a.zip", "junk", f"{h}  ."]:
            with self.assertRaises(ReleaseError, msg=bad):
                hub_release.parse_checksums(bad + "\n")
        self.assertEqual(hub_release.parse_checksums(f"{h} *a.zip\n"), {"a.zip": h})

    def test_empty_sums_fail(self):
        (self.dir / "SHA256SUMS").write_text("", encoding="ascii")
        with self.assertRaises(ReleaseError):
            hub_release.check_checksums(self.dir)


class ImageIndexTests(unittest.TestCase):
    def test_platform_digests_skip_attestations(self):
        index = {"manifests": [
            {"digest": "sha256:aa", "platform": {"os": "linux", "architecture": "amd64"}},
            {"digest": "sha256:bb", "platform": {"os": "linux", "architecture": "arm64", "variant": "v8"}},
            {"digest": "sha256:cc", "platform": {"os": "unknown", "architecture": "unknown"}},
        ]}
        self.assertEqual(hub_release.platform_digests(index),
                         {"linux/amd64": "sha256:aa", "linux/arm64/v8": "sha256:bb"})


class ExistingTagTests(unittest.TestCase):
    def test_existing_digest(self):
        self.assertEqual(hub_release.existing_digest(0, '{"digest": "sha256:aa"}', ""), "sha256:aa")
        self.assertIsNone(hub_release.existing_digest(1, "", "ERROR: ghcr.io/o/hub:2.0.0: not found\n"))
        self.assertIsNone(hub_release.existing_digest(1, "", "ERROR: MANIFEST_UNKNOWN: manifest unknown"))
        for err in ["ERROR: failed to authorize: 403 Forbidden", "ERROR: unexpected status: 503", ""]:
            with self.assertRaises(ReleaseError, msg=err):
                hub_release.existing_digest(1, "", err)


class SignatureTests(unittest.TestCase):
    def test_signature_from_bundle(self):
        sig = b"\x30\x45signature"
        bundle = {"messageSignature": {"messageDigest": {}, "signature": base64.b64encode(sig).decode()}}
        self.assertEqual(hub_release.signature_from_bundle(bundle), sig)
        for bad in [{}, {"messageSignature": {}}, {"messageSignature": {"signature": "not base64!"}}]:
            with self.assertRaises(ReleaseError):
                hub_release.signature_from_bundle(bad)


class ArchiveTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self._tmp.name)
        self.exe = self.dir / "flagman-hub"
        self.exe.write_bytes(b"\x7fELF binary")
        self.doc = self.dir / "README.md"
        self.doc.write_text("# hub\n", encoding="utf-8")
        self.files = [("flagman-hub", self.exe, 0o755), ("README.md", self.doc, 0o644)]

    def tearDown(self):
        self._tmp.cleanup()

    def test_tar_gz_is_reproducible_with_modes(self):
        a, b = self.dir / "a.tar.gz", self.dir / "b.tar.gz"
        hub_release.write_archive(a, "top", self.files, 1765000000)
        self.exe.touch()  # a newer file time must not change the archive
        hub_release.write_archive(b, "top", list(reversed(self.files)), 1765000000)
        self.assertEqual(a.read_bytes(), b.read_bytes())
        with tarfile.open(a, "r:gz") as tar:
            members = {m.name: m for m in tar.getmembers()}
        self.assertEqual(sorted(members), ["top", "top/README.md", "top/flagman-hub"])
        self.assertEqual(members["top/flagman-hub"].mode, 0o755)
        self.assertEqual(members["top/README.md"].mode, 0o644)
        self.assertEqual({(m.uid, m.gid, m.uname, m.mtime) for m in members.values()}, {(0, 0, "", 1765000000)})

    def test_zip_is_reproducible_with_modes(self):
        a, b = self.dir / "a.zip", self.dir / "b.zip"
        hub_release.write_archive(a, "top", self.files, 1765000000)
        hub_release.write_archive(b, "top", self.files, 1765000000)
        self.assertEqual(a.read_bytes(), b.read_bytes())
        with zipfile.ZipFile(a) as z:
            infos = {i.filename: i for i in z.infolist()}
            self.assertEqual(z.read("top/flagman-hub"), b"\x7fELF binary")
        self.assertEqual(infos["top/flagman-hub"].external_attr >> 16 & 0o777, 0o755)

    def test_round_trip_through_safe_extract(self):
        archive = self.dir / "x.tar.gz"
        hub_release.write_archive(archive, "top", self.files, 1765000000)
        out = self.dir / "out"
        out.mkdir()
        hub_release.safe_extract(archive, out)
        self.assertEqual((out / "top" / "README.md").read_text(encoding="utf-8"), "# hub\n")

    def test_safe_extract_refuses_escapes_and_links(self):
        cases = {
            "parent": lambda t: t.addfile(tarfile.TarInfo("../evil"), io.BytesIO(b"")),
            "absolute": lambda t: t.addfile(tarfile.TarInfo("/evil"), io.BytesIO(b"")),
            "symlink": lambda t: t.addfile(_link("top/link", "/etc/passwd")),
        }
        for label, add in cases.items():
            archive = self.dir / f"{label}.tar.gz"
            with tarfile.open(archive, "w:gz") as t:
                add(t)
            out = self.dir / f"out-{label}"
            out.mkdir()
            with self.assertRaises(ReleaseError, msg=label):
                hub_release.safe_extract(archive, out)
            self.assertEqual(list(out.iterdir()), [], label)

    def test_unknown_archive_type(self):
        with self.assertRaises(ReleaseError):
            hub_release.write_archive(self.dir / "x.rar", "top", self.files, 0)


def _link(name: str, target: str) -> tarfile.TarInfo:
    info = tarfile.TarInfo(name)
    info.type = tarfile.SYMTYPE
    info.linkname = target
    return info


class DeployFilesTest(unittest.TestCase):
    def test_bundle_carries_the_install_files(self):
        names = [name for name, _, _ in hub_release.deploy_files()]
        for want in ("deploy/compose/compose.yaml", "deploy/compose/nginx.conf",
                     "deploy/systemd/flagman-hub.service", "deploy/k8s/flagman-hub.yaml",
                     "deploy/k8s/restore-job.yaml"):
            self.assertIn(want, names)
        for name in names:
            self.assertNotIn("/secrets/", name)
            self.assertFalse(name.endswith(("/hub.env", ".gitignore")), name)

    def test_untracked_files_stay_out(self):
        leftover = hub_release.ROOT / "hub" / "deploy" / "k8s" / "zz-untracked-test.key"
        self.assertFalse(leftover.exists())
        leftover.write_text("not a key", encoding="utf-8")
        try:
            names = [name for name, _, _ in hub_release.deploy_files()]
        finally:
            leftover.unlink()
        self.assertNotIn("deploy/k8s/zz-untracked-test.key", names)


class SigningConfigTests(unittest.TestCase):
    V1 = {"url": "https://rekor.sigstore.dev", "majorApiVersion": 1}
    V2 = {"url": "https://log2025-1.rekor.sigstore.dev", "majorApiVersion": 2}
    TSA = [{"url": "https://timestamp.sigstore.dev/api/v1/timestamp", "majorApiVersion": 1}]

    def test_keeps_rekor_v2_alone_and_the_rest(self):
        config = {"caUrls": [{"url": "https://fulcio.sigstore.dev"}], "rekorTlogUrls": [self.V2, self.V1],
                  "rekorTlogConfig": {"selector": "ANY"}, "tsaUrls": self.TSA}
        got = hub_release.rekor_v2_only(config)
        self.assertEqual(got["rekorTlogUrls"], [self.V2])
        self.assertEqual(got["tsaUrls"], self.TSA)
        self.assertEqual(got["caUrls"], config["caUrls"])
        self.assertEqual(config["rekorTlogUrls"], [self.V2, self.V1])  # the input is left as it was

    def test_selector_is_any_of_what_is_left(self):
        config = {"rekorTlogUrls": [self.V2, self.V1], "rekorTlogConfig": {"selector": "EXACT", "count": 2},
                  "tsaUrls": self.TSA}
        self.assertEqual(hub_release.rekor_v2_only(config)["rekorTlogConfig"], {"selector": "ANY"})

    def test_signing_config_made_once_and_filtered(self):
        calls = []
        default = {"rekorTlogUrls": [self.V2, self.V1], "tsaUrls": self.TSA}

        def fake_run(*args, **kwargs):
            calls.append(args)
            Path(args[args.index("--out") + 1]).write_text(json.dumps(default), encoding="utf-8")
            return ""

        with tempfile.TemporaryDirectory() as tmp:
            r = hub_release.Release.__new__(hub_release.Release)
            r.work = Path(tmp) / "work"
            r.tlog, r.registry_http = True, False
            saved = hub_release.run, hub_release.tool
            hub_release.run, hub_release.tool = fake_run, lambda name: name
            try:
                flags = r.cosign_flags()
                self.assertEqual(r.cosign_flags(), flags)
            finally:
                hub_release.run, hub_release.tool = saved
            self.assertEqual(len(calls), 1)
            self.assertEqual(calls[0][:4], ("cosign", "signing-config", "create", "--with-default-rekor-v2"))
            self.assertEqual(flags[0], "--signing-config")
            made = json.loads(Path(flags[1]).read_text(encoding="utf-8"))
            self.assertEqual(made["rekorTlogUrls"], [self.V2])

    def test_no_signing_config_without_tlog(self):
        r = hub_release.Release.__new__(hub_release.Release)
        r.tlog, r.registry_http = False, False
        self.assertNotIn("--signing-config", r.cosign_flags())

    def test_refuses_without_rekor_v2_or_timestamps(self):
        with self.assertRaisesRegex(ReleaseError, "no Rekor v2"):
            hub_release.rekor_v2_only({"rekorTlogUrls": [self.V1], "tsaUrls": self.TSA})
        with self.assertRaisesRegex(ReleaseError, "no Rekor v2"):
            hub_release.rekor_v2_only({"tsaUrls": self.TSA})
        with self.assertRaisesRegex(ReleaseError, "timestamp authority"):
            hub_release.rekor_v2_only({"rekorTlogUrls": [self.V2]})


if __name__ == "__main__":
    unittest.main()
