# flagman-hub image: a static binary on distroless, non-root, everything written goes to /data.
#
#   docker build -t flagman-hub hub
#   docker run --read-only -p 8080:8080 -v flagman-hub-data:/data flagman-hub
#
# Build on the build machine's platform and cross-compile, so multi-arch builds need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/flagman-hub ./cmd/flagman-hub \
 && mkdir /out/data

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/flagman-hub /flagman-hub
# A fresh named volume takes this directory's owner: the nonroot user (65532).
COPY --from=build --chown=65532:65532 /out/data /data
ENV FLAGMAN_HUB_ADDR=:8080 \
    FLAGMAN_HUB_DATA_DIR=/data
VOLUME ["/data"]
EXPOSE 8080
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/flagman-hub", "healthcheck"]
ENTRYPOINT ["/flagman-hub"]
CMD ["serve"]
