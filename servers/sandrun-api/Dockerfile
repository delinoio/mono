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
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
LABEL io.delino.sandrun.ownsand-removal="rollback-guard-v1"
# The build recovers a pending Cursor program start on lease handoff. The VPS
# rollback rejects a target without this label (see scripts/ci/vps-deploy.sh).
LABEL io.delino.sandrun.cursor-start="reservation-v1"
# The build keeps a GitHub surplus check that retains a runner removal claim
# and recovers the claim. The VPS rollback rejects a target without this label
# while any claim is retained.
LABEL io.delino.sandrun.surplus-claims="recovery-v1"
# The build keeps a pending vendor renewal marker (pending_agent_claims.renewal,
# migration 00022) durable and settles it through lease recovery. The VPS
# rollback rejects a target without this label while any marker is retained.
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
