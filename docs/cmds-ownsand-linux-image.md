# OwnSand Linux guest image

## Scope

The [OwnSand agent](cmds-ownsand-agent-foundation.md) installs one Linux kernel and root file system for the host architecture. This contract owns `cmds/ownsand-agent/internal/linuximage/`, the Linux image signing mode of `release-manifest`, the release scripts in `cmds/ownsand-agent/images/linux/` and `.github/workflows/ownsand-linux-image.yml`.

## Runtime and Language

The Go agent uses the same image on Firecracker, Virtualization.framework and Hyper-V. Linux amd64 uses an ELF kernel. Linux arm64 uses an uncompressed Image. Both use ext4. The production build uses a native Ubuntu runner for each architecture.

## Users and Operators

An operator can run `ownsand-agent image install` with the same permissions as the agent service. Desktop setup requests the same operation through the local service. No URL, public key or destination comes from the desktop. A second call reuses a complete local pair. The control plane learns of the image from the next capability report.

## Interfaces and Contracts

The agent reads `https://releases.delino.io/ownsand-agent/images/linux/v1/<arch>/manifest.json`. It expects a JSON envelope with a base64 payload and Ed25519 signature. The signed payload records the format, GOARCH, and SHA-256 and uncompressed length of the kernel, root file system and source archive. The agent derives the two gzip download names from those digests. The source archive is available separately in the same directory under its SHA-256 plus `.tar`. A release publishes the assets before it replaces the manifest. An interrupted upload leaves the previous manifest usable.

### Firecracker disk snapshots

Before an `OUTBOUND` pause or a temporary pause for capture, the guest init process freezes the root file system. Linux flushes the file system during the freeze and blocks further writes until the agent thaws it. The agent keeps the freeze through the vCPU pause and disk copy. The disk snapshot includes root file system writes that completed before the confirmed pause. If the pause has no confirmed freeze, or the runtime cannot establish the freeze for a running source, the capture fails with `FAILED_PRECONDITION` and publishes no `READY` record. An older guest image without the freeze listener can still pause and resume. Boot the sandbox from an image that supports the listener to take disk-only snapshots.

the runtime thaws after Firecracker confirms that the vCPUs are running. This applies to resume, rollback and cancellation. The thaw has a separate 10-second deadline. It also invalidates the freeze generation so a late freeze cannot take effect after rollback. When the VM remains paused or its state is unknown, the runtime retains the freeze until it confirms a resume. A thaw without a confirmed reply fails the snapshot and keeps source recovery pending. The next state recovery or resume retries the thaw. The listener runs in guest init and handles thaw without writing a guest exec admission record.

## Storage

The service uses the protected agent state directory. The enrollment lock excludes removal and reset. Requests from the local service recheck the device ID after acquiring this lock. The Linux image lock serializes installation. The agent creates a private sibling staging directory, downloads both files, verifies them, syncs the files and publishes the pair with one directory rename to `images/linux`. A retry clears the abandoned staging directory. Existing operator images take precedence. The readiness check follows symbolic links to nonempty regular files. A dangling link leaves the image incomplete. Installation never replaces these links. If a path override is incomplete, or the destination contains an incomplete user image, the operator must repair or move that image first. Installation never refreshes a live pair underneath a running sandbox.

## Security

The agent verifies the domain-specific signed payload with its built-in [release keys](cmds-ownsand-agent-foundation.md#agent-updates) before it fetches any asset. It rejects an unsupported architecture, an unexpected format, an empty or oversized artifact, a digest mismatch and HTTP redirects. Only the release signing step receives `OWNSAND_AGENT_RELEASE_SIGNING_KEY`. The upload step uses the existing releases R2 credentials. The image is public and contains no enrollment or session data. The downloader is for initial installation and cannot replace an existing release. The signing key authenticates a release but does not assert that it is the newest.

## Logging

The agent logs image installation, reuse and failure with the architecture. The signer logs the architecture. Neither operation logs credentials or file contents.

## Build and Test

Run `go test ./cmds/ownsand-agent/internal/linuximage ./cmds/ownsand-agent/release-manifest ./cmds/ownsand-agent/images/linux`. Before creating the ext4 image, the builder checks the guest init, CA bundle, Git and a TypeScript program run by SJE inside the staged root. The checks use a temporary regular file for Git to open at `/dev/null`. The builder removes the file before packaging. The guest mounts devtmpfs at boot.

A maintainer runs `gh workflow run ownsand-linux-image.yml --ref main`. This publishes only the Linux image for amd64 and arm64. It leaves pending changesets and the agent version unchanged. Build and publish before distributing the first installer. Verify a fresh install and boot on each supported hypervisor, then retry after a network interruption. Check that a second request makes no download. A release must carry the corresponding sources and notices in the [license contract](repository-license-contract.md#distribution).

## Dependencies and Integrations

The builder uses the [existing kernel and guest helper](cmds-ownsand-agent-foundation.md#images). The production userland includes Debian tools, Git, a certificate bundle and the shared libraries for the Node.js runtime that the [SandCrew bridge](cmds-sandcrew-bridge-foundation.md#pinned-agent-installation) downloads. Vendor programs and credentials stay out of the image. The build runs `scripts/sandflow/build-sje.sh` at SJE revision `e175c4254beacec3682b57f94cbbbc8304251822`. SandFlow uses the resulting executable in `/usr/local/bin/sje`.

## Change Triggers

Update this document when the image payload, verification, destination, hosting or trust boundary changes. Update the workflow and license contracts with each publication change.

## References

- [OwnSand](project-ownsand.md)
- [Repository defaults](repository-defaults.md)
- [Release environments](repository-workflow-contract.md)
