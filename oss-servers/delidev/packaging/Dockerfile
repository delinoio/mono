# syntax=docker/dockerfile:1
# SPDX-License-Identifier: Apache-2.0
#
# Container image of the push relay. Build it from the repository root:
#
#   docker build -f oss-servers/delidev/packaging/Dockerfile -t delidev-relay .
#
# Keep the Go version equal to the toolchain line of go.mod.
FROM --platform=$BUILDPLATFORM golang:1.26.11-trixie@sha256:9d04cecbc3a5e9781700b86e19d52cb120f13a4bd201f5efb35de29e4c25ba1d AS build
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
ENV CGO_ENABLED=0 GOOS=linux GOFLAGS=-mod=readonly GOTOOLCHAIN=local
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOARCH="$TARGETARCH" go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$VERSION" \
      -o /out/delidev-relay ./oss-servers/delidev/cmd/delidev-relay
# The notices script lists the modules of linux/amd64. Fail when another
# architecture links other modules, because their licenses would be missing.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    set -e; \
    modules() { GOARCH="$1" go list -deps -f '{{with .Module}}{{.Path}} {{.Version}}{{end}}' ./oss-servers/delidev/cmd/delidev-relay | sort -u; }; \
    modules amd64 > /tmp/amd64; modules "$TARGETARCH" > /tmp/target; cmp /tmp/amd64 /tmp/target; \
    scripts/ci/server-notices.sh delidev-relay ./oss-servers/delidev/cmd/delidev-relay /out/THIRD-PARTY-LICENSES.txt; \
    cp "$(go env GOROOT)/LICENSE" /out/GO-LICENSE

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG VERSION=dev
LABEL org.opencontainers.image.title="DeliDev push relay" \
      org.opencontainers.image.source="https://github.com/delinoio/mono" \
      org.opencontainers.image.version=$VERSION \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /out/delidev-relay /usr/local/bin/delidev-relay
# Apache-2.0 terms and notice, the license of the statically linked Go standard
# library and runtime, and the licenses of the linked Go modules.
COPY oss-servers/delidev/LICENSE oss-servers/delidev/NOTICE /usr/share/licenses/delidev-relay/
COPY --from=build /out/GO-LICENSE /out/THIRD-PARTY-LICENSES.txt /usr/share/licenses/delidev-relay/
USER nonroot:nonroot
ENV ADDR=:8080
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s CMD ["/usr/local/bin/delidev-relay", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/delidev-relay"]
CMD ["serve"]
