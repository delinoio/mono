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

Before an `OUTBOUND` pause or a temporary pause for capture, the agent runs a best-effort `sync` to flush mounted file systems. It logs a failed `sync` and still attempts to freeze the guest root file system through guest init. Linux flushes the root file system during the freeze and blocks further writes until the agent thaws it. The agent keeps the freeze through the vCPU pause and disk copy. The disk snapshot includes root file system writes that completed before the confirmed pause. Other mounted file systems receive the best-effort flush. If the pause has no confirmed freeze, or the runtime cannot establish the freeze for a running source, capture fails with `FAILED_PRECONDITION` and publishes no `READY` record.

If a freeze fails during an explicit pause, the agent rolls back the attempted freeze and then pauses without a disk boundary. This covers older images without the freeze listener. If the agent cannot confirm rollback, the pause fails and the agent retains the freeze generation for recovery.

The runtime thaws after Firecracker confirms that the vCPUs are running. This applies to resume, rollback and cancellation. Each thaw attempt has a 10-second deadline. A saved `OUTBOUND` pause records any confirmed freeze. A disk-only capture of saved state requires that confirmation. To restore a frozen saved pause, use an agent that supports thaw. The runtime loads the saved memory state and retries thaw within the guest readiness budget before probing the guest helper or returning the VM. A thaw invalidates the freeze generation so a late freeze cannot take effect after rollback. When the VM remains paused or its state is unknown, the runtime retains the freeze until it confirms a resume. A thaw without a confirmed reply fails the snapshot and keeps source recovery pending. The next state recovery or resume retries the thaw. The listener runs in guest init and handles thaw without writing a guest exec admission record.

#### Image rollout for Firecracker disk snapshots

Publish the signed Linux image containing the freeze listener before releasing the agent that requires it. Run the [Linux image publication workflow](#build-and-test) separately from the agent release. On existing devices, upgrade the base image before installing that agent. `ownsand-agent image install` reuses complete images and does not upgrade them in place.

1. Drain the device and save any guest data you need. Stop the agent service before replacing the image.
2. For the default signed image, move `<state-dir>/images/linux` to a backup outside that path. Run `ownsand-agent image install --state-dir <state-dir>` with the agent service's permissions. If installation fails, keep the service stopped or restore the previous image pair before restarting it.
3. If the service sets `OWNSAND_AGENT_LINUX_KERNEL` or `OWNSAND_AGENT_LINUX_ROOTFS`, provision a compatible kernel and root file system and update the configured paths while the service is stopped. The installer leaves configured image paths in place.
4. After installing the compatible image, update the agent and start the service. Create a new Linux sandbox from the updated base image and verify that a disk-only snapshot completes.

Existing sandboxes and cold restores from older snapshots keep the guest init on their own disks. Replacing the base image does not add freeze support to those disks. To take disk-only snapshots again, create a sandbox from the updated base image and copy the required files from the older guest into it. A cold restore of an existing snapshot can provide the older guest for this copy.

## Storage

The service uses the protected agent state directory. The enrollment lock excludes removal and reset. Requests from the local service recheck the device ID after acquiring this lock. The Linux image lock serializes installation. The agent creates a private sibling staging directory, downloads both files, verifies them, syncs the files and publishes the pair with one directory rename to `images/linux`. A retry clears the abandoned staging directory. Existing operator images take precedence. The readiness check follows symbolic links to nonempty regular files. A dangling link leaves the image incomplete. Installation never replaces these links. If a path override is incomplete, or the destination contains an incomplete user image, the operator must repair or move that image first. Installation never refreshes a live pair underneath a running sandbox.

## Security

The agent verifies the domain-specific signed payload with its built-in [release keys](cmds-ownsand-agent-foundation.md#agent-updates) before it fetches any asset. It rejects an unsupported architecture, an unexpected format, an empty or oversized artifact, a digest mismatch and HTTP redirects. Only the release signing step receives `OWNSAND_AGENT_RELEASE_SIGNING_KEY`. The upload step uses the existing releases R2 credentials. The image is public and contains no enrollment or session data. The downloader is for initial installation and cannot replace an existing release. The signing key authenticates a release but does not assert that it is the newest.

## Logging

The agent logs image installation, reuse and failure with the architecture. The signer logs the architecture. Neither operation logs credentials or file contents.

## Build and Test

Run `go test ./cmds/ownsand-agent/internal/linuximage ./cmds/ownsand-agent/release-manifest ./cmds/ownsand-agent/images/linux`. Before creating the ext4 image, the builder checks the guest init, CA bundle, Git and a TypeScript program run by SJE inside the staged root. The checks use a temporary regular file for Git to open at `/dev/null`. The builder removes the file before packaging. The guest mounts devtmpfs at boot.

A maintainer runs `gh workflow run ownsand-linux-image.yml --ref main`. This publishes only the Linux image for amd64 and arm64. It leaves pending changesets and the agent version unchanged. Build and publish before distributing the first installer. Verify a fresh install and boot on each supported hypervisor, then retry after a network interruption. Check that a second request makes no download. A release must carry the corresponding sources and notices in the [license contract](repository-license-contract.md#distribution).

### Firecracker OUTBOUND tests

Run these tests on a Linux host that meets the [Firecracker integration test requirements](cmds-ownsand-agent-foundation.md#build-and-test). Set `OWNSAND_FC_TEST_OUTBOUND=1` and point `OWNSAND_FC_TEST_ROOTFS` to an up-to-date image. The tests also need `/dev/net/tun`, `CAP_NET_ADMIN`, `ip` and `nft`.

- `TestFirecrackerOutboundDiskSnapshot` cold-restores disk-only snapshots from explicit and temporary pauses. It checks that the original VM can write after resume.
- `TestFirecrackerOutboundMemoryStatePause` captures and cold-restores a disk-only snapshot from a saved pause after a runtime restart. It checks that the original VM can write after memory restore. It also repeats the pause and restore.

## Dependencies and Integrations

The builder uses the [existing kernel and guest helper](cmds-ownsand-agent-foundation.md#images). The production userland includes Debian tools, Git, a certificate bundle and the shared libraries for the Node.js runtime that the [SandCrew bridge](cmds-sandcrew-bridge-foundation.md#pinned-agent-installation) downloads. Vendor programs and credentials stay out of the image. The build runs `scripts/sandflow/build-sje.sh` at SJE revision `e175c4254beacec3682b57f94cbbbc8304251822`. SandFlow uses the resulting executable in `/usr/local/bin/sje`.

## Change Triggers

Update this document when the image payload, verification, destination, hosting or trust boundary changes. Update the workflow and license contracts with each publication change.

## References

- [OwnSand](project-ownsand.md)
- [Repository defaults](repository-defaults.md)
- [Release environments](repository-workflow-contract.md)
