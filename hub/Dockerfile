# flagman-hub image: a static binary on distroless, non-root, everything written goes to /data.
#
#   docker build -t flagman-hub hub
#   docker run --read-only -p 8080:8080 -v flagman-hub-data:/data flagman-hub
#
# Build on the build machine's platform and cross-compile, so multi-arch builds need no emulation.
# Base images are pinned by digest; Dependabot proposes updates (.github/dependabot.yml).
# The Go tag names the patch release, the same as the toolchain line of go.mod: the release
# checks that every binary was built with it (tools/hub_release.py), and a test checks the two.
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN ext=""; if [ "$TARGETOS" = windows ]; then ext=.exe; fi \
 && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/bin/flagman-hub$ext ./cmd/flagman-hub \
 && mkdir /out/data

# The bare binary, for release archives:
#   docker buildx build --target binary --platform linux/amd64,windows/amd64 --output type=local,dest=out hub
FROM scratch AS binary
COPY --from=build /out/bin/ /

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS image
ARG VERSION=dev
ARG REVISION=""
LABEL org.opencontainers.image.title="flagman-hub" \
      org.opencontainers.image.description="Flagman team hub" \
      org.opencontainers.image.source="https://github.com/makspost5/Flagman" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}"
COPY --from=build /out/bin/flagman-hub /flagman-hub
# A fresh named volume takes this directory's owner: the nonroot user (65532).
COPY --from=build --chown=65532:65532 /out/data /data
# No settings in ENV: they would silently override a mounted config file. The defaults fit
# the image as they are: :8080, and the data directory "data" relative to / is /data.
WORKDIR /
VOLUME ["/data"]
EXPOSE 8080
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/flagman-hub", "healthcheck"]
ENTRYPOINT ["/flagman-hub"]
CMD ["serve"]
