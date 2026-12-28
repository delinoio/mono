# Linux releases

Select `delino-gateway` in a changeset. [Deploy](../../../docs/repository-workflow-contract.md#binary-releases) publishes the archives to GitHub Releases and the tested images to GHCR. The following commands reproduce the build locally without publishing.

Use a clean checkout, Git, tar, Node.js 24.8 or later, pnpm 10.34.10, the Go toolchain selected by the module and a Docker builder that can run Linux amd64 and arm64 images. Run these commands at the repository root. Pick a new output directory and an unused local version tag.

```sh
version=v0.1.0-rc.1
out="$TMPDIR/delino-gateway-$version"
go run ./oss-servers/gateway/packaging build "$version" "$out"
go run ./oss-servers/gateway/packaging images "$out"
```

The build reads the committed source at HEAD. It installs the locked console dependencies in a temporary directory and runs Rsbuild once for both architectures. Each archive contains the static executable, Apache-2.0 license, project notice and third-party notices. Keep the candidate manifest and SHA256SUMS with the archives.

Each image uses the corresponding archive as its only build input besides the Dockerfile and pinned base. Local tags follow `delino-gateway:<version>-<arch>`. The container runs as UID 65532 and listens on port 8080. Supply installation settings at runtime. Protect the listener with TLS and limit network access. The image check runs `delino-gateway version --json` without networking.
