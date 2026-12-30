# check=error=true
FROM golang:1.27-alpine@sha256:4c9fe60190a2a3350ddc51de80d0224b8a6698d12bdfc999fee45ea9d6c46dbc AS builder
ENV GOTOOLCHAIN=auto

WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod download

# @cplieger/ui, @cplieger/reactive and @cplieger/httpwire ship TypeScript
# source, which webbundle compiles with the client, and @cplieger/ui ships the
# system stylesheet with its fonts and glyphs. The image bundles from these
# tarballs while npm test runs on package-lock.json, so each pin and
# web/package.json's track the same exact version:
# TestUIPinMatchesAcrossDockerfileAndLockfile fails until they move in one
# change.
# renovate: datasource=npm depName=@cplieger/ui
ARG CPLIEGER_UI_VERSION=1.3.0-dev.97
RUN mkdir -p web/node_modules/@cplieger/ui && \
    wget -q -O /tmp/cplieger-ui.tgz \
      "https://registry.npmjs.org/@cplieger/ui/-/ui-${CPLIEGER_UI_VERSION}.tgz" && \
    tar -xzf /tmp/cplieger-ui.tgz --strip-components=1 --no-same-owner \
      -C web/node_modules/@cplieger/ui && \
    rm /tmp/cplieger-ui.tgz
# This pin and web/package.json's track the same exact version.
# renovate: datasource=npm depName=@cplieger/reactive
ARG CPLIEGER_REACTIVE_VERSION=3.0.0-dev.21
RUN mkdir -p web/node_modules/@cplieger/reactive && \
    wget -q -O /tmp/cplieger-reactive.tgz \
      "https://registry.npmjs.org/@cplieger/reactive/-/reactive-${CPLIEGER_REACTIVE_VERSION}.tgz" && \
    tar -xzf /tmp/cplieger-reactive.tgz --strip-components=1 --no-same-owner \
      -C web/node_modules/@cplieger/reactive && \
    rm /tmp/cplieger-reactive.tgz
# This pin and web/package.json's track the same exact version.
# renovate: datasource=npm depName=@cplieger/httpwire
ARG CPLIEGER_HTTPWIRE_VERSION=1.0.0-dev.125
RUN mkdir -p web/node_modules/@cplieger/httpwire && \
    wget -q -O /tmp/cplieger-httpwire.tgz \
      "https://registry.npmjs.org/@cplieger/httpwire/-/httpwire-${CPLIEGER_HTTPWIRE_VERSION}.tgz" && \
    tar -xzf /tmp/cplieger-httpwire.tgz --strip-components=1 --no-same-owner \
      -C web/node_modules/@cplieger/httpwire && \
    rm /tmp/cplieger-httpwire.tgz

COPY cmd/ cmd/
COPY internal/ internal/
COPY web/ web/
# The release workflow passes the tag. A -X naming no variable is discarded
# silently and ships the "dev" default.
ARG BUILD_VERSION=dev
# go generate writes internal/webui/dist/, which the binary embeds, so it runs first.
# A clean checkout embeds no bundle, so the e2e page test skips in the Go test
# job; SEADEX_SCOUT_REQUIRE_BUNDLE makes it fail here when the bundle is missing.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go generate ./internal/webui/... && \
    CGO_ENABLED=0 SEADEX_SCOUT_REQUIRE_BUNDLE=1 go test -count=1 \
      -tags seadex_scout_e2e -run '^TestE2EEmptyPageOverTheEmbeddedBundle$' \
      ./internal/webui/ && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.buildVersion=${BUILD_VERSION}" -o /seadex-scout ./cmd/seadex-scout
COPY LICENSE NOTICE THIRD_PARTY_NOTICES.md ./
COPY scripts/collect-licenses.sh scripts/
# The collector takes a module's root alone, and this package has a license of its own.
RUN --mount=type=cache,target=/go/pkg/mod \
    sh scripts/collect-licenses.sh --name seadex-scout ./cmd/seadex-scout && \
    pkg=github.com/cplieger/releasename/upstream && \
    src=$(go list -f '{{.Dir}}' "$pkg") && \
    mkdir -p "/out/usr/share/licenses/$pkg" && \
    cp "$src/LICENSE" "$src/THIRD_PARTY_NOTICES.md" "/out/usr/share/licenses/$pkg/"

# The folder of the admin socket, which a user that is not root cannot make.
RUN install -d -m 0700 /out/run/seadex-scout

FROM gcr.io/distroless/static-debian13:nonroot@sha256:25ac8f0c3b2334a9eb05452266bd4697864a8c8ef0ef71e5e6480d7f92868329

COPY --chmod=755 --from=builder /seadex-scout /seadex-scout
COPY --from=builder /out/usr/share/licenses /usr/share/licenses
COPY --from=builder --chown=65532:65532 /out/run/ /run/
# The licence and notice files of every npm package the bundle ships.
COPY --from=builder /src/internal/webui/dist/licenses/ /usr/share/licenses/seadex-scout-web/
USER nonroot:nonroot
EXPOSE 9119 9118 8119
HEALTHCHECK --interval=30s --timeout=5s --retries=3 --start-period=15s \
    CMD ["/seadex-scout", "health"]
ENTRYPOINT ["/seadex-scout"]
