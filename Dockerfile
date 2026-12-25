# check=error=true
FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder
ENV GOTOOLCHAIN=auto

WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod download
# openapi.json is embedded by main.go; scripts/describe.sh writes it.
COPY *.go openapi.json ./
COPY internal/ internal/
# The release workflow passes the tag it builds; the binary names it as its
# build (buildName).
ARG BUILD_VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.buildVersion=${BUILD_VERSION}" -o /seadex-scout .
COPY LICENSE NOTICE THIRD_PARTY_NOTICES.md ./
RUN mkdir -p /out/data
COPY scripts/collect-licenses.sh scripts/
RUN --mount=type=cache,target=/go/pkg/mod \
    sh scripts/collect-licenses.sh --name seadex-scout .

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

COPY --chmod=755 --from=builder /seadex-scout /seadex-scout
COPY --from=builder /out/usr/share/licenses /usr/share/licenses
# A named volume mounted here takes this folder's owner.
COPY --from=builder --chown=65532:65532 /out/data /data
VOLUME /data
EXPOSE 9118 9443
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --retries=3 --start-period=15s \
    CMD ["/seadex-scout", "health"]
ENTRYPOINT ["/seadex-scout"]
