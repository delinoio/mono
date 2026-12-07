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
#
# The image also contains the `claude` binary, because the lease holder runs
# one Claude Code orchestrator per CLAUDE_CODE integration as a child
# process (docs/servers-sandrun-api-foundation.md, Claude Code). The `claude`
# stage downloads the pinned native build from Anthropic's release bucket
# and verifies it as the Claude Code setup documentation describes
# (https://code.claude.com/docs/en/setup, "Binary integrity and code
# signing"): it checks the fingerprint of the release signing key, the
# detached signature of the release manifest and the SHA-256 that the
# manifest lists for linux-x64. The pinned SHA-256 below must equal the
# manifest value, so a changed manifest or binary also fails the build.
#
# Update: set CLAUDE_VERSION to a release of the stable channel
# (https://downloads.claude.ai/claude-code-releases/stable) that is at least
# 2.1.299 (the orchestrator flag --shutdown-drain-sec) and copy
# platforms["linux-x64"].checksum of its manifest.json into CLAUDE_SHA256.
# The native build needs glibc, so the runtime base is distroless/cc.
FROM debian:12-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e AS claude
ARG CLAUDE_VERSION=2.1.323
ARG CLAUDE_SHA256=604d29a6869409106b6a1110bdadcc8b72e8654a5a865d23258f938a696e348e
# Fingerprint of "Anthropic Claude Code Release Signing <security@anthropic.com>".
ARG CLAUDE_KEY_FINGERPRINT=31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl gnupg \
 && rm -rf /var/lib/apt/lists/*
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
WORKDIR /claude
RUN base="https://downloads.claude.ai/claude-code-releases/${CLAUDE_VERSION}"; \
    export GNUPGHOME=/claude/gnupg; mkdir -m 700 "$GNUPGHOME"; \
    curl -fsSL -o key.asc https://downloads.claude.ai/keys/claude-code.asc; \
    gpg --batch --import key.asc; \
    [ "$(gpg --batch --with-colons --fingerprint security@anthropic.com | awk -F: '$1 == "fpr" { print $10; exit }')" = "${CLAUDE_KEY_FINGERPRINT}" ]; \
    curl -fsSL -o manifest.json "${base}/manifest.json"; \
    curl -fsSL -o manifest.json.sig "${base}/manifest.json.sig"; \
    gpg --batch --status-fd 1 --verify manifest.json.sig manifest.json | grep -q "^\[GNUPG:\] VALIDSIG ${CLAUDE_KEY_FINGERPRINT} "; \
    tr -d '\n\r\t ' < manifest.json | grep -q "\"linux-x64\":{[^{}]*\"checksum\":\"${CLAUDE_SHA256}\""; \
    curl -fsSL -o claude "${base}/linux-x64/claude"; \
    echo "${CLAUDE_SHA256}  claude" | sha256sum -c -; \
    chmod 0755 claude; \
    ./claude --version | grep -q "^${CLAUDE_VERSION} "; \
    printf '%s\n' "Claude Code ${CLAUDE_VERSION} (https://code.claude.com), from ${base}/linux-x64/claude." \
      "(c) Anthropic PBC. All rights reserved. Use is subject to Anthropic's Commercial Terms of Service" \
      "(https://www.anthropic.com/legal/commercial-terms)." > NOTICE

FROM gcr.io/distroless/cc-debian12:nonroot@sha256:9dac0a79194e45a7da0158a9c6da57b217585af0786db3845d1f0ec1a0dd182f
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
COPY --from=claude /claude/claude /usr/local/bin/claude
# FSL-1.1-ALv2 terms and copyright notice (servers/LICENSE).
COPY LICENSE /usr/share/licenses/sandrun-api/LICENSE
# BSD-3-Clause notice of the statically linked Go standard library and runtime.
COPY GO-LICENSE /usr/share/licenses/sandrun-api/GO-LICENSE
# Licenses of the third-party Go modules that the binary links.
COPY THIRD-PARTY-LICENSES.txt /usr/share/licenses/sandrun-api/THIRD-PARTY-LICENSES.txt
# The license notice of Claude Code (the notice of its npm package README).
COPY --from=claude /claude/NOTICE /usr/share/licenses/claude/NOTICE
# The pinned claude build is the only one that runs: the orchestrator gets
# DISABLE_AUTOUPDATER=1 from sandrun-api, and the image is read-only in
# /usr/local/bin for the nonroot user.
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/sandrun-api"]
