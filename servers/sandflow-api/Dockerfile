# SPDX-License-Identifier: FSL-1.1-ALv2
#
# Runtime image for the VPS deployment. The deploy workflow builds
# the Go API and static Rust worker for linux/amd64 before it uploads the
# image, so this image only copies the binary and the licenses. The workflow
# also stages `THIRD-PARTY-LICENSES.txt` (scripts/ci/server-notices.sh), the
# license files of the third-party Go modules that the binary links.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY dist/sandflow-api /usr/local/bin/sandflow-api
COPY dist/sandflow-worker /usr/local/bin/sandflow-worker
COPY dist/LICENSES.txt dist/STANDARD-LIBRARY.html /usr/share/licenses/sandflow-api/rust/
# Apache-2.0 terms and notice for the workspace Rustls provider.
COPY dist/LICENSE-APACHE dist/NOTICE /usr/share/licenses/sandflow-api/rust/
# FSL-1.1-ALv2 terms and copyright notice (servers/LICENSE).
COPY LICENSE /usr/share/licenses/sandflow-api/LICENSE
# BSD-3-Clause notice of the statically linked Go standard library and runtime.
COPY GO-LICENSE /usr/share/licenses/sandflow-api/GO-LICENSE
# Licenses of the third-party Go modules that the binary links.
COPY THIRD-PARTY-LICENSES.txt /usr/share/licenses/sandflow-api/THIRD-PARTY-LICENSES.txt
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/sandflow-api"]
