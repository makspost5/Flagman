# Hub releases: artifacts and how to verify them

Every hub release from 2.0.0 on is built from its git tag by the
[`hub-release`](../../.github/workflows/hub-release.yml) workflow, which runs
[`tools/hub_release.py`](../../tools/hub_release.py). Nothing is built on a developer's machine.

## What a release contains

The image is `ghcr.io/makspost5/flagman-hub`, tagged `X.Y.Z` and `X.Y` (a prerelease gets
only its own tag), for `linux/amd64` and `linux/arm64`. The GitHub release holds the files:

| File | What it is |
|---|---|
| `flagman-hub_X.Y.Z_linux_amd64.tar.gz`, `_linux_arm64.tar.gz`, `_darwin_arm64.tar.gz`, `_windows_amd64.zip` | The binary with `LICENSE` and the hub README |
| `flagman-hub_X.Y.Z_image_linux_amd64.tar`, `_image_linux_arm64.tar` | The image for `docker load`, tagged `ghcr.io/makspost5/flagman-hub:X.Y.Z` |
| `flagman-hub_X.Y.Z_binaries.cdx.json` | CycloneDX SBOM of the binaries |
| `flagman-hub_X.Y.Z_image_linux_amd64.cdx.json`, `_image_linux_arm64.cdx.json` | CycloneDX SBOM of each image: the binary's Go modules and the base image's packages |
| `SHA256SUMS` | Checksums of all the files above |
| `SHA256SUMS.sig`, `SHA256SUMS.sigstore.json` | Its signature: plain base64 for openssl, and a sigstore bundle for cosign |
| `flagman-hub_X.Y.Z_offline.tar.gz` | The offline bundle: every file above, `cosign.pub`, `LICENSE`, the hub README, the hub docs and the install files of `hub/deploy` (compose example, systemd units, Kubernetes manifests) under `deploy/` |
| `flagman-hub_X.Y.Z_offline.tar.gz.sig`, `.sigstore.json` | The bundle's signature |

From 2.1.0 on, each file and the image also have GitHub build provenance
([Verify the provenance](#verify-the-provenance)).

The binaries are static (no CGO) and built with `-trimpath`; archives have fixed times and
owners. The image is distroless, runs as user 65532 and is signed, with each platform's SBOM
attached as a signed CycloneDX attestation.

## The public key

All signatures are made with one cosign key pair. The public key is
[`hub/cosign.pub`](../../hub/cosign.pub) in the repository. Take it from the repository at the
release tag, not only from the bundle: a key that travels with the files proves nothing about
them.

```
curl -fsSLO https://raw.githubusercontent.com/makspost5/Flagman/vX.Y.Z/hub/cosign.pub
```

Its SHA-256, to compare with what you have, for example the copy inside the offline bundle
(`sha256sum cosign.pub`):

```
289e307acc6bb97793a8161a36a70e5b53d13dceba4b52ef5fd45301eccaa8c0  cosign.pub
```

## Verify without network access

Needs only `openssl`, `base64` and `sha256sum`, so it works in an isolated network. Download
the offline bundle and its `.sig` on a connected machine, carry them in with `cosign.pub`, then:

```
base64 -d flagman-hub_X.Y.Z_offline.tar.gz.sig > bundle.sig
openssl dgst -sha256 -verify cosign.pub -signature bundle.sig flagman-hub_X.Y.Z_offline.tar.gz
tar -xzf flagman-hub_X.Y.Z_offline.tar.gz
cd flagman-hub_X.Y.Z_offline
base64 -d SHA256SUMS.sig > sums.sig
openssl dgst -sha256 -verify ../cosign.pub -signature sums.sig SHA256SUMS
sha256sum -c SHA256SUMS
```

Each `openssl` line must print `Verified OK`, and `sha256sum` must report every file `OK`.
The same works for single files from the release page: check `SHA256SUMS` with its `.sig`,
then `sha256sum -c --ignore-missing SHA256SUMS`.

Then load the image, or push it to your own registry:

```
docker load -i flagman-hub_X.Y.Z_image_linux_amd64.tar
docker tag ghcr.io/makspost5/flagman-hub:X.Y.Z registry.example.internal/flagman-hub:X.Y.Z
docker push registry.example.internal/flagman-hub:X.Y.Z
```

## Verify with cosign

With network access and [cosign](https://docs.sigstore.dev/cosign/system_config/installation/)
3.x. Releases are signed with cosign 3, which stores image signatures as sigstore bundles;
cosign 2.x does not read them by default. Signatures of a release are also recorded in
Sigstore's public Rekor v2 transparency log, with a signed timestamp from Sigstore's timestamp
authority; these commands check the log entry.

```
cosign verify --key cosign.pub ghcr.io/makspost5/flagman-hub:X.Y.Z
cosign verify-blob --key cosign.pub --bundle SHA256SUMS.sigstore.json SHA256SUMS
```

The SBOM attestations are on each platform's image. Find its digest and check it:

```
docker buildx imagetools inspect ghcr.io/makspost5/flagman-hub:X.Y.Z
cosign verify-attestation --key cosign.pub --type cyclonedx ghcr.io/makspost5/flagman-hub@sha256:<linux/amd64 digest>
```

Use the image by digest in production (`ghcr.io/makspost5/flagman-hub@sha256:...`): a tag
can be moved, a digest cannot. The examples in `hub/deploy` name the tag `X.Y` so that they
pick up patch releases; replace it with `X.Y.Z@sha256:<digest>` (the release workflow's
summary and `docker buildx imagetools inspect` show it) once you have verified that image.

## Verify the provenance

From 2.1.0 on, the release workflow also records SLSA build provenance with GitHub: which
workflow, commit and runner built each file of the release and the image. It is independent
of the cosign key: it proves the files came out of this repository's release workflow. With
the [GitHub CLI](https://cli.github.com/):

```
gh attestation verify flagman-hub_X.Y.Z_linux_amd64.tar.gz --repo makspost5/Flagman \
  --signer-workflow makspost5/Flagman/.github/workflows/hub-release.yml
gh attestation verify oci://ghcr.io/makspost5/flagman-hub:X.Y.Z --repo makspost5/Flagman \
  --signer-workflow makspost5/Flagman/.github/workflows/hub-release.yml
```

Any file of the release can be checked the same way. The image's provenance is also pushed to
GHCR next to the image.

## Admit only signed images

On Kubernetes, an admission controller can refuse every hub image that is not signed with
`hub/cosign.pub`, so a moved tag or an image pushed by someone else never starts. Use one that
reads cosign 3 signatures (sigstore bundles stored as OCI referrers), such as the Sigstore
policy-controller or Kyverno, give it the public key from the repository at the release's tag,
and match `ghcr.io/makspost5/flagman-hub` (or the copy in your own registry). Test the policy
with the image of the release you run and with an unsigned image before you enforce it.

## Vulnerability scanning

- Every change to the hub, and main once a week: `govulncheck` on the hub's Go code, with the
  same Go toolchain the release is built with.
- Every release and every dry run:
  - The Go version in each binary must be the one the build stage of `hub/Dockerfile` names,
    or the build stops. Which standard library is in a binary is decided by the compiler,
    not by `go.mod`, and the log of the build step prints each binary's version (`go
    version FILE` prints the same).
  - `govulncheck -mode=binary` on the binary of each platform, in that Go image. Any finding
    stops the release.
  - `grype` on the SBOMs. A known high or critical vulnerability with a fix available stops
    the release before the image gets a tag or the files are published.

The Go image's tag names the patch release (`golang:1.27.5-trixie@sha256:...`), and the
`toolchain` line of `hub/go.mod` names the same version, so the CI tests run on the same
compiler. When Dependabot proposes a new Go image, update the `toolchain` line in the same
change; a test fails until the two match.

The SBOMs in the release let you rescan later with your own tools.

## For maintainers

### Signing key

Made once, by the maintainer, on their own machine:

```
cosign generate-key-pair
```

- `cosign.pub` goes to `hub/cosign.pub` in a pull request.
- In the repository settings, create the environment `release`, limit it to tags `v*.*.*`, and add
  two environment secrets: `COSIGN_PRIVATE_KEY` (the contents of `cosign.key`) and
  `COSIGN_PASSWORD`. Only the release job uses that environment.
- Keep `cosign.key` and its password offline, in a password manager. Do not commit it.

The release job checks every signature against `hub/cosign.pub` from the tagged commit, so a
secret that does not match the committed key fails the release.

If the key leaks: make a new pair, replace `hub/cosign.pub`, its SHA-256 above and the secrets, publish a
security advisory that names the old key, and make a new release signed with the new key.

### Making a release

1. Follow [Releasing](../../CONTRIBUTING.md#releasing) in CONTRIBUTING.
2. Push the tag `vX.Y.Z`. The workflow builds, scans, signs, tags the image, verifies
   everything and uploads the files to the release `vX.Y.Z`, creating it as a draft if it
   does not exist.
3. Once the workflow is green, put the CHANGELOG entry in the draft and publish it.

The first push creates the package `flagman-hub` on GHCR as private: in its settings, make it
public and check that it is linked to the repository (the image label
`org.opencontainers.image.source` names it).

If a release fails before the Tag step, the image is in GHCR without a tag; delete that
version from the package settings, fix the cause and push a new tag. Re-running the job after
the Tag step fails on purpose: a rebuild has a new digest, and the tag `X.Y.Z` is never moved.
If only the upload failed, release a new patch version.

### Dry run

Pull requests and pushes to main that change the hub or the release run the same steps
against a registry on localhost with a throwaway key; nothing is published and the files are
kept as the workflow artifact `hub-release-dry-run` for a week. To run it yourself you need
docker with a `docker-container` buildx builder, cosign, syft, grype and openssl:

```
docker run -d -p 127.0.0.1:5000:5000 registry:3
docker buildx create --use --driver docker-container --driver-opt network=host
COSIGN_PASSWORD= cosign generate-key-pair
args="--version 0.0.0-dev.1 --image localhost:5000/flagman-hub --key cosign.key --public-key cosign.pub --no-tlog --registry-http"
for step in build scan sign tag verify; do python3 tools/hub_release.py $step $args || break; done
```

The files are in `dist/hub/release`.
