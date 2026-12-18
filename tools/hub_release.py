"""Build, sign and check a flagman-hub release.

    python tools/hub_release.py STEP --version 2.0.0 --image ghcr.io/makspost5/flagman-hub [options]

Steps, in order (the release workflow runs each one):

  build    binaries for every platform, the multi-arch image pushed to --image by digest
           (no tag yet), one docker archive of the image per platform, CycloneDX SBOMs of the
           binaries and the image
  scan     govulncheck on each binary, in the Go image the binaries were built with; then
           fail on a known high or critical vulnerability that has a fix (grype, on the SBOMs)
  sign     sign the image and attest its SBOMs; write SHA256SUMS and sign it; pack the
           offline bundle and sign it
  tag      give the signed image its tags (X.Y.Z, and X.Y unless it is a prerelease)
  verify   check every signature and checksum against the public key, the offline way
           (openssl) and the cosign way; unpack the bundle and check it as a user would

  signing-config  only make OUT/work/signing-config.json, the Rekor v2 config that sign
           uses (a read-only fetch of Sigstore's TUF root; the dry run checks it this way)

Artifacts go to OUT/release, scratch files to OUT/work (OUT is --out, default dist/hub).
docs/hub/releases.md describes the artifacts and how to verify them.

Needs docker with buildx, openssl, cosign, syft and grype on PATH, or their paths in the
environment variables COSIGN, SYFT and GRYPE. The private key is read by cosign from --key,
by default env://COSIGN_PRIVATE_KEY, with its password in COSIGN_PASSWORD.
"""
from __future__ import annotations

import argparse
import base64
import gzip
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
NAME = "flagman-hub"
BINARY_PLATFORMS = ["linux/amd64", "linux/arm64", "darwin/arm64", "windows/amd64"]
IMAGE_PLATFORMS = ["linux/amd64", "linux/arm64"]
VERSION_RE = re.compile(r"^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?$")
# govulncheck, the same version the hub CI runs (.github/workflows/hub.yml).
GOVULNCHECK = "golang.org/x/vuln/cmd/govulncheck@v1.10.0"
# The build stage of hub/Dockerfile: a Go image whose tag names the patch, pinned by digest.
BUILD_STAGE_RE = re.compile(
    r"^FROM --platform=\$BUILDPLATFORM (golang:(\d+\.\d+\.\d+)-[0-9a-z.]+@sha256:[0-9a-f]{64}) AS build$", re.M)
BUILDINFO_MAGIC = b"\xff Go buildinf:"
# Files every archive and the bundle carry next to the binaries.
DOCS = ["LICENSE", "hub/README.md"]
SUMS = "SHA256SUMS"


class ReleaseError(Exception):
    pass


# ---- names and pure helpers (unit-tested) ----

def check_version(version: str) -> None:
    if not VERSION_RE.match(version):
        raise ReleaseError(f"version {version!r} is not X.Y.Z or X.Y.Z-PRERELEASE (no leading v)")


def image_tags(version: str) -> list[str]:
    """X.Y.Z, plus X.Y for a release that is not a prerelease. No "latest": a patch to an
    older minor version would take it from the newest one."""
    check_version(version)
    if "-" in version:
        return [version]
    return [version, version.rsplit(".", 1)[0]]


def prefix(version: str) -> str:
    return f"{NAME}_{version}"


def binary_archive(version: str, platform: str) -> str:
    os_, arch = platform.split("/")
    ext = "zip" if os_ == "windows" else "tar.gz"
    return f"{prefix(version)}_{os_}_{arch}.{ext}"


def image_archive(version: str, platform: str) -> str:
    os_, arch = platform.split("/")
    return f"{prefix(version)}_image_{os_}_{arch}.tar"


def image_sbom(version: str, platform: str) -> str:
    return image_archive(version, platform)[: -len(".tar")] + ".cdx.json"


def binaries_sbom(version: str) -> str:
    return f"{prefix(version)}_binaries.cdx.json"


def build_toolchain(dockerfile: str) -> tuple[str, str]:
    """The Go image of the Dockerfile's build stage and the Go version it names:
    ("golang:1.27.5-trixie@sha256:...", "go1.27.5")."""
    m = BUILD_STAGE_RE.search(dockerfile)
    if not m:
        raise ReleaseError("hub/Dockerfile: the build stage must be FROM --platform=$BUILDPLATFORM "
                           "golang:X.Y.Z-<variant>@sha256:<digest> AS build")
    return m.group(1), "go" + m.group(2)


def binary_go_version(data: bytes) -> str:
    """The Go version a binary was built with, from the build info the linker writes (what
    `go version FILE` prints). Go 1.18 and later keep the version inline after a 32-byte
    header that starts on a 16-byte boundary; -s -w does not remove it."""
    i = data.find(BUILDINFO_MAGIC)
    while i >= 0 and i % 16:
        i = data.find(BUILDINFO_MAGIC, i + 1)
    if i < 0 or len(data) < i + 33:
        raise ReleaseError("the binary has no Go build info")
    if not data[i + 15] & 2:
        raise ReleaseError("the binary's Go build info is in the format before Go 1.18")
    pos, n, shift = i + 32, 0, 0
    while True:
        if pos >= len(data) or shift > 28:
            raise ReleaseError("the binary's Go build info is cut short")
        b = data[pos]
        pos += 1
        n |= (b & 0x7F) << shift
        if b < 0x80:
            break
        shift += 7
    version = data[pos:pos + n].decode("ascii", "replace")
    if len(version) != n or not re.fullmatch(r"go\d+\.\d+(\.\d+)?\S*", version):
        raise ReleaseError(f"the binary's Go build info names no version: {version!r}")
    return version


def deploy_files() -> list:
    """hub/deploy/** for the offline bundle, as deploy/<path>: only the files git tracks, so
    local settings, secrets, certificates and backups made while trying an example never
    go in."""
    tracked = subprocess.run(
        ["git", "ls-files", "-z", "--", "hub/deploy"], cwd=ROOT, check=True,
        capture_output=True).stdout.decode("utf-8").split("\0")
    out = []
    for rel in sorted(t for t in tracked if t):
        p = ROOT / rel
        if p.name == ".gitignore" or not p.is_file():
            continue
        mode = 0o755 if p.suffix == ".sh" else 0o644
        out.append(("deploy/" + rel[len("hub/deploy/"):], p, mode))
    return out


def bundle_name(version: str) -> str:
    return f"{prefix(version)}_offline.tar.gz"


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def checksums(directory: Path, names: list[str]) -> str:
    """SHA256SUMS text in the format `sha256sum -c` reads."""
    return "".join(f"{sha256_file(directory / n)}  {n}\n" for n in sorted(names))


def parse_checksums(text: str) -> dict[str, str]:
    sums = {}
    for line in text.splitlines():
        m = re.fullmatch(r"([0-9a-f]{64}) [ *](\S+)", line)
        if not m or "/" in m.group(2) or "\\" in m.group(2) or m.group(2) in (".", ".."):
            raise ReleaseError(f"bad {SUMS} line: {line!r}")
        sums[m.group(2)] = m.group(1)
    return sums


def check_checksums(directory: Path) -> list[str]:
    """Check every file SHA256SUMS lists; return the names. Raise on a mismatch."""
    sums = parse_checksums((directory / SUMS).read_text(encoding="ascii"))
    if not sums:
        raise ReleaseError(f"{SUMS} is empty")
    for name, digest in sums.items():
        path = directory / name
        if not path.is_file():
            raise ReleaseError(f"{name}: listed in {SUMS} but missing")
        if sha256_file(path) != digest:
            raise ReleaseError(f"{name}: checksum does not match {SUMS}")
    return sorted(sums)


def platform_digests(index: dict) -> dict[str, str]:
    """Map os/arch to the manifest digest in an OCI index or docker manifest list."""
    out = {}
    for m in index.get("manifests", []):
        p = m.get("platform") or {}
        if p.get("os") in (None, "unknown"):
            continue  # attestation manifests
        key = f"{p['os']}/{p['architecture']}" + (f"/{p['variant']}" if p.get("variant") else "")
        out[key] = m["digest"]
    return out


def existing_digest(returncode: int, stdout: str, stderr: str) -> str | None:
    """Read `docker buildx imagetools inspect --format '{{json .Manifest}}'`: the digest a tag
    points at, or None when the registry says it does not exist. Any other failure (auth, rate
    limit, a 5xx) is an error, so a tag is never moved on a guess."""
    if returncode == 0:
        return json.loads(stdout)["digest"]
    if re.search(r"(?m): not found\s*$", stderr) or "MANIFEST_UNKNOWN" in stderr:
        return None
    raise ReleaseError(f"cannot tell whether the tag exists: {stderr.strip()[-300:]}")


def rekor_v2_only(config: dict) -> dict:
    """A cosign signing config that logs to Rekor v2 only, with a timestamp authority."""
    logs = [u for u in config.get("rekorTlogUrls") or [] if u.get("majorApiVersion") == 2]
    if not logs:
        raise ReleaseError("cosign's signing config names no Rekor v2 log")
    if not config.get("tsaUrls"):
        raise ReleaseError("cosign's signing config names no timestamp authority, which Rekor v2 needs")
    # one log left, so "any" of them: a selector from the full list might ask for more
    return {**config, "rekorTlogUrls": logs, "rekorTlogConfig": {"selector": "ANY"}}


def signature_from_bundle(bundle: dict) -> bytes:
    """The raw signature in a sigstore bundle (what `openssl dgst -verify` checks)."""
    try:
        return base64.b64decode(bundle["messageSignature"]["signature"], validate=True)
    except (KeyError, TypeError, ValueError) as e:
        raise ReleaseError(f"no message signature in the sigstore bundle: {e}") from None


def _tar_info(name: str, size: int, mode: int, mtime: int, kind: bytes = tarfile.REGTYPE) -> tarfile.TarInfo:
    info = tarfile.TarInfo(name)
    info.size, info.mode, info.mtime, info.type = size, mode, mtime, kind
    info.uid = info.gid = 0
    info.uname = info.gname = ""
    return info


def write_archive(dest: Path, top: str, files: list[tuple[str, Path, int]], mtime: int) -> None:
    """A reproducible .tar.gz or .zip of `files` (name inside, source, mode) under `top/`:
    sorted entries, fixed time, owner 0, no host details."""
    files = sorted(files)
    if dest.name.endswith(".zip"):
        stamp = _zip_time(mtime)
        with zipfile.ZipFile(dest, "w", zipfile.ZIP_DEFLATED) as z:
            for name, src, mode in files:
                info = zipfile.ZipInfo(f"{top}/{name}", stamp)
                info.external_attr = (0o100000 | mode) << 16
                info.compress_type = zipfile.ZIP_DEFLATED
                info.create_system = 3  # unix, so the mode is read
                z.writestr(info, src.read_bytes())
        return
    if not dest.name.endswith(".tar.gz"):
        raise ReleaseError(f"unknown archive type: {dest.name}")
    with dest.open("wb") as raw, gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=mtime) as gz, \
            tarfile.open(fileobj=gz, mode="w", format=tarfile.PAX_FORMAT) as tar:
        tar.addfile(_tar_info(top + "/", 0, 0o755, mtime, tarfile.DIRTYPE))
        for name, src, mode in files:
            with src.open("rb") as f:
                tar.addfile(_tar_info(f"{top}/{name}", src.stat().st_size, mode, mtime), f)


def _zip_time(mtime: int) -> tuple:
    import time
    t = time.gmtime(max(mtime, 315532800))  # zip cannot store times before 1980
    return t[:6]


def safe_extract(archive: Path, dest: Path) -> None:
    """Unpack a .tar.gz we made, refusing links and paths that leave dest."""
    with tarfile.open(archive, "r:gz") as tar:
        for m in tar.getmembers():
            target = (dest / m.name).resolve()
            if not (m.isfile() or m.isdir()) or (dest.resolve() not in target.parents and target != dest.resolve()):
                raise ReleaseError(f"{archive.name}: unexpected entry {m.name!r}")
        for m in tar.getmembers():
            target = dest / m.name
            if m.isdir():
                target.mkdir(parents=True, exist_ok=True)
            else:
                target.parent.mkdir(parents=True, exist_ok=True)
                with tar.extractfile(m) as src, target.open("wb") as out:
                    shutil.copyfileobj(src, out)


# ---- running tools ----

def tool(name: str) -> str:
    return os.environ.get(name.upper()) or name


def run(*args: str, capture: bool = False, env: dict | None = None) -> str:
    print("+ " + " ".join(args), file=sys.stderr, flush=True)
    full_env = dict(os.environ, **(env or {}))
    # Tools must not phone home for updates; the release environment allows only what it needs.
    full_env.setdefault("SYFT_CHECK_FOR_APP_UPDATE", "false")
    full_env.setdefault("GRYPE_CHECK_FOR_APP_UPDATE", "false")
    res = subprocess.run(list(args), stdout=subprocess.PIPE if capture else None, env=full_env,
                         cwd=ROOT)
    if res.returncode != 0:
        raise ReleaseError(f"{args[0]} exited with {res.returncode}")
    return res.stdout.decode("utf-8") if capture else ""


class Release:
    def __init__(self, a: argparse.Namespace):
        check_version(a.version)
        self.version = a.version
        self.image = a.image
        self.out = Path(a.out).resolve()
        self.rel = self.out / "release"
        self.work = self.out / "work"
        self.key = a.key
        self.public_key = Path(a.public_key).resolve()
        self.tlog = a.tlog
        self.registry_http = a.registry_http
        self.skip_sbom = a.skip_sbom
        self.state_file = self.work / "state.json"

    # -- state shared between steps

    def state(self) -> dict:
        if not self.state_file.is_file():
            raise ReleaseError("run the build step first")
        return json.loads(self.state_file.read_text(encoding="utf-8"))

    def git(self, *args: str) -> str:
        return run("git", *args, capture=True).strip()

    def cosign_flags(self, registry: bool = True) -> list[str]:
        flags = []
        if not self.tlog:
            # A test run: nothing goes to the public transparency log. (Deprecated in cosign 3
            # in favour of a signing config file; the workflow pins the cosign version.)
            flags += ["--tlog-upload=false", "--use-signing-config=false"]
        else:
            flags += ["--signing-config", str(self.signing_config())]
        if registry and self.registry_http:
            flags += ["--allow-http-registry", "--allow-insecure-registry"]
        return flags

    def signing_config(self) -> Path:
        """Sigstore's services from its TUF root, with Rekor v2 as the transparency log.

        cosign's default signing config names only Rekor v1, and the one with Rekor v2 still
        lists v1 beside it: rekor_v2_only keeps v2 alone. Rekor v2 also needs a signed
        timestamp, which the same config takes from Sigstore's timestamp authority. The URLs
        come from TUF, so a new yearly Rekor v2 log needs no change here. Verification needs
        nothing extra: cosign's trusted root holds the keys of both logs."""
        path = self.work / "signing-config.json"
        if not path.is_file():
            self.work.mkdir(parents=True, exist_ok=True)
            made = self.work / "signing-config.default.json"
            run(tool("cosign"), "signing-config", "create", "--with-default-rekor-v2",
                "--out", str(made))
            config = rekor_v2_only(json.loads(made.read_text(encoding="utf-8")))
            path.write_text(json.dumps(config, indent=2) + "\n", encoding="utf-8")
        return path

    def verify_flags(self, registry: bool = True) -> list[str]:
        flags = [] if self.tlog else ["--insecure-ignore-tlog=true"]
        if registry and self.registry_http:
            flags += ["--allow-http-registry", "--allow-insecure-registry"]
        return flags

    # -- build

    def build(self) -> None:
        if self.out.exists():
            shutil.rmtree(self.out)
        self.rel.mkdir(parents=True)
        self.work.mkdir(parents=True)
        revision = self.git("rev-parse", "HEAD")
        epoch = int(self.git("log", "-1", "--format=%ct", "HEAD"))
        env = {"SOURCE_DATE_EPOCH": str(epoch)}

        bin_dir = self.work / "bin"
        run("docker", "buildx", "build", "--target", "binary",
            "--platform", ",".join(BINARY_PLATFORMS), "--build-arg", f"VERSION={self.version}",
            "--output", f"type=local,dest={bin_dir}", "hub", env=env)
        sbom_src = self.work / "sbom-binaries"
        go_image, go = build_toolchain((ROOT / "hub" / "Dockerfile").read_text(encoding="utf-8"))
        for platform in BINARY_PLATFORMS:
            os_, arch = platform.split("/")
            exe = "flagman-hub.exe" if os_ == "windows" else "flagman-hub"
            built = bin_dir / f"{os_}_{arch}" / exe
            if not built.is_file():
                raise ReleaseError(f"buildx did not produce {built}")
            # The compiler, not go.mod, decides which standard library is in the binary.
            got = binary_go_version(built.read_bytes())
            if got != go:
                raise ReleaseError(f"{platform}: the binary was built with {got}, hub/Dockerfile names {go}")
            print(f"{platform}: built with {got}", file=sys.stderr)
            files = [(exe, built, 0o755)] + [(Path(d).name, ROOT / d, 0o644) for d in DOCS]
            name = binary_archive(self.version, platform)
            top = name.rsplit(".tar.gz", 1)[0].rsplit(".zip", 1)[0]
            write_archive(self.rel / name, top, files, epoch)
            (sbom_src / f"{os_}_{arch}").mkdir(parents=True)
            shutil.copy2(built, sbom_src / f"{os_}_{arch}" / exe)

        # Pushed by digest only: the tags come in the tag step, once the image is scanned and signed.
        meta = self.work / "image-metadata.json"
        output = f"type=image,name={self.image},push-by-digest=true,push=true"
        if self.registry_http:
            output += ",registry.insecure=true"
        run("docker", "buildx", "build", "--target", "image",
            "--platform", ",".join(IMAGE_PLATFORMS),
            "--build-arg", f"VERSION={self.version}", "--build-arg", f"REVISION={revision}",
            "--provenance=false", "--sbom=false", "--output", output,
            "--metadata-file", str(meta), "hub", env=env)
        digest = json.loads(meta.read_text(encoding="utf-8"))["containerimage.digest"]
        index = json.loads(run("docker", "buildx", "imagetools", "inspect", "--raw",
                               f"{self.image}@{digest}", capture=True))
        platforms = platform_digests(index)
        if sorted(platforms) != sorted(IMAGE_PLATFORMS):
            raise ReleaseError(f"the image has platforms {sorted(platforms)}, expected {IMAGE_PLATFORMS}")

        # One archive per platform, tagged as the release so `docker load` gives a usable name.
        tag = f"{self.image}:{self.version}"
        for platform in IMAGE_PLATFORMS:
            ref = f"{self.image}@{platforms[platform]}"
            run("docker", "pull", "--quiet", "--platform", platform, ref)
            run("docker", "tag", ref, tag)
            run("docker", "save", "-o", str(self.rel / image_archive(self.version, platform)), tag)
            run("docker", "image", "rm", tag)

        self.state_file.write_text(json.dumps(
            {"version": self.version, "image": self.image, "digest": digest, "platforms": platforms,
             "revision": revision, "epoch": epoch, "go": go, "go_image": go_image}, indent=2) + "\n",
            encoding="utf-8")

        if self.skip_sbom:
            print("warning: no SBOMs (--skip-sbom); a release never skips them", file=sys.stderr)
            return
        syft = tool("syft")
        run(syft, "scan", f"dir:{sbom_src}", "--source-name", NAME, "--source-version", self.version,
            "-o", f"cyclonedx-json={self.rel / binaries_sbom(self.version)}")
        for platform in IMAGE_PLATFORMS:
            run(syft, "scan", f"docker-archive:{self.rel / image_archive(self.version, platform)}",
                "--source-name", NAME, "--source-version", self.version,
                "-o", f"cyclonedx-json={self.rel / image_sbom(self.version, platform)}")

    # -- scan

    def scan(self) -> None:
        st = self.state()
        self.govulncheck(st)
        if self.skip_sbom:
            print("warning: no scan without SBOMs (--skip-sbom)", file=sys.stderr)
            return
        sboms = [binaries_sbom(self.version)] + [image_sbom(self.version, p) for p in IMAGE_PLATFORMS]
        for s in sboms:
            run(tool("grype"), f"sbom:{self.rel / s}", "--only-fixed", "--fail-on", "high")

    def govulncheck(self, st: dict) -> None:
        """govulncheck on each built binary: the standard library the compiler put in and the
        modules, with what the binary calls. Runs in the build stage's Go image, so the
        result is about the toolchain the release was built with; fails on any finding."""
        bin_dir = self.work / "bin"
        files = []
        for platform in BINARY_PLATFORMS:
            os_, arch = platform.split("/")
            exe = "flagman-hub.exe" if os_ == "windows" else "flagman-hub"
            files.append(f"/bin-in/{os_}_{arch}/{exe}")
        script = (f"go install {GOVULNCHECK} && for f in {' '.join(files)}; do "
                  f'echo "== $f"; govulncheck -mode=binary "$f" || exit 1; done')
        if not st.get("go_image"):
            raise ReleaseError("the build step of this release predates the Go check: run build again")
        run("docker", "run", "--rm", "-v", f"{bin_dir}:/bin-in:ro", st["go_image"], "sh", "-c", script)

    # -- sign

    def sign_blob(self, path: Path) -> None:
        """PATH.sigstore.json (for cosign) and PATH.sig (base64, for openssl)."""
        bundle = path.with_name(path.name + ".sigstore.json")
        run(tool("cosign"), "sign-blob", "--yes", "--key", self.key, "--bundle", str(bundle),
            *self.cosign_flags(registry=False), str(path))
        sig = signature_from_bundle(json.loads(bundle.read_text(encoding="utf-8")))
        path.with_name(path.name + ".sig").write_text(base64.b64encode(sig).decode("ascii") + "\n",
                                                      encoding="ascii")

    def sign(self) -> None:
        st = self.state()
        cosign = tool("cosign")
        run(cosign, "sign", "--yes", "--recursive", "--key", self.key, *self.cosign_flags(),
            f"{self.image}@{st['digest']}")
        if not self.skip_sbom:
            for platform in IMAGE_PLATFORMS:
                run(cosign, "attest", "--yes", "--key", self.key, "--type", "cyclonedx",
                    "--predicate", str(self.rel / image_sbom(self.version, platform)),
                    *self.cosign_flags(), f"{self.image}@{st['platforms'][platform]}")

        for old in self.rel.glob(SUMS + "*"):
            old.unlink()
        names = [p.name for p in self.rel.iterdir() if p.is_file() and p.name != bundle_name(self.version)
                 and not p.name.startswith(bundle_name(self.version))]
        (self.rel / SUMS).write_text(checksums(self.rel, names), encoding="ascii")
        self.sign_blob(self.rel / SUMS)

        # The offline bundle: everything above, the public key, the hub docs and the
        # install files (systemd units, the compose example, the Kubernetes manifest).
        top = prefix(self.version) + "_offline"
        files = [(p.name, p, 0o644) for p in sorted(self.rel.iterdir())
                 if p.is_file() and not p.name.startswith(bundle_name(self.version))]
        files.append(("cosign.pub", self.public_key, 0o644))
        files.append(("LICENSE", ROOT / "LICENSE", 0o644))
        files.append(("README.md", ROOT / "hub" / "README.md", 0o644))
        files += [(f"docs/{p.name}", p, 0o644) for p in sorted((ROOT / "docs" / "hub").glob("*.md"))]
        files += deploy_files()
        write_archive(self.rel / bundle_name(self.version), top, files, st["epoch"])
        self.sign_blob(self.rel / bundle_name(self.version))

    # -- tag

    def tag(self) -> None:
        """Refuses to move X.Y.Z once it exists: a re-run rebuilds a new digest, and the release
        files describe the first one. (X.Y moves on purpose, to the newest patch.)"""
        st = self.state()
        res = subprocess.run(["docker", "buildx", "imagetools", "inspect", f"{self.image}:{self.version}",
                              "--format", "{{json .Manifest}}"], stdout=subprocess.PIPE,
                             stderr=subprocess.PIPE, cwd=ROOT)
        got = existing_digest(res.returncode, res.stdout.decode("utf-8", "replace"),
                              res.stderr.decode("utf-8", "replace"))
        if got is not None:
            if got != st["digest"]:
                raise ReleaseError(f"{self.image}:{self.version} already points at {got}; a tag is never "
                                   f"moved: release a new version")
        tags = [a for t in image_tags(self.version) for a in ("--tag", f"{self.image}:{t}")]
        run("docker", "buildx", "imagetools", "create", *tags, f"{self.image}@{st['digest']}")

    # -- verify

    def openssl_verify(self, path: Path) -> None:
        sig = base64.b64decode(path.with_name(path.name + ".sig").read_text(encoding="ascii").strip(), validate=True)
        with tempfile.TemporaryDirectory() as tmp:
            der = Path(tmp) / "sig.der"
            der.write_bytes(sig)
            out = run("openssl", "dgst", "-sha256", "-verify", str(self.public_key), "-signature", str(der),
                      str(path), capture=True)
        if out.strip() != "Verified OK":
            raise ReleaseError(f"openssl did not verify {path.name}: {out.strip()}")

    def verify(self) -> None:
        st = self.state()
        cosign = tool("cosign")
        bundle = self.rel / bundle_name(self.version)

        # The offline way: openssl and checksums only.
        for path in (self.rel / SUMS, bundle):
            self.openssl_verify(path)
        listed = check_checksums(self.rel)
        expected = [binary_archive(self.version, p) for p in BINARY_PLATFORMS] + \
                   [image_archive(self.version, p) for p in IMAGE_PLATFORMS]
        if not self.skip_sbom:
            expected += [binaries_sbom(self.version)] + [image_sbom(self.version, p) for p in IMAGE_PLATFORMS]
        missing = sorted(set(expected) - set(listed))
        if missing:
            raise ReleaseError(f"{SUMS} does not list {missing}")

        # The cosign way.
        for path in (self.rel / SUMS, bundle):
            run(cosign, "verify-blob", "--key", str(self.public_key),
                "--bundle", str(path.with_name(path.name + ".sigstore.json")), *self.verify_flags(registry=False), str(path))
        for tag in image_tags(self.version):
            got = json.loads(run("docker", "buildx", "imagetools", "inspect", f"{self.image}:{tag}",
                                 "--format", "{{json .Manifest}}", capture=True))["digest"]
            if got != st["digest"]:
                raise ReleaseError(f"{self.image}:{tag} is {got}, the release built {st['digest']}")
        run(cosign, "verify", "--key", str(self.public_key), *self.verify_flags(), f"{self.image}@{st['digest']}",
            capture=True)
        for platform in IMAGE_PLATFORMS:
            ref = f"{self.image}@{st['platforms'][platform]}"
            run(cosign, "verify", "--key", str(self.public_key), *self.verify_flags(), ref, capture=True)
            if not self.skip_sbom:
                run(cosign, "verify-attestation", "--key", str(self.public_key), "--type", "cyclonedx",
                    *self.verify_flags(), ref, capture=True)

        # The bundle as a user unpacks it.
        with tempfile.TemporaryDirectory() as tmp:
            safe_extract(bundle, Path(tmp))
            inner = Path(tmp) / (prefix(self.version) + "_offline")
            if check_checksums(inner) != listed:
                raise ReleaseError("the bundle's SHA256SUMS differs from the release's")
            if sha256_file(inner / "cosign.pub") != sha256_file(self.public_key):
                raise ReleaseError("the bundle carries a different public key")
        print(f"verified {len(listed)} files, the image {self.image}@{st['digest']} and the offline bundle",
              file=sys.stderr)


def main(argv: list[str]) -> int:
    p = argparse.ArgumentParser(description=__doc__.split("\n\n", 1)[0])
    p.add_argument("step", choices=["build", "scan", "sign", "tag", "verify", "signing-config"])
    p.add_argument("--version", required=True, help="release version without the v, e.g. 2.0.0")
    p.add_argument("--image", required=True, help="image repository, e.g. ghcr.io/makspost5/flagman-hub")
    p.add_argument("--out", default=str(ROOT / "dist" / "hub"), help="output directory (default: dist/hub)")
    p.add_argument("--key", default="env://COSIGN_PRIVATE_KEY", help="cosign private key reference")
    p.add_argument("--public-key", default=str(ROOT / "hub" / "cosign.pub"), help="public key file")
    p.add_argument("--no-tlog", dest="tlog", action="store_false",
                   help="do not record signatures in the public transparency log (test runs)")
    p.add_argument("--registry-http", action="store_true", help="the registry speaks plain HTTP (a local test registry)")
    p.add_argument("--skip-sbom", action="store_true", help="no SBOMs, attestations or scan (local runs without syft/grype)")
    a = p.parse_args(argv)
    try:
        r = Release(a)
        getattr(r, a.step.replace("-", "_"))()
    except (ReleaseError, OSError, ValueError) as e:
        print(f"error: {e}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
