# SPDX-License-Identifier: FSL-1.1-ALv2
#
# Runtime image of sandrun-api. The image build context contains the
# `dist/sandrun-api` binary (linux/amd64, CGO disabled), `servers/LICENSE` as
# `LICENSE`, the Go toolchain license as `GO-LICENSE` and the license files of
# the linked third-party Go modules as `THIRD-PARTY-LICENSES.txt`, like
# accounts-api.
# The `deploy` field of package.json makes the VPS deployment proxy h2c
# to the container (see docs/servers-sandrun-api-foundation.md, Runtime and
# Language).
FROM gcr.io/distroless/cc-debian12:nonroot@sha256:9dac0a79194e45a7da0158a9c6da57b217585af0786db3845d1f0ec1a0dd182f
LABEL io.delino.sandrun.ownsand-removal="rollback-guard-v1"
# The VPS checks this historical label for durable program start recovery, still used by GitHub.
LABEL io.delino.sandrun.cursor-start="reservation-v1"
# The build keeps a GitHub surplus check that retains a runner removal claim
# and recovers the claim. The VPS rollback rejects a target without this label
# while any claim is retained.
LABEL io.delino.sandrun.surplus-claims="recovery-v1"
# Keep the rollback guard until the VPS no longer checks the retired renewal schema.
LABEL io.delino.sandrun.renewal-recovery="durable-v1"
COPY dist/sandrun-api /usr/local/bin/sandrun-api
# FSL-1.1-ALv2 terms and copyright notice (servers/LICENSE).
COPY LICENSE /usr/share/licenses/sandrun-api/LICENSE
# BSD-3-Clause notice of the statically linked Go standard library and runtime.
COPY GO-LICENSE /usr/share/licenses/sandrun-api/GO-LICENSE
# Licenses of the third-party Go modules that the binary links.
COPY THIRD-PARTY-LICENSES.txt /usr/share/licenses/sandrun-api/THIRD-PARTY-LICENSES.txt
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/sandrun-api"]
