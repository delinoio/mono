# ownsand-agent

## 0.5.7

### Patch Changes

- a9ee783: Report an unconfirmed Hyper-V build VM stop together with the original Windows image build failure. A confirmed stop keeps only the original error.
- a595a6a: Keep a versioned Windows launcher payload that is neither the selected nor the previous executable until it is at least 10 minutes old, so a launcher start that overlaps setup repair does not delete the new payload before setup writes the selection record.
- 2dddd69: Report macOS guest support from the process test runtime on Apple silicon Macs. A test stack that allows the nonisolating test runtime can then place a macOS guest on such a host instead of rejecting it as unsupported.
- 1bc50ae: Fail unfinished snapshot exports after seven days and clean up their uploaded parts. Bind upload URL requests to the attempt ID so a retry can use the same agent channel without interrupting other exports.
- 0e0e7d4: Keep the root file system frozen through Firecracker OUTBOUND pauses and disk-only captures. Reject captures without a confirmed durable pause. Publish the compatible Linux image before releasing this agent. On existing devices, follow the [image rollout and replacement procedure](https://github.com/delinoio/mono/blob/main/docs/cmds-ownsand-linux-image.md#image-rollout-for-firecracker-disk-snapshots) before updating the agent.

  Classify the guest disk control RPCs as non-billable.

- 533b3fb: Restore the Windows image build staging disk ACL when HCS rejects the build VM creation, so a rejected attempt with a duplicate compute-system ID leaves no new Hyper-V worker access entry.
- bc84a33: Read local release manifest files with the 1 MiB limit before decoding them in the release manifest tool.
- 9f54862: Return the context error from the Hyper-V capability probe when it is canceled while the Host Compute Service operation handle is prepared, without submitting the enumeration, and release the allocated handle once.
- 1d08e88: Close Hyper-V create admission before the agent waits for the network policy filter worker to exit, so a create admitted during shutdown fails before VM setup.
- d9ebe61: Boot the snapshot disk cold when the restored Virtualization.framework VM of a Linux or macOS guest reaches a terminal state during the restore clock update, instead of reporting a memory-state restore for the exited VM.
- 5861005: Scope the opt-in Hyper-V integration fixtures to a unique HCS owner and state directory per invocation so their startup reconciliation and cleanup leave the compute systems of the device agent and of other fixtures untouched.
- 7097891: Copy the Linux base image behind a root file system symbolic link into the sandbox so disk growth never changes the reusable image.
- cc58388: Keep the staging directory of a Windows base-image build when the build context has already ended, so the diagnostics of an earlier failed build stay for inspection.
- 361a512: Report a Windows recovery launcher startup failure with the failed operation in the Application Event Log when `agent.log` cannot be opened, and keep the structured record in a writable service log.
- 2cda776: Report success to the Windows service manager when a stop or shutdown request is pending as the agent exits, so the failure actions do not restart a stopped service.
- 21ae1b7: Remove temporary files that an interrupted Windows setup write left for the service executable, the saved package state directory and the notice files during uninstall.
- 45888a9: Report the supervisor's wait result for its helper child so tests assert cleanup from the original child's exit status instead of probing a possibly reused process ID.
- 0877d83: Protect the Windows agent's instance lock and retry desktop pipe creation while the service stays running.
- bdb472d: Report the Windows recovery service as running only after the launcher starts the job-bound agent process. If payload creation or launch fails, the service stays in start-pending until it ends with the service-specific failure.
- c05971e: Keep sandbox operations responsive while the agent saves exec records. A command starts only after the agent saves its record.
- 6c332cc: Keep paused sandboxes when the agent cannot read their saved memory state. Resume returns `unavailable` if this read fails before the runtime uses the state, so callers can retry. The agent also retries a restore that undoes an unrecorded pause if it cannot read the saved state. Hyper-V also keeps a paused sandbox when a file lock blocks removal of the saved state completion marker before guest start.
- 0594a4e: Remove stale Windows setup scratch directories before setup creates a new scratch directory, and finish confirmed removal with a message when a leftover scratch directory cannot be deleted.
- af68e76: Restrict the Windows guest helper's Hyper-V socket to connections from the VM host.

  An agent update leaves the guest helper in existing base images, sandboxes, and snapshots in place. Rebuild the Windows base image with the updated helper using `ownsand-agent image build --os windows --guest-binary <helper-path> --iso <iso-path>`. Create replacement sandboxes from the rebuilt image and take new snapshots of those sandboxes.

## 0.5.6

### Patch Changes

- 1eb6365: Resend the last published sandbox record on ticks that retry an expired sandbox end.
- c344298: Recheck the command context before the Virtualization.framework native resume call so a cancelled Resume starts no VM transition.

## 0.5.5

### Patch Changes

- 41986f5: Manage OwnSand warm pools from the CLI or SDKs. Matching sandbox requests can take a running VM with fresh deadlines. Idle capacity yields to ordinary workloads.

## 0.5.4

### Patch Changes

- 0bfdb59: Make the help text of `ownsand-agent enroll` easier to read.
- 82851df: Protect the host-wide drive-letter lock used by Windows image builds.
- 298d656: Store Windows ISO and drive-letter image build locks under Program Files. If the agent cannot verify the lock directory permissions, it stops the build and reports the directory path.

  Older agents use a separate lock directory under ProgramData. Let any older image builds finish before you start a build with the updated agent on the same host.

- 34201f2: Protect the Windows setup lock so only administrators and SYSTEM can acquire it during installation, repair, or removal.
- 4820d6d: Keep Windows guest upload publication in the directory that holds the verified staging file.
- 2bfbf6f: Protect the Windows guest helper's state directory and repair existing state ACLs before opening logs or recovering records. Rebuild Windows base images with the updated guest helper.

## 0.5.3

### Patch Changes

- 38d772a: Run `ownsand-agent enroll` in a terminal and approve the device in Delino Console from another computer or phone. Use `--browser` over SSH without a terminal. For unattended installations, pipe a token to the command or use `--token-file`.
- 34e49c5: Keep unrelated macOS disk attachments connected when the host reuses a device number during image build cleanup.

## 0.5.2

### Patch Changes

- f77a071: Set newly created macOS guest directories to mode 0755 regardless of the build process umask.

## 0.5.1

### Patch Changes

- b713384: Flush captured and imported snapshot content before publishing the `READY` record.
- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.

## 0.5.0

### Minor Changes

- 43c53a4: Use the saved control plane URL without rewriting it. Set `OWNSAND_AGENT_API_URL` to the relay origin if needed. Require a positive sequence in existing release manifests and a valid allocation in cleanup records. Leave unmarked process socket directories intact.
- b7e9d81: The guest helper now accepts only version 4 write records. It leaves staging files from unsupported records untouched. Read markers record only the presence of a snapshot.
- 3a80fcf: Require state report pages on the agent channel. The agent waits for the channel limits and sends a final page even for a small inventory. The control plane rejects unpaged reports.
- e50ca90: Require the recovery launcher for Windows services. Remove `service migrate` and reject direct agent service commands before setup changes the installation.
- 5cf5cfd: Released agents reject the unisolated `process` runtime. Unset `OWNSAND_AGENT_RUNTIME=process` to use the host's VM runtime. For local end-to-end tests that require the process runtime, build the agent from source with the default development version.
- 5cf5cfd: Require a per-VM jail for every Linux Firecracker sandbox, including guests without networking. Unprivileged direct launch is no longer available. Run the agent as a root service with the documented jail capabilities and reserved VM identities. The launcher also sets `no_new_privs` before starting Firecracker.

### Patch Changes

- cfc7659: Scale Firecracker snapshot capture and restore timeouts with guest memory size.
- 5cf5cfd: On macOS and Windows, recheck host addresses and directly connected networks before opening a sandbox connection. If the network policy refresh fails, close forwarded connections and block new ones until the next successful refresh.
- aaf6e8d: Report `MEMORY_STATE` after a successful resume from saved memory so callers can distinguish it from a cold boot.

## 0.4.4

### Patch Changes

- b33e224: Return failed macOS guest connections without a connection value.
- 80a2eb8: Default Linux guest `HOME=/` to `/root` while preserving custom and exec-request values.
- 1893e11: Restart the Windows service when setup fails after stopping it.
- 70f5577: Clean up orphaned exec workers in the Linux process test runtime when the guest supervisor is killed.
- 42e44de: Keep host paths and update download credentials out of agent command failure responses. Omit credential-bearing download URLs from agent logs while preserving safe failure diagnostics.
- 6ac0dd4: Share sparse disk image growth between the Firecracker and Virtualization.framework runtimes.
- 7f2bdd5: Keep local inventory reads available when the agent deletes a sandbox record during the scan. Report damaged sandbox records as inventory errors in `ownsand-agent status`.
- f273e3e: Block Linux sandbox traffic to explicit IPv4 destinations that host policy routing sends through a secondary table's default route, including IPv4-mapped and NAT64 destinations.
- 21a0c2c: Clear a saved agent revocation when the verified release manifest lifts it, including after the device has updated to a different version.
- 2d1d84d: Keep a guest file write from retrying publication when a failed rename leaves the destination identity unknown.
- 04e8106: Let active base-image reads finish before publishing a rebuilt image. New reads wait while publication is pending, so overlapping sandbox creates cannot keep the rebuild waiting.
- 12f3bbe: Keep Linux guest RPC and tunnel vsock ports bound during helper restarts and preserve host-only peer admission. Rebuild Linux guest images to pick up the updated helper.
- 4b7556b: Preserve the exit status of macOS guest commands that exit before their timeout while a background process still holds their output pipes.
- 556e68d: Report build cancellation during macOS installer cleanup and preserve any VM stop error.
- 58e4f7c: Retrieve complete generic DNS answers in macOS sandboxes when the upstream resolver truncates its UDP response. The userspace gateway reports a DNS failure when it cannot retrieve a complete answer.
- 42cd065: Validate guest helper responses before forwarding them to callers or retaining exec results.
- 0fe99dd: Return the build context error when macOS installer setup fails after cancellation and before registering a completion callback.
- 5856391: Verify guest readiness before syncing the clock after a Darwin memory-state restore.
- d382dec: Reject sparse tar entries during OwnSand snapshot imports and SandCrew's pinned Node.js installation. Sparse entries can expand beyond the size of the tar data.
- 31b8718: Reserve disk space during memory-state pauses so concurrent saves account for each other. If there is too little space for a new pause, the sandbox stays running and the pause returns `resource_exhausted`.
- 0a0b858: Return an extraction error if Windows link resolution panics during tar extraction. A failed OwnSand snapshot import discards the partial snapshot and leaves the agent running.
- 236acc1: Share the lock file code of the image locks and the enrollment lock. An enrollment lock that the agent rejects now reports the failed operation and the lock path.
- 3eee6c9: Retry transient desktop management listener accept errors.

## 0.4.3

### Patch Changes

- eceefff: A restarted Linux or macOS guest helper now finds a renamed upload destination whose path has `..` after a symbolic link to another file system. Before, it dropped the upload record and left the temporary file and its reservation behind.
- 2e10e4f: Return `aborted` for a create that the maximum lifetime ends while the sandbox is still starting, instead of a reply without an error.
- 76a642f: Bound the gateway DNS work of each sandbox in the userspace network stack on macOS and Windows: limit the UDP queries in flight and the TCP connections, end a TCP connection 30 seconds after its admission, and end each host resolver lookup after 5 seconds.
- e0c1f94: Set the guest clock after a snapshot of a running sandbox, so the guest clock no longer falls behind the host clock by the duration of the capture.
- eeecc28: On Linux, flush the saved-state directory after removing the completion marker, before a restored guest can run. A host crash or power loss can no longer bring the marker back and restore old memory against a changed disk.
- d268750: On Linux hosts, a sandbox no longer receives the network link of a deleted paused sandbox while its tap device still exists after a failed removal.
- c495e95: Resuming a memory-state-paused sandbox of the `process` test runtime after an agent restart now keeps a recorded socket directory that the sandbox does not own, and logs a warning, instead of deleting it with its contents.
- e40cff1: Record a lost sandbox as `DELETED` with its idle or maximum TTL end reason when saving its end failed and the deadline passed before the retry. Before, it stayed `FAILED` with `LOST_ON_DEVICE`.
- f87d160: Reject a macOS disk of the requested size whose primary partition table header declares another usable range or backup location, instead of rewriting the table.
- b6fb495: `ownsand-agent reset` now names the configured state directory in its confirmation when that directory does not exist and its path crosses a symbolic link.
- 1ac5452: Limit Linux IPv4 forwarding enabled by the agent to sandbox traffic, existing forwarded interfaces and traffic switched within each bridge. Restore the host's earlier settings after the last sandbox detaches or during host cleanup. Forwarding enabled by earlier agent versions without an ownership marker is treated as host-owned until it is reset or the host reboots.
- 0212b62: Send the exec start request again after a guest stream fails, until the guest shows the exec, so a stream that fails before delivery no longer ends the exec with `not_found`. The guest helper records each started exec on disk, so a replacement helper never starts the same exec again.
- 192ffb6: A file write now treats two spellings of one `write_id` that differ only in hex case as the same write. A retry or a later chunk in the other case continues the write instead of failing with `not_found` or creating a second staging file.
- 51bca2c: Check available disk space before packing a snapshot export and report local disk or quota exhaustion as `RESOURCE_EXHAUSTED`.
- 3a99987: On macOS, `ownsand-guest` reports `permission_denied` when a write workspace has an ACL. Recovery retires affected records without removing entries from the rejected workspace and retries when ACL inspection itself fails.
- de0ec48: Uploads on a Linux or macOS guest now succeed when an earlier helper left a private write workspace without owner access, for example after it started under `umask 0200`. The helper restores mode `0700` on its own owner-only workspace and keeps rejecting every other entry without a change.

## 0.4.2

### Patch Changes

- 099bac3: Disable ICE multicast DNS so a session opens no listener on UDP port 5353.
- ad5adcf: Cancel an unpublished snapshot capture when the maximum TTL passes after an earlier idle deadline.
- 928bca8: Keep recovered process ancestry for worker cleanup and check every live member of an owned worker group before the process runtime reports a pause.
- c6f5785: Keep the socket directory owner marker until the rest of the directory is removed, so a failed cleanup stays retryable.

## 0.4.1

### Patch Changes

- 2dfa037: Link the systemd unit to OwnSand in Delino Console.

## 0.4.0

### Minor Changes

- 6c38700: The privileged Linux agent now runs each Firecracker VM in a separate jail and refuses to launch without isolation. Run the service as root instead of granting capabilities to a non-root account. Use a static Firecracker binary and a state file system that permits execution, hard links and device nodes. Reserve UIDs and GIDs 2000000000 through 2000016383 for the agent and allow the service to create namespaces, change credentials and set up a chroot. Unprivileged local runs without Linux capabilities still use the agent account.

### Patch Changes

- db3ea64: Show readable values in `ownsand-agent status` instead of protobuf enum names (`up to date`, `linux`), and reword some agent and guest error messages.
- 43aa06e: Stop exec workers of the `process` test runtime also when the cleanup of a guest helper runs out of time.
- effbf61: Dial the relay connection of a new agent channel as soon as it has a live grant, without the rest of the back-off delay that failures of the previous channel raised.
- 6a25b29: Report a full disk or an exceeded quota during a snapshot import on a Windows host as `RESOURCE_EXHAUSTED` instead of `INTERNAL`.
- 8946215: Reject a Windows root device UNC path with an empty host or share, such as `\??\UNC\server\\`, as `invalid_argument` before a file read or write reaches the guest.

## 0.3.5

### Patch Changes

- de34328: Publish the signed Apple silicon installer independently of the Windows installers. Keep agent updates available on all platforms.
- acbbff1: Place new sandboxes using available host memory, CPU usage and local admission settings. Bind device enrollment to the selected organization.
- 53ac93c: Distribute independent macOS and Windows service installers that preserve device identity.
- 35aeb12: Publish and verify Linux guest images with a pinned SJE runtime.
- 5847190: Manage enrollment, admission and service health with an authorized local desktop client.
- b7c44fa: Refresh agent release policy from the signed distribution manifest.
- daee061: Rewrite unclear disk space, deletion, installer and Windows service launcher messages, and correct the wording of two help texts.

## 0.3.4

### Patch Changes

- 27cf91b: Build with Go 1.26.12, which fixes GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in the standard library.
- c9cfd6d: Update `golang.org/x/net` to v0.64.0 (GO-2026-7051, GO-2026-7052).

## 0.3.3

### Patch Changes

- 881ab63: Fix a race in the process test runtime that could replace the guest helper's
  launch error with "file already closed".

## 0.3.2

### Patch Changes

- 2d9abfc: A Linux or macOS guest helper now removes all files of an expired unfinished upload after its destination directory was renamed, also when the upload reservation is in that directory because the destination is on another mount. Before, the temporary file and its seed link stayed in the renamed directory.
- 2d9abfc: A restarted Linux or macOS guest helper now finds an upload destination directory that was renamed before the restart, and removes its temporary file there when the unfinished upload expires. Before, the helper dropped its cleanup record and the temporary file stayed.
- a9600e3: Enforce the timeout of a running command on Linux guests after the guest helper exits and restarts.
- 99936a6: On Linux, `ownsand-agent` waits for the whole exit deadline of a Firecracker process. A process that exits in the last millisecond of the wait no longer makes a delete or an offline reset fail.
- 2120946: Keep one file read snapshot when a caller resumes a read with another hex case of the same `read_id`.
- 4a71013: Keep the error of the last completed guest readiness probe when the caller cancels a retry.
- c78720e: On Linux, `ownsand-agent` now fails a network policy refresh when an IPv6 route record is incomplete or invalid. It keeps the policy that it applied last. Before, it applied a new policy without that route.
- 929b910: Keep a relay grant when the agent aborts its stream for a protocol violation, so a running exec does not lose its grant.
- a1bada5: Publish the exit of a Firecracker process even when the log sink stalls on a console log diagnostic, so that a stop does not time out for a process that already ended.
- 4c4fe1d: Treat a Firecracker API response that does not end within the 64 KiB read limit as a failed request, so it cannot mark the API ready.
- 806a3a5: Do not report a new sandbox as `RUNNING` with an idle deadline that expired while its record was saved.
- 11aeba5: Confirm that the process handle and the launch evidence identify the same Firecracker process before orphan clean-up uses the exit of that handle.
- be1634c: Update `status.json` on each failed device removal attempt, so that an enrolled device that retries its local clean-up after restarts does not report a stale status.
- 6c4ad3f: `ownsand-agent reset` now rejects a state directory that resolves to the filesystem root on Linux and macOS.
- 1a65746: Keep owner access on the snapshot capture directory, so that a snapshot succeeds when the agent runs with a umask that removes owner access.
- 63e4ff1: Accept a process runtime supervisor reply that was decoded before the deadline when the waiting goroutine runs after it.
- e8d416e: The agent no longer reports a sandbox revision whose record save failed when it reports a moved idle deadline. State reports and resends keep the previous record until a retry succeeds.
- c10a970: Keep the "no confirmation within" text in the Windows setup cleanup error when the cleanup deadline fires while the error is built.
- c3fe518: The Linux guest helper now accepts vsock connections only from the host. It closes guest-local and unidentified connections before it serves them.
- 34e636d: Recover an interrupted write reservation that a restrictive umask left without owner read access in the guest helper.
- 9a50c5e: Omit the rejected listener value from the guest helper startup log when the listener spec is malformed.
- bb8646a: Refuse new relay streams and requests as soon as the agent channel that granted them closes.
- 7ed027e: Refuse the filesystem root as the state directory on Linux and macOS, so the agent cannot restrict access to the whole host.
- fc934f2: Remove the staging link of a failed upload initialization when the destination directory moved before the guest helper pinned it.
- 5f1b06e: Report the tested-version advisory when the first line of `firecracker --version` has any token after the pinned version.
- bd0c3dd: Make Pause and Delete of the process test runtime cover a worker that moved to another process group after the first listing.
- 9563eb9: Refuse a Linux or macOS state directory, or required subdirectory, that the agent account does not own.
- d9c0039: Verify that a discovered worker group still belongs to the sandbox before the `process` test runtime signals it.

## 0.3.1

### Patch Changes

- 4ea0e67: Flush the destination directory of an expired write before the guest helper releases its reservation seed or removes its recovery record.
- 6c88d90: `ownsand-guest` now rejects a fixed staging path that reaches the destination itself (a case variant on a case-folding file system, a hard link or a symbolic link) as an invalid temporary path before it opens or truncates the file, so the destination keeps its previous content.
- 51e99b4: Keep `firecracker.log` within its 1 MiB cap when a log write from a failed memory restore completes after the cold-boot fallback opened the log.
- 9ee465e: Check the remaining disk capacity of a device without adding the stored allocations to the requested disk. Before, a sum beyond the signed 64-bit range wrapped negative, and the agent could create a sandbox on a device whose disk capacity was already held. Such a create now fails with `resource exhausted`.
- 3f3cbc1: Restore owner-only permissions (mode `0600`) on an existing console log when the agent opens it, so a Firecracker log that an older version created with wider permissions is no longer readable by other local users.

## 0.3.0

### Minor Changes

- ae8ea91: Pause a sandbox to the device disk. On a device that offers it, `PauseSandbox` saves the memory of the sandbox and stops its VM. The paused sandbox then uses no vCPU and no memory of the device, does not block an agent update, and is still `PAUSED` after the agent restarts. Its disk allocation includes the saved memory. `ResumeSandbox` reserves the vCPUs and memory again and fails with `unavailable` when the device has no room; the sandbox then stays paused. A saved state that cannot be restored ends the sandbox with the new end reason `RESTORE_FAILED`. The billing suspension uses the same pause. The agent offers the pause with `OWNSAND_AGENT_MEMORY_STATE_PAUSE=true`; it is off by default.

### Patch Changes

- 44e4585: The Linux guest helper now keeps the real exit status and reports `timed_out=false` when the direct child of an exec exited before the timeout but the helper had not reaped it yet when the timeout fired. It also sends no timeout signal to the process group of that command, so a descendant that still runs is left alone. A direct child that still runs at the deadline keeps the existing timeout cleanup.
- b05f249: Create the private write workspace in the destination directory of a write to another volume, and set its mode, through a pinned descriptor. A concurrent change of the workspace path can no longer make the helper change the permissions of an unrelated file or directory, and the helper rejects a workspace that it cannot verify.
- e5be690: Keep the output of a detached macOS restore console drain out of the fallback console log. A drain write that waits behind another log write now sees the detach when it gets its turn, so late restore bytes can no longer append to the log or use up the cap of the cold-boot fallback.
- fb2a360: Change the mode of a leftover listener lock sidecar only on the file that the Linux guest helper verified. The recovery of a `unix://` listener lock now opens the sidecar once, checks its type and owner on that descriptor, and changes the mode through the descriptor. A path that changes during the repair no longer receives the mode change, and the entry stays unchanged when the identity cannot be confirmed.
- 5a046d7: Reject GPT used entries that start outside the usable sectors or end outside them before the agent accepts or rewrites a disk image.
- dc8dbdf: Remove the distinct staging name of a finished write when the destination already named the staged file.

## 0.2.0

### Minor Changes

- 2a3f37f: Accept a sandbox create without `max_ttl`. The sandbox then has no maximum lifetime and ends only by a delete, its `idle_ttl`, a device removal, an organization deletion or a failure. `idle_ttl` stays required and is at most 7 days without `max_ttl`. The control plane places such a sandbox only on a device whose agent supports it. A sandbox without `max_ttl` can hold a pending agent update until it ends.

### Patch Changes

- bb60aee: The process test runtime on Linux now reports an incomplete worker inventory when the only parent link between the helper and a readable worker is a process entry that the listing cannot read and that is in the helper session. Pause and Resume fail instead of reporting success with that worker omitted, and Delete and the supervisor cleanup signal the groups behind that entry and report the error. Only the process test runtime changes; unrelated unreadable entries still do not fail the discovery.
- 03dcb30: Made the in-process OwnSand device fixture reject a challenge at or after its advertised 60-second deadline with `unauthenticated`, in both `Authenticate` and `ConfirmRemoval`, and leave the nonce unconsumed, as the production service does. Only test code changes; the agent behavior does not change.
- b64ffb7: Keep the Firecracker VM directory and launch record, and report a cleanup error, when `Delete` finds a launch record that exists but cannot be decoded or has an unsupported shape. The agent no longer reports the sandbox deleted while its process may still run, sends no signal without ownership proof, and keeps the sandbox for a cleanup retry after a restart.
- ff52ecb: Restore the saved record of a sandbox when its VM exits while a failed snapshot's pause record is saved, so a restart after a failed termination save keeps `IDLE_TTL_EXPIRED` instead of reporting `LOST_ON_DEVICE`.
- 2846e2f: Make the process test runtime remove the external socket directory of an untracked sandbox only when the sandbox owns it. The runtime now marks the directory with the sandbox ID, so a damaged `socket-dir` record that names another `osb-` directory no longer deletes it.
- b3ebd3c: `ownsand-guest` now claims a fixed staging file by the identity of the open file before it truncates it, so two overlapping in-process writes that reach one staging file under different names, such as a hard link, can no longer both write it: the later claimant fails with a busy error and leaves the stage and its destination unchanged.
- e1738b8: Keep user information out of the control plane URL that `ownsand-agent status` prints, also for URLs that earlier runs stored.
- 328d0c3: Omit environment values from the startup error that `ownsand-agent run` writes to the systemd and launchd service logs. The error names the invalid setting and its reason, and the exit status stays 2.

## 0.1.3

### Patch Changes

- 609f165: Made the portable ISO lock fixtures observe a contender at the held lock before they cancel the wait or release the holder, so a delayed contender or an uncontended attempt no longer passes the same-path and failed-dismount checks. Only test code changes; the ISO lock behavior does not change.

## 0.1.2

### Patch Changes

- 5194b7c: Added a test seam to the Windows status writer so that the cancellation test cancels only after a failed replacement. The one-second retry limit and the status publication behavior do not change.
- 13e8bc7: Limit the concurrent gateway DNS work of each Windows sandbox to 64 forwarded UDP queries and 32 TCP connections.
- 515f5be: Cancel a pending Hyper-V connect to the guest helper on Windows hosts when the caller cancels, the dial times out, the VM exits or the image build VM closes. The native socket and operation are released before the dial returns.
- 48517e3: Stop accepting relay responses for a grant as soon as the agent removes it because of a revocation, a replacement, the stream deadline or the loss of the agent channel. Before, a response accepted while the agent ended the grant's streams could reach the caller in place of the expected session end.
- 3886500: Keep the files that the macOS image build installs on the guest inside the mounted Data volume. A symbolic link on the guest disk that leads outside the volume now fails the build instead of changing host files as root.
- 83e08cb: Report an error when the process runtime cannot read the details of a live member of a tracked worker group. The worker enumeration and the final pause confirmation scan now classify unreadable process entries in the same way as the first confirmation scan, so a pause no longer succeeds with an unconfirmed worker. The supervisor cleanup after an agent exit still kills the discovered worker groups when one of their members is unreadable, so those workers are not orphaned.
- 954012b: Count a failed create whose VM stop is not confirmed against the device limits. The agent now reserves its vCPUs, memory, disk and macOS guest slot until the cleanup succeeds, also across a restart. Previously, later creates could exceed the configured limits.
- f38a758: Final device removal now deletes a case-variant hard link to the state record (such as `Agent.json` on a case-sensitive file system) instead of leaving it in the state directory.
- 4772c29: Detach a Windows installation ISO that attaches after its mount command timed out or was killed, so that a failed image build does not leave it attached.
- ca64bfb: The Windows Hyper-V runtime now closes a guest connection and returns a VM-stopped error when it already knows that the VM exited as the dial completes.
- ef6682c: End the Hyper-V console copy of a stopped or deleted sandbox when a write to `console.log` is stalled.
- 1abc169: The Windows guest helper now ends every process that a timed-out command started, including processes whose parent already exited, never signals a process that only reuses a process ID, and logs a warning when the cleanup is unresolved. A command with a timeout can no longer start a process with `CREATE_BREAKAWAY_FROM_JOB`.
- dc112f2: On Linux, flush the state directory after `enroll` writes the control plane origin and again after it writes the completed identity, and report a failed flush as an enrollment error instead of success.
- 0bf80ac: Flush the Ownsand guest state path even when an ancestor that the guest helper can write to cannot be opened for reading.
- 270c47c: Offer Windows guests only on a native x64 Windows host: an x64 agent that runs under emulation on a Windows Arm64 host no longer reports the Windows guest or Windows base image, and rejects a Windows create before it prepares a disk.
- 91aa1d4: Reject a guest supervisor reply that is ready after the create context ended. Create now returns the cancellation error and the background cleanup reaps the supervisor, instead of accepting the helper PID and running synchronous failed-start cleanup.
- 0001341: Recover stale macOS image build staging on case-sensitive volumes when a mount belongs to a separate directory whose name differs from staging only in letter case.
- 6f6e8dd: On Windows, a service stop now keeps the exit code of a payload that exited before the console interrupt. It no longer reports a stop failure for that payload.
- 24ea2e0: Keep the console of a macOS Linux guest draining when a cold boot follows a failed memory-state restore whose console log write is still stalled. Until that write returns, the agent discards the console output of the cold-boot attempt, so the guest does not block.
- ab270a7: Report a missing program interpreter, not a missing program, when the Linux guest helper reaches the program through a symlink followed by `..`.
- 9be9f6f: Keep the guest helper's read markers across a helper restart, so a resumed download fails with `aborted` instead of continuing with bytes from a newer version of the file.
- 49f9602: Fix read and write deadlines on the Hyper-V network tunnel: start no I/O after a deadline, report a deadline or a close as such, and keep I/O buffers pinned until the operation completes.
- 7a3e9af: Keep the last reported macOS base image, its hardware models and its check when the virtualization entitlement check fails while an image build or recovery defers the image probe.
- 7d17f83: Keep the recorded end reason, such as a caller delete, when a queued TTL cleanup runs after a failed end attempt.
- c64cc40: The guest helper `unix://` test listener no longer deletes an entry that replaces its stale socket file while it cleans up. It keeps that entry and fails to start with the in-use error.
- d432944: Report the cancellation or deadline error when a macOS image build is interrupted during a disk plist conversion, instead of only `plutil: signal: killed`.
- b46973d: Keep the guest helper socket of the macOS `process` test runtime connectable when the agent runs under a umask that removes owner write access, so a snapshot restore no longer stalls at guest readiness.
- 7296763: Keep the cleanup state of a macOS process-runtime sandbox when the agent cannot record its socket directory and also cannot remove it. The create now reports both errors, and a later delete removes the directory.
- 4c606ef: Keep a file that replaces a write staging entry while the Linux or macOS guest helper cleans up an expired write.
- f2d8bb7: Keep an unrelated `.payload-<digest>.exe.new.tmp-<n>` file when the launcher prunes abandoned staging files.
- 4e58127: On macOS, closing a guest helper `unix://@name` test listener no longer removes a socket that another process put at the path while the listener started.
- 0b0026f: Keep the macOS VM of a failed memory-state restore after its first unconfirmed stop. The create no longer starts a second 10-second stop window or falls back to the disk. It returns the stop error, `ErrVMMayRun` and any create context error, and a later stop retry removes the VM.
- 2af1d08: Keep the last reported Windows base image when a Host Compute Service check fails while an image build or recovery defers the image probe.
- 614cc62: On Windows, DNS forwarding for a guest now keeps the network interface of an IPv6 link-local DNS server of the host, so record types such as `SOA`, `CAA` and `PTR` reach that server.
- 2c86ade: Sync each write record refresh before it replaces the record, so a power loss cannot leave a staging file without a cleanup record.
- 2179eb8: On Windows, when both the replacement of a file and the removal of its temporary file fail, the error message no longer shows the path of the temporary file.
- 5252d34: End a peer-to-peer session when the caller sends a text message on the data channel, instead of accepting it as data.
- d898fc8: Report the caller's cancellation or deadline when the Enroll call returns a late RPC error after the caller's context ended.
- 631cf9a: On Windows, gateway DNS forwarding no longer uses a host DNS server in `fec0::/10`. Before, only the servers in `fec0::/16` were excluded.
- 43e4b04: On macOS, a snapshot capture now fails when the agent cannot read the size of a required snapshot file. Before, it could publish a `READY` snapshot with an understated size or a missing file.
- 05e77b0: The guest helper now keeps the 5-second shutdown grace for open requests when a shutdown signal overlaps a terminal accept error. It still reports the accept error.
- fa9d03d: Omit the internal `--service-manager` flag from command help and flag-error usage.
- 9b818d9: Close the agent channel when a heartbeat acknowledgement is processed at or after the acknowledgement deadline, instead of letting it extend the expired channel.
- 86ff631: Preserve idle expiry when a sandbox VM exits while an exec is still recorded as running.
- 506eb2a: Keep a queued update when a pin to the running version is rejected because the agent cannot clear an earlier pending update record. The queued update can still install.
- c3dfdc7: Reject a Windows disk that is not a fixed or dynamic VHDX before the Hyper-V runtime opens it for growth. A differencing disk in an imported snapshot can name any parent path, including a UNC path, and the agent opened that path with its own account. The runtime now checks the provider subtype of the copy without opening its parents, and a create from a differencing disk fails as unsupported.
- 414959e: Reject a macOS guest disk whose GPT header has a nonzero `Reserved` field. The agent accepted such a primary or backup header on a disk that already had the requested size, and a disk growth copied the value of the primary header into both headers. Both operations now return a `gpt:` error and leave the disk unchanged.
- 93fbfbc: Stop the agent startup with a state error when `execs.json` holds a top-level JSON `null`, instead of replacing the exec records with an empty list.
- a30aaf3: `ownsand-agent service migrate` and `ownsand-agent service prepare` now reject unexpected arguments before they prepare the Windows launcher or change the service.
- 28e22b4: `ownsand-agent service print` on Windows now fails when a setting holds a character that Command Prompt would change in the printed `reg.exe` command: a double quote, a control character, or exclamation marks with delayed expansion. Use `ownsand-agent service install` for those settings.
- f72affb: On Windows hosts, send a guest link frame again when the Hyper-V socket buffer is full, for at most 10 seconds, instead of closing the tunnel connection at once.
- 56cf08f: On Windows, an image build now stops before it removes staging when it cannot tell where the `--iso` or `--guest-binary` path leads, for example through a junction with an NT device target. It also checks the path below a reparse point that is not a link, such as a cloud placeholder directory.
- 4e0fe42: Check the usable sector range of both GPT headers on a macOS disk that already has the requested size. A header whose first or last usable sector differs from the partition table, or whose range overlaps the backup entry array, now returns a `gpt:` error before the cold boot proceeds.
- f40670f: The Windows gateway DNS forwarder now spends at most 2 seconds on one host DNS server, including a TCP retry, and keeps the DNSSEC OK (DO) bit of a guest query, so the guest can receive DNSSEC records.
- 4c77ec6: On Windows, a status read in progress no longer blocks the deletion of the status report, so it cannot interrupt the local cleanup of a device removal or `reset`.
- 5106a15: Keep `/1` routes whose outgoing interface is unknown in the blocked set of `OUTBOUND` sandboxes. Before, two such routes, for example routes that refer to nexthop objects only by `nhid`, counted as a default route and guests could reach their prefixes.
- 4d94f42: Give a new read marker mode 0600 under a restrictive umask, so the guest helper can record the end of the read.
- 2daa097: The Linux guest helper now logs an error when it cannot read the kernel command line during network tunnel setup. It still serves without a tunnel.
- 7da5db6: On Windows, the guest helper now starts an abstract `unix://@name` listener when a file with the same name exists. The file stays unchanged.
- c1d0872: On Windows, the guest helper now keeps the temporary file of an upload separate from a target whose name Win32 resolves to that temporary file, such as a name with a trailing period or space. Unfinished uploads no longer show at the target.
- 0889bfa: Send ready exec output, a truncation marker or the final event instead of a keepalive when it arrived before the keepalive interval expired.
- 69fa551: Keep the busy and context errors when an enrollment lock open or lock attempt fails after its context ended.
- 819d537: Keep a snapshot directory when its record entry exists but cannot be read, such as a dangling symbolic link. Startup now fails with a load error instead of removing the snapshot content as an incomplete snapshot. A directory with no record entry is still removed.
- c3b619b: Recover the Windows service payload when an abandoned staged executable leaves no space for the restore.
- 7593902: Refuse a snapshot import whose part sizes add up to more than the signed 64-bit range. Before, the free-disk check wrapped and could let such an import start. It now fails with `RESOURCE_EXHAUSTED`.
- 6c3e06a: Refuse an agent channel envelope when the channel closes while the agent sends it, so that the agent logs the unsent message instead of treating it as queued.
- c1fe720: Fixed a guest file write retry that could replace a newer destination. When the rename into place reports an error and the Linux or macOS guest helper cannot confirm that nothing was published, the write now fails with `not_found` (`write completion is unknown`) and is not published again. NFS can apply a rename and still report an error.
- 5bea4ce: Reject a nonblank `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS` value that holds only separators and whitespace. The agent now stops with a configuration error that names the setting.
- dedf9a9: Reject a volume root, such as `C:\` or the root of a UNC share, as the Windows state directory before the agent changes permissions, creates entries or deletes state.
- 50c01d6: Reject a pause or resume whose VM exits before the new state is published, and end the sandbox from its previous state.
- 1ffdfb1: On Windows image builds, `ownsand-agent image build` now rejects a `--guest-binary` helper that declares the amd64 machine but has a PE32 optional header. Windows cannot run such a file.
- c8090be: Reject a snapshot restore whose requested disk is below the actual capacity of the snapshot disk. Legacy snapshots can hold a larger disk than their recorded size. The create now fails with the unsupported-resource error before the agent registers a VM, attaches a disk or restores a memory state, and keeps the snapshot.
- a8e6972: Reject a symbolic link at the state root in `reset` on Linux and macOS before the command takes the enrollment lock or deletes content, so that reset no longer wipes the link target. The startup check already rejected such a root.
- 7365d33: Fail a snapshot export before it requests upload URLs when the snapshot holds a symbolic link that the import would reject, such as a link to itself or a link that leaves the snapshot through another link.
- d9fef5d: Release the console cap warning entry of a VM log after the VM directory is removed (sandbox delete, or cleanup of a failed create, on Firecracker, Virtualization.framework and Hyper-V). Previously each capped log left one entry in the agent process until it restarted. A log that stays in place after a failed stop or removal keeps its entry, so a reopened file still logs the cap event once.
- 753337f: Repair a Windows state file or directory that has an empty access control list. The agent restores the inherited access instead of failing with "Access is denied".
- 815adcd: Report a closed standard output pipe when `ownsand-guest --version` cannot write the version, instead of ending from SIGPIPE without a diagnostic.
- bf62f7f: Report a failed metadata read of the source file during a guest file read as a file system error instead of a file-changed abort.
- 5362225: Report the resolved physical state directory in the `reset` success message, so it names the directory that reset deleted when a symlinked parent is followed by `..`.
- c237f78: Report an unreadable saved `agent.json` before `enroll` sends the enrollment call, so the one-time token is not spent on a local failure.
- 1d63f1f: Keep a process-runtime sandbox, its files and its exit notification until the guest helper exit is confirmed, so a supervisor that ended without proof, such as one that was killed on macOS, no longer lets cleanup remove the files of a helper that may still run.
- bec3460: Restore the state layout (sandbox, snapshot, VM, image and update directories) when `enroll` finishes an earlier confirmed device removal, so `status` reports empty inventories after re-enrollment before the agent service starts.
- 40893fe: Treat `ENOTDIR` as absence when the guest looks up the private publication name after a write, so a finished write whose path now runs through a regular file is retired instead of being retried on every sweep.
- cf2bc39: The guest helper now keeps a read marker whose removal failed at read expiry and retries the removal in later sweeps, so a transient file system error no longer leaves a stale marker that makes a later read of the same ID fail with `aborted`.
- 727061e: Retry the removal of a read marker that the guest helper created for a preparation that failed to publish. A same-ID read after the file system recovers now prepares a fresh snapshot instead of failing with `ABORTED`, and fails with `UNAVAILABLE` while the removal still fails.
- 4221a96: Retry `EINTR` and `ECONNABORTED` immediately in the guest helper's vsock accept, so a queued connection that resets before accept no longer ends the helper on macOS guests.
- 741b284: The Windows guest helper now tries the clock privilege setup again after an error, and reads only the 32-bit result of the Windows clock call.
- 9ab7638: Start the next Windows guest log record on its own line after a write that committed only a part of a record.
- b607b88: Let a Windows guest read a stable file that another application holds open with delete access, instead of failing the read snapshot with a sharing violation.
- eb035c8: Canceling an OwnSand root file system build now signals only the build's own formatter. A canceled build whose formatter already exited can no longer signal an unrelated process that reused the formatter's process ID.
- 8d8cc4b: Do not let a pending idle deadline report publish a pause or resume record that the maximum TTL overtook while it was saved.
- 15499f1: Keep the host network resources when `ownsand-agent reset` cannot take the enrollment lock. The reset no longer deletes the tap devices and firewall rules of a VM whose stop it has not confirmed, and it still prints the retry message and exits with status 1.
- 023f59d: Keep Firecracker host network resources when `reset` fails before it can check the VM launch records, for example when the enrollment lock cannot be opened.
- 5cb107b: Stop guest readiness retries when the caller deadline has passed, even before the context signals it.
- 13991c6: Stop ordinary exec workers in the `process` test runtime when their guest helper exits unexpectedly.
- 10bbc9f: After a Virtualization.framework memory-state restore, the agent now logs a warning when the guest clock update reports success only after its 10-second timeout expired.

## 0.1.1

### Patch Changes

- 89fe453: Keep the Linux image and kernel builder bind mounts pointed at the resolved host directory when a cache or output path ends in whitespace or contains a carriage return. Docker trims or rewrites such a `--mount` source, so the builders now mount it through a symbolic link in the build stage, and exit before they create a container when the stage path itself cannot be named that way.
- 50240d6: Return the context error from the shared retry backoff sleep when the context has already ended, including for zero and short delays.
- 0b91c26: Cancel the pending host lookups of the gateway DNS server when a macOS or Windows sandbox network closes, so teardown no longer waits for a slow or unreachable host resolver and the DNS worker goroutines exit promptly.
- 2d27c28: Confirm that the process runtime observed the helper and the worker groups stopped before a failed resume returns its plain error.
- 1b19221: Extract a tar file entry that sits directly under an in-root directory link by creating the missing link target with mode 0700, so the archive no longer fails on that entry. A later header for the target directory still sets its mode.
- 30479da: Report an exec whose working directory cannot be inspected (for example a permission or I/O error) as `OTHER` with a path-free message instead of `WORKING_DIRECTORY_INVALID`, which now means only that the directory does not exist or is not a directory.
- 09d1833: End relay streams at the grant's stream deadline with a per-grant timer and refuse outbound frames at or after the deadline, so a stream no longer admits work or keeps a blocked sender waiting until the next housekeeping sweep.
- 8e47ac4: Enforce the Windows image build setup-file cleanup deadline at its boundary, so no guest probe or delete starts at or after the deadline and a file absence reported at or after it no longer confirms the cleanup.
- eae68bb: Fail a sandbox create when its VM exits while the agent saves the first `RUNNING` record, instead of reporting `RUNNING` for a VM that is already gone.
- 0522aa4: Let a guest write manager take its own publication callback, which only tests set, so the shutdown tests hold a write at its rename without replacing a package-level variable. The behavior of a released guest does not change.
- 2eb03c0: Keep exponential backoff delays positive when `Max` is omitted or not positive. A nonpositive `Max` now means no cap, so each step doubles with jitter and saturates at the largest duration instead of alternating with zero.
- 842f734: Keep a failed or timed-out Hyper-V create registered, with its files, until the VM stop is confirmed, and report both the original error and any cleanup error, so an unconfirmed stop can be retried instead of leaking a running VM.
- 3b8d230: Keep the macOS image build staging directory when a readable mount path resolves through a symlink to the staging root or one of its descendants, and fail closed when the mount path cannot be resolved.
- 7a867e6: Keep the failed readiness probe error when the caller context ends at the same time as the retry timer in `WaitReady`.
- dce7feb: Keep the restore error discoverable when the macOS VM runtime also fails to stop the VM after a failed restore with a live create context. Both Darwin create paths now return the restore and stop errors joined, so `errors.Is` finds either cause. A canceled context with an unconfirmed stop still reports the cancellation and `ErrVMMayRun` diagnostics and keeps its resources.
- ef6e5a8: Close the open relay connections of the userspace network stack on macOS and Windows when a network policy refresh blocks their destination. Allowed connections stay open.
- ca1b17c: Add an unexported test hook that reports when `Export` has hashed a snapshot part, so that a test can check the hash happens before the upload URL request. The behavior of the agent does not change.
- 5e6b668: Abort a sandbox resume with `ABORTED` and keep the prior idle deadline when the VM already exited, so the exit watcher records the lost VM instead of a `RUNNING` revision.
- 7eefde0: Abort a snapshot capture that finishes at or after the maximum expiry of its sandbox, so that no `READY` snapshot is published and its content is removed even when no tick ran or the idle teardown had begun.
- 2eb03c0: Accept a relative kernel cache directory that starts with a hyphen in the kernel source helper. The helper qualifies it with `./` and ends the `mkdir` options with `--`, so a cold run creates the directory and publishes the verified archive in it.
- 2eb03c0: Accept a `TMPDIR` that starts with a hyphen in the Linux rootfs builder. The scratch and stage directories are now created with `mktemp --`, so such a value names a relative directory and is no longer read as a `mktemp` option.
- d7ede45: `ownsand-guest` now counts the read expiry sweep's marker removal in the read shutdown wait, admits the marker record of a read preparation atomically with the close fence, and no longer deletes a failed marker record after close, so a stalled marker call gets the two-second read grace and no new marker call starts after the helper closes.
- 8b2397e: Publish the exit of a Firecracker process after a bounded wait for its console output, so a stalled console log write no longer keeps the exit open and makes every stop of the sandbox time out.
- 61761c9: Bound each stale tap deletion and the nftables table deletion of the host clean-up with its own deadline, so a hung `ip` or `nft` command no longer blocks the agent start, reset and device removal.
- 9c3b293: Resolve a configured relay stream receive window above the datapath maximum to the default, so that every stream can create its receive window.
- 2278fa8: Keep macOS VM transition errors uncertain after a native call times out, and bound Hyper-V state readback by the recovery deadline so a late result no longer turns a timed-out command into a success.
- 784e213: Cancel a pending Hyper-V tunnel dial when the caller context ends, the dial timeout passes or the VM exits, and close its socket before the dial returns.
- 2eb03c0: Complete a file grant when a relay stream ends before the dispatcher returns a terminal error outcome. The grant is no longer left available and unreleased; a retryable error still leaves it available.
- 73c1aef: Describe a held image lock without claiming that another process holds it. The build in progress error, the image destination lock error and the deferred recovery log now state that the lock is held, which is also true when another build in the same process holds it.
- 5feab2b: Discard a macOS guest connection when the VM exit is already known at the dial result check.
- 2eb03c0: Clean up early cancellation in the Firecracker kernel fetcher.
- b90c713: Flush a Windows guest volume when a later mount path is fixed although its first mount path no longer resolves.
- 2eb03c0: Enforce the upload retention deadline in the guest helper when it admits a write continuation or an identical finish replay. An expired write now fails with `NOT_FOUND` (`write expired`) instead of refreshing its deadline or returning the cached receipt before the next sweep.
- 2eb03c0: Give a new Unix upload written by the guest helper the group that an ordinary new file gets in the destination directory (the directory group under a setgid parent on Linux, and always the directory group on macOS) instead of the private workspace group. An account that may not use the group keeps the workspace group.
- 2eb03c0: Keep temporary write intents in the guest helper when a startup directory listing or canonical record lookup fails. The canonical name stays reserved, so a retry with the same write ID fails with `unavailable` and cannot truncate the only copy of the intent; the next startup settles it.
- 2eb03c0: Report a guest write parent lookup failure other than a missing directory, such as an unsearchable ancestor, as a file system error instead of a missing parent. A small write also no longer fails with permission denied when the helper runs under an owner-restricting umask such as `0200` or `0400`.
- ea3e0bf: End a Firecracker disk copy that is not a reflink with the context error when the context ends after the last data chunk, so a canceled create removes the destination disk instead of reporting a successful copy.
- 1f76847: Confirm an interrupted macOS disk attach by file identity, so recovery detaches the device when the attached disk inventory names the staged image through another path to the same file, such as a symlinked directory or a hard link.
- 66a1c35: `ownsand-agent version` no longer reads the agent environment, so a valid `OWNSAND_AGENT_STATE_DIR` no longer appears as the `--state-dir` default in the usage text of `version --help` and `version --bogus`.
- c7b11cd: Parse the image build Docker timeout as decimal seconds and reap a build worker that cancellation interrupts before its PID registration.
- 8ec7646: Keep the confirmed removal record until the end of the final cleanup when the volume stores it as `Agent.json` with a different case, so a failed deletion of another entry no longer loses the record that the retry needs.
- 5e5a431: Keep the last failed API probe in the Firecracker startup error when the API socket does not become ready before the deadline.
- c73d442: Keep the last connection time of a device across agent restarts, and omit the `Control plane` line from the status output when neither the snapshot nor the saved settings supply a URL.
- 0def253: Keep the underlying cause when the Linux base image lookup fails for a reason other than a missing file, so the agent log no longer reports a permission error or symbolic link loop as a missing image.
- 66a1c35: A snapshot import whose local archive write fails now reports the local error (for example `RESOURCE_EXHAUSTED` for a full disk) even when the same read of the download body also returned an error. Before, the remembered body error replaced the write error and the import reported `download interrupted` (`DATA_LOSS`). A download-only failure keeps its sanitized text and a canceled import keeps the context error.
- be9aeaf: Remove the published record of a snapshot, and flush its directory, before deleting the snapshot content, so a removal that fails partway no longer leaves a ready record next to partial content that a restart would reuse. The next start cleans the directory up, and a retried delete finishes it.
- 7aec63d: Keep the error of the last failed readiness probe when the guest readiness wait rejects a late successful reply because the caller context ended, so the returned error shows both the context error and the probe failure.
- 87edcdf: Keep a snapshot whose record survived but whose content directory is missing unavailable after an agent restart, so it can be cleaned up by a repeated delete instead of being used as a ready copy.
- 46c6e4f: A pause or resume that loses to the maximum TTL while its record is saved is no longer reported to the control plane. The state report on reconnect and the resend of unacknowledged updates keep the last published state and revision until the `DELETING` record of the `MAX_TTL_EXPIRED` end is committed, also when the first teardown write fails.
- 22e1070: Keep the macOS image build provisioning timeouts independent, so a command deadline and an inherited build deadline are reported as distinct failures.
- 59af8e4: Reject a selected guest helper that sits inside the installed image, its backup or its recovery directory, so that image replacement no longer deletes it.
- dd12d62: Preserve a directory, symlink or other entry that replaces a startup update leftover before its cleanup retry. The retry now inspects the path first: an absent path clears the record, a non-regular entry is left in place and dropped from the retry list, and an inspection error keeps the record pending and is reported.
- 6eb48a9: Keep the interface and the routing table of a host route whose `proto` label equals `dev` or `table`, so complementary halves of such a route still pair and the guest block set no longer includes their prefixes.
- 2eb03c0: Give an abandoned process-runtime supervisor time to finish its cleanup before the runtime kills it. The cleanup runs under one five-second budget and the reaper waits that budget plus a margin, so a slow stop confirmation can no longer leave the helper's process group running.
- 2eb03c0: Query the host Go platform from the checkout in the Linux kernel and image build scripts, so the `go.mod` or workspace of the caller's directory cannot select the toolchain that answers and fail the build before the publish-lock helper is built.
- 5700e1a: Recheck cancellation before the native Hyper-V resume so an ended command context starts no resume call.
- 5429d80: Stop trusting the cached paused flag of a macOS VM after a pause or resume that timed out. The next pause, resume or snapshot reads the native state first, so a snapshot no longer copies the disk of a source that the timed-out resume already moved back to running.
- c67f0cd: `ownsand-guest` now rejects a second in-process write to a fixed staging file that reaches the same file through another path, such as a symbolic link to the directory, before it opens the file, so overlapping writers can no longer share one staging file.
- 2eb03c0: Fail `CopyTree` early with `ErrDestinationInsideSource` when the destination is the source directory or lies below it, instead of copying the tree into itself.
- 24ca043: Reject an enrollment reply that arrives at or after the enrollment or caller deadline even when the deadline timer has not published the context error yet, so the command reports the deadline error and writes no completion.
- e2ed9f0: Reject Firecracker API readiness when the response body does not finish before the readiness deadline.
- b7f2c3e: Return the context error when the macOS guest dial context has ended, and report a timeout when the dial result arrives after the local deadline, closing the connection once.
- cec6f95: Reject a WebRTC answer whose candidate gathering finished after the 10-second window instead of returning its SDP.
- e7f762b: Reject a primary or backup GPT header whose entry count or entry size differs from the partition table, even when the entry array has the same size in bytes, so the preflight check fails with a `gpt:` error that names the field.
- ba04081: Reject a stray operand of `enroll`, `run`, `service launch run` and `service install` with a usage error and exit code 2 before the command reads the enrollment token, opens the state directory or starts the agent, so an operand no longer hides a later `--state-dir` flag.
- 7215a95: Fail a snapshot export before any upload when the snapshot tree holds a symbolic link that the importer rejects, such as an absolute link, and name only the archive entry in the error.
- 2eb03c0: Write `release-manifest` output atomically to a destination with a long valid basename. The temporary file now has a short fixed name, so a 255-byte destination basename no longer fails with `file name too long`.
- 2440842: Remove abandoned Linux and macOS update staging files (`<exe>.new` and its interrupted write fragments) beside the executable at every agent start, under a per-executable installation guard, so an interrupted update no longer leaves up to 512 MiB files on disk.
- 2eb03c0: Remove the key file that `release-manifest keygen` created when it fails to write or close it, so a retry no longer fails with `file exists`. A pre-existing output file stays untouched, and a failed cleanup is reported together with the write error.
- 59a8191: Report a full disk or an exceeded quota during the staging or promotion of an imported snapshot as `resource_exhausted`.
- e2ada91: Report a Firecracker version that only contains the tested version as a substring, such as a release candidate or a newer patch release, as different from the version that this agent is tested with.
- 66a1c35: On Windows, the service launcher now reports an unconfirmed payload exit when its wait for the payload fails after it terminated the payload job. The returned failure keeps the earlier stop error and adds the wait error. Before, it treated the failed wait as an observed exit and dropped the wait error. A prompt exit, a failed read of the exit code of an exited payload and the job cleanup keep their behavior.
- d745b2e: Answer SOA, CAA and other DNS record types at the guest gateway on Windows through the host's DNS servers, and bound a stalled guest link write so that it cannot hold a UDP relay slot beyond the idle cleanup.
- 74475ab: Resolve the process runtime socket directory through the filesystem so the returned directory, the socket address and cleanup name the directory that exists when the temporary directory path contains symlinks.
- 449f05c: Restore owner-only access to the state subdirectories that a local data wipe recreates, so a restrictive process umask no longer leaves them unreadable.
- 9450e39: Retry the terminal record save of a failed create on the next tick once the runtime has stopped the VM, so a sandbox no longer stays `DELETING` until its maximum TTL when only that save failed.
- 30f4f9c: Retry a failed startup runtime cleanup of a saved live sandbox record at the next tick, before any TTL deadline, and publish the terminal state with its reason once cleanup and the terminal save succeed.
- 6a05290: Require 2,048 MiB of memory for Windows Server 2025 Server Core in the Windows image build and in the image metadata; older Server Core releases keep 1,024 MiB.
- 2eb03c0: Prune stale Windows staging files and remove abandoned payload selection files during service payload recovery.
- 0db8c12: Measure a nonfinal initial state report page without the final-page flag, so a first page that fits the advertised page size is sent instead of rejected, and a last page that fits only without the flag moves its last snapshot to another page.
- 418739d: Stop the Windows atomic rename retry from starting a new attempt after its retry budget is used up when the context check before the attempt returns late.
- b39e066: Stop a canceled snapshot export before it writes the end-of-archive blocks of the tar stream, and report the cancellation as the export error.
- 5bc3cd0: Reject an executable path or environment value that is not valid UTF-8 when `service print` or `service install` renders the systemd unit, instead of writing a unit whose value systemd reads back changed.
- 08b751b: Treat a read of `/proc/<pid>` that fails with "no such process" because the Firecracker process exits during the read as an ended process, so the verification of a VM that stops at that moment no longer reports an unreadable `/proc`.
- 879f13a: Reject a macOS disk image whose GPT headers do not name each other's sector, and keep the bytes of an unconfirmed old backup header location when a grown disk is fitted.
- a584a7b: Make Firecracker `Delete` and `Close` cancel and wait for an in-flight create before they stop the VM, so that a child that the launcher started but the create had not yet published is stopped and confirmed before the VM directory is removed.
- b312748: Close the Windows guest clock socket after a timeout, stop Hyper-V capability enumeration when the probe is canceled, and report Windows guest support only on compatible Hyper-V hosts so Arm64 hosts no longer advertise a Windows guest.
- 7cdc2c5: Recheck cancellation after the Windows image build logs its first boot, reject Windows image builds on Arm64 hosts during preflight, and protect Windows ISOs stored in the image recovery directory.
- 319214e: The control plane keeps the physical disk deduction of a `CREATING` base-image sandbox until a capability report lists the sandbox in the new `disk_setup_complete_sandbox_ids` field, which the agent captures before it measures the free disk. The first `CREATING` update, a full state report and a free-disk sample taken before the disk setup no longer release it, so overlapping creates cannot be admitted against the same free disk. A report without the field keeps the deduction.
- 2163889: Exit the guest helper service with status 0 after an accepted Windows service stop or shutdown, even when the helper fails while it stops.
- cd2022b: `ownsand-guest` on Windows now waits at most 5 seconds for the `taskkill /T /F` fallback that runs after a failed job cleanup of a timed-out exec. When the window ends, the helper stops the fallback, kills the direct child and publishes the terminal event with `timed_out` set, so a stalled `taskkill` no longer delays the end of the exec.
- df12f44: Remove the staging link of an expired file write on Linux and macOS guests even when the destination directory was renamed, and leave a replacement directory at the old path untouched.
- aa2cf41: `ownsand-guest` now removes the canonical write record when the directory sync of a first write intent fails, so the same write ID retries successfully after the sync recovers. If the record cannot be removed, a record-only cleanup entry stays registered and a later sweep removes the record. The caller still gets the original sync error.
- 11fdb82: `ownsand-guest` now returns promptly at shutdown when a client connected and sent no request: it closes such connections at once instead of waiting for the five-second grace. Open requests still get the full grace to finish. When the listener fails with an error other than a shutdown, `ownsand-guest` now closes its established connections before it returns the original accept error, so no request outlives the helper's cleanup.
- d63eb6c: The Linux `ownsand-guest` init process now ends its one-second helper restart delay at the deadline even when the kernel keeps reporting exited children or interrupted waits. Before, a continuous backlog of exited orphans could postpone the helper restart indefinitely. Init still reaps every exited child, also after the delay.
- 57654df: Bound the backing array of each kept exec output stream to twice its 8 MiB capacity. Large exec output no longer leaves an over-allocated buffer (about 19 MiB observed) in the device agent and the guest helper.
- c3f579b: Keep an interrupted write's acquisition record when inspecting its workspace fails inconclusively, such as a transient permission error, so a later sweep retries the cleanup. Retire the record when the workspace is gone, including a parent that became a regular file, or verifiably not the recorded private directory.
- 35a6817: Keep the socket path out of the warning that the guest helper logs when a temporary accept failure, such as running out of file descriptors, makes it retry. The warning still names the operation and the cause, and the helper still retries the accept.
- cbf51db: `ownsand-guest` on Windows now treats an unexpected failure to identify a process of a timed-out exec's tree (for example access denied) as an incomplete cleanup. The helper still ends the verified processes through the job object, never touches the unverified process, and then runs the `taskkill /T /F` fallback. A process that is confirmed gone stays no error.
- 003f644: Create missing state directory parents at the location that the operating system resolves when the state path contains `..` after a symlink, instead of a lexically cleaned sibling.
- 17d5042: `ownsand-guest` now flushes the state directory chain and the parent entries of `writes/` and `write-publications/` to stable storage on every start, before it admits the first write. A directory sync error fails the start, and a restart on the existing directories repeats the sync.
- 5e97ef8: Treat a Windows guest disk above the 64 TiB VHDX limit as a permanent placement failure and reject it on the Windows agent before any disk is copied or grown.
- 6eb40ab: Return the published terminal VM state from `State()` once the macOS VM exit is confirmed during stop cleanup.
- faa4730: Keep the nested kernel builder's success line off the standard output of `build-image.sh`, so a failure after the kernel step no longer follows a misleading `wrote` line. The full build prints one summary after publication, and the standalone `build-kernel.sh` output does not change.
- b6083d4: Stop and reap the root file system formatter when the Linux image build receives HUP, INT or TERM after Bash started the formatter but before the script saved its PID. The build now removes its scratch tree and staged image only after the formatter has ended, and it exits with 129, 130 or 143 without touching an existing image.
- 96edd43: Recheck the maximum TTL after the pause or resume record is saved, so that a deadline that passes during the save aborts the command and sends no new `PAUSED` or `RUNNING` update.
- 3b162ca: Reject a guest supervisor reply that is decoded after the startup or signal deadline, so a late reply that becomes ready together with the timer no longer counts as a timely answer.
- 39ebfac: Reject base image generations whose `image.json` is not a regular file, so metadata that links into another generation no longer counts as a complete image during staging, probes, recovery and base-image resolution.
- d6347f2: Make the release-manifest `verify` and `add-release` commands refuse a signature file larger than the 4096 bytes that the agent downloads.
- 2ac45b1: Make `service print` on Windows refuse to print commands when the source or launcher executable path holds two or more percent signs, because Command Prompt would expand them and the printed commands would run or register another program. `service install` is not affected.
- 796c7d7: Fail a Firecracker fallback disk copy, and remove its partial destination, when the source disk shrinks below its recorded size while it is copied.
- 49ffded: Report a Windows guest service argument that does not parse to the Application Event Log with a fixed message, and exit with code 2.
- faa4730: Make `build-kernel.sh` exit with status 1 when it cannot remove its staging directory after a complete publication, so a leftover stage is no longer reported as success. The published kernel files stay in place and an earlier nonzero status is kept.
- 1e09729: Report an `nft` start failure during the stale table clean-up and the table probe instead of counting it as an absent table.
- 10606e5: Synchronize the guest clock once after a successful recovery resume, so a sandbox that housekeeping or a failed move rollback resumes gets the current host time. A failed resume or a recovery pause makes no clock call, and a clock failure only logs a warning.
- 5f2bb17: Retire a guest write with "write staging file is gone" when its staging directory became a regular file, instead of keeping the write active with a file system error.
- 0806184: Retry the cleanup of a failed sandbox create on the next housekeeping tick when the VM has exited while its runtime delete failed, so the sandbox reaches FAILED with the create-failed reason without waiting for a TTL.
- 2ce71dd: Retry the staging file cleanup of a finished guest write on each sweep while its finish receipt is retained, instead of waiting until the receipt expires.
- 802ca0e: The base image probe now reports the image as deferred with the context error when its context ends during a failed lock or backup recovery, instead of reporting a missing image.
- 3670ed2: Release the Windows image build drive-letter mutex without the DiskPart shutdown wait when DiskPart fails to start or the context ends before it starts, and keep the full wait after a started process.
- 8602b1f: Stop the Windows console copy from dialing the COM1 pipe again once the VM stop or exit signal is closed.
- 15f8488: Stop a directory tree copy, such as a snapshot capture or restore, with the context error when its context ends after the last entry or while the copy restores directory modes, instead of reporting success or finishing the restore.
- 00191af: Withhold the stale `RUNNING` sandbox entry from a pause or resume fence while a confirmed snapshot pause waits for its record to be saved.

## 0.1.0

### Minor Changes

- 9548ac4: Build in the release public key, so the agent verifies signed update manifests without `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`.

### Patch Changes

- 6317c9a: Return `ABORTED` for a snapshot create that a delete canceled when it meets the cleanup entry of an unpublished create, and keep the entry for a later removal.
- af99342: Discard an imported snapshot when its agent channel closes before the publication check. A later import can retry the same snapshot.
- 07b73fc: Cancel pending duplicate snapshot creates when a delete removes a published copy or marks it for removal after the last reader releases it.
- 796ad45: A process-runtime sandbox restore that is canceled while it copies the snapshot disk now stops promptly, removes the partial sandbox directory and starts no guest helper. Before, the copy of a large snapshot ran to the end and the helper started although the restore was canceled.
- ee817db: Enforce the enrollment lock deadline for `ownsand-agent enroll` and `ownsand-agent reset`. Both commands report that the lock is busy if their wait ends before they can accept it. An expired enrollment leaves the identity untouched and sends no enrollment request. An expired reset preserves local state.
- 4989691: A failed Linux `OUTBOUND` network attach now always removes the DNS accept rules of its tap, also when a refresh that ran independently of the attach (the periodic policy poll or another attach) had already applied them and the attach's own refresh then failed. Before, those rules stayed in the packet filter ruleset until the next refresh. The rules of the other taps stay, and the attach still returns its original error.
- 738182f: A Linux sandbox create whose context is canceled or expires during a memory-state restore now fails with that context error and does not take the cold-boot fallback. Before, any restore error took the fallback, so the agent logged that it was booting the snapshot disk cold, and a failure to stop the restore process replaced the context error with a stop error. The create now stops the restore process, releases the registration and the VM directory (or keeps them when the process does not exit, as before) and starts no second Firecracker process. A snapshot-load error while the context is still active still stops the process and boots the snapshot disk cold.
- f9090d3: On Windows, fail the agent start when the Hyper-V runtime cannot list its compute systems. Before, a failed enumeration of the Host Compute Service (for example an access error) was logged and reported as an empty inventory, so startup reconciliation took the missing VMs for gone and could end the records of VMs that still ran, and a VM that outlived the agent process was left running. `Running` now returns the tracked VM IDs together with an error that wraps the cause, and the sandbox manager returns that error from startup reconciliation before it deletes a VM or changes a record, so the agent does not start until the inventory succeeds. A host without the Host Compute Service DLL, a successful enumeration and an empty enumeration keep their behavior.
- 994b1b1: The agent now keeps an idle-deadline report pending when it cannot persist the revision, so a later tick reports the moved deadline after storage recovers without new activity. An idle report that Tick collected for a sandbox that ended and was acknowledged in the meantime no longer recreates the dropped record file or publishes a new revision.
- 3a9ef01: The userspace network stack of an `OUTBOUND` sandbox on macOS and Windows now admits at most 256 concurrent guest TCP connections and 256 concurrent guest UDP flows per sandbox, as separate limits per transport. Before, one guest could open unlimited host sockets and goroutines in the shared agent process. A TCP connection beyond the limit gets a reset and a datagram of a new UDP flow beyond the limit is dropped, both before any host socket opens. The stack logs rejections as a structured warning at most once every 5 seconds per transport. A TCP connection whose one direction has ended now also ends after 30 seconds without data in the other direction, so a silent remote side cannot hold the connection forever.
- 416d0bc: Reject a Linux sandbox attach when a host interface that is not a sandbox tap has an address inside the reserved sandbox subnet `172.30.0.0/16`. The error names the interface, the address and the subnet, and the agent changes no host state. Before this change, the firewall rules made such a host address unreachable.
- fa50a2a: The agent drops relay stream opens from retired or canceled connections. This keeps those connections from using stream slots on live grants after the relay reconnects.
- e573ee9: The agent now measures relay connection receive inactivity with monotonic elapsed time. The receive timeout and the echo probe no longer change when the system wall clock steps forward or back: a forward step no longer drops a healthy relay connection, and a backward step no longer delays the detection of a lost one. Any received byte, also bytes of an incomplete frame, still restarts the interval. The timeouts keep their values.
- 68b35d4: The agent now reports the update state `REVOKED_PENDING_IDLE` with the target version as soon as the verified manifest revokes the running version, including while the artifact download is still pending, and not only after the download finishes. A failed installation on a revoked running version also keeps `REVOKED_PENDING_IDLE` with the failed target version, removes the downloaded artifact and returns the original install error, where before it reported `FAILED`. A running version that is not revoked keeps `DOWNLOADING` and `FAILED`, and a manifest with an invalid signature never starts the gate.
- 98c9f92: Report the caller's own cancellation or deadline when a signed URL request ends before the control plane sends the grant, instead of reporting that no grant arrived within a minute.
- 89810bb: Retry a failed terminal record write after sandbox cleanup. Report `DELETED` only after the agent saves it, and reuse the completed runtime cleanup on retry.
- ddd98d4: `ownsand-agent enroll` now serializes enrollment on one state directory across processes. It holds an exclusive lock on `enrollment.lock` in the state directory for the whole sequence: the identity read, the pending key write, the `Enroll` call and the completion write. A second `enroll` waits up to 45 seconds, then reuses the pending key the first left (so a retry after a lost response still sends the same key) or stops with `agent: this device is already enrolled` and leaves the completed identity unchanged. If the command cannot acquire the lock before the wait ends, it reports `the enrollment lock is busy for this state directory` and exits with code `1`. Different state directories do not wait for each other. Before deleting data in the state directory, `reset` takes the same lock. It preserves `enrollment.lock`.
- 9f40584: Record a sandbox as `PAUSED` when a macOS or Hyper-V snapshot paused it and could not resume it. The shared snapshot pause helper dropped the paused-source outcome, so the agent kept the record `RUNNING` and a later resume command returned success without reaching the paused VM. The helper now reports the paused source with the error, also when the capture failed first, so the agent publishes the paused state and one explicit resume reaches the runtime. Successful snapshots and sources that were already paused behave as before.
- 9f40584: Record a sandbox as `PAUSED` when a Firecracker snapshot paused it and could not resume it. A snapshot of a running sandbox pauses the VM for the capture; when Firecracker rejected the resume, the snapshot failed but the agent kept the record `RUNNING`, so a later resume command returned success without reaching the VM and the sandbox stayed frozen. The runtime now reports the paused source with the error, also when the capture failed first, and the agent publishes the paused state with a new revision, so one explicit resume reaches the runtime. A snapshot that fails for another reason, or whose resume succeeds, leaves the source state unchanged.
- 0547287: `ownsand-agent status` now reports a `status.json` that cannot be read or decoded as an error: it prints a diagnostic to standard error and exits with `1`, where before it printed `Connection: unknown (the agent has not run)` and exited with `0`. An absent `status.json` keeps the first-run message and exit code `0`.
- 3884f70: The agent now measures the idle time of a forwarded UDP flow with the monotonic clock. Before, the shared activity time was a wall-clock timestamp, so a forward or backward step of the system clock could close a live flow early or keep an idle flow open past its 90 second limit. A datagram in either direction still moves the shared deadline, and a flow without datagrams still closes after the idle time.
- 3fc7133: An agent whose running version is not a SemVer string (for example a custom build name) now processes a valid pinned update target. Before, the failed comparison counted as equal versions, so the agent reported `UP_TO_DATE` and never verified the manifest or installed the target. The agent now reaches manifest and artifact verification, then waits for idle (`PENDING_IDLE`) and installs the target once with one restart request. The agent reports `UP_TO_DATE` only when both versions parse and are equal, and writes the "installs a lower version" log line only when the comparison succeeds. An invalid target, an untrusted manifest signature and the server's default-version selection behave as before.
- 462925a: End a sandbox as DELETED with DELETED_BY_CALLER, and not as FAILED with LOST_ON_DEVICE, when its VM exits while a failed caller delete has left the record in DELETING and no deadline has passed.
- 86c4a6e: `ownsand-agent enroll` now ends the unary Enroll call after 30 seconds when the control plane accepts it and never answers, prints an enrollment timeout error and exits with code 1. An earlier caller deadline or cancellation still ends the call at once. The pending device key stays on disk, so a retry sends the same public key.
- 0324440: Bound the wait for the macOS guest supervisor's reply to a pause, resume or kill signal. A supervisor that stops answering no longer blocks the sandbox lifecycle call forever: the signal fails with a timeout, later signals fail fast without reading a stale reply, and the supervisor is torn down so that Delete can clean up the sandbox.
- 567d835: Bound the Firecracker version probe so an open output pipe cannot stall the capability check.
- 9530a3a: The OwnSand guest helper can now shut down within its read grace when a snapshot create or removal stalls. Once writes and write cleanup finish, a replacement helper can start and read the same ID without interference from late snapshot work. The fix requires a guest image with the updated helper.
- 01de16d: End the Hyper-V pause and resume wait at the deadline of the command context, so the undo of a failed record update no longer waits for the default HCS operation timeout.
- 59af755: Bound the Docker create, label lookup, remove, image inspect and version requests of the Linux image and kernel builders, so a Docker client that never answers cannot block `HUP`, `INT` or `TERM` handling. A stalled create is followed by removal of the container by its label; a stalled lookup or remove retains the build stage and reports that the container may remain.
- 479c45a: Bound the macOS console drain abort so a stalled console log write cannot hang a VM stop, and keep an abandoned drain from writing into a later attempt's log.
- 42a03a3: Limit the macOS image build's Data volume unmount to 30 seconds so whole-disk detach can proceed if unmount stalls. Preserve any earlier provisioning error.
- 1772f7d: Bound the macOS process runtime's wait for the guest supervisor's first reply. A canceled create or a stuck supervisor now returns an error promptly, and a background cleanup stops the supervisor and its helper.
- f148e4b: Bound the wait for `ps` output when the agent probes worker stop state or lists processes on macOS and Linux. A descendant that holds the output pipe can no longer block the probe past its timeout, and an incomplete probe reports an error.
- 5680f70: Limit the time of each update manifest, signature and artifact request. A stalled server no longer keeps an update command open until the channel ends.
- 6ae7099: Bound the Windows launcher wait for the payload to exit after it terminates the payload job. If the exit stays unconfirmed for 10 seconds, the launcher closes the job handle and returns an error, so the service no longer stays in the stop-pending state.
- 1796ca4: Allow a Windows service stop or shutdown to finish when Windows fails to terminate the agent payload job. Log the termination error and close the job to request cleanup.
- bf36834: Build Go binaries with Go 1.26.11 to include the latest Go 1.26 standard library security fixes.
- 5ff6a91: Cancel Firecracker host network setup when a sandbox create ends. Give cleanup its own time to remove any resources that setup already created.
- 3822ad3: Cancel stalled Linux network policy refresh commands during Firecracker shutdown so VM teardown can proceed.
- 684b91f: Stop disk preparation when a sandbox create is canceled on a macOS host. The agent skips the remaining preparation and checks for cancellation before it starts or resumes a Linux or macOS guest.
- 5a23b08: Cancel an unpublished snapshot capture when the maximum TTL of its sandbox expires, so the capture publishes no ready snapshot and teardown proceeds once the runtime call returns.
- 03b83a3: Cap the first reconnect delay at the configured maximum when the maximum is positive and below the minimum, so a reconnect delay never exceeds its maximum.
- af2ad86: Limit the file operation records held for each sandbox. Evict the oldest idle record at capacity, or return a retryable error when all records are open.
- 0bba076: Limit the Windows base-image build console log to its first 1 MiB across pipe reconnects. Continue draining console output after the log reaches the limit.
- 8d3e5b1: Keep the private stages of a canceled Linux image or kernel build removable by the caller under rootful Docker, remove the kernel download stage of the canceled build from the cache, and report the path of a stage that the wrapper cannot remove.
- e923fab: Clamp available disk space to the largest signed byte count so large volumes can still schedule sandboxes and admit creates and snapshot imports.
- 6055f3e: Report a local filesystem failure during a snapshot import as `RESOURCE_EXHAUSTED` (full disk) or `INTERNAL` instead of `DATA_LOSS`. Size and hash mismatches keep `DATA_LOSS`.
- 8380d7d: Clean up a macOS base-image disk when an interrupted attach reports its device and the host still associates that device with the staged image.
- effb314: Resolve implicit snapshot file parents through the same rooted path lookup used to open the file.
- 1f46619: Confirm that the macOS image build's first-boot VM stopped when starting it fails, and release the exit watcher after the confirmed stop.
- e3abe7e: Report a Hyper-V pause or resume whose wait timed out as an unconfirmed VM state. The runtime then reads the live state before its next pause, resume or snapshot, and a snapshot that ends this way marks its source state as uncertain.
- fc71e47: Wait for exec workers to stop before reporting an OwnSand process test sandbox paused. If confirmation fails, attempt to resume the helper and workers and keep the sandbox in the running state.
- a74865a: Confirm the Firecracker sandbox state when a pause or resume reply is lost. An unavailable state check returns a retryable error and the next pause or resume reaches Firecracker.
- 5c37e50: Continue startup when the agent cannot remove an abandoned snapshot transfer archive. The agent logs a warning and loads the readable published snapshots; the next start retries the removal.
- d102818: Make reset wait for enrollment in the same state directory before deleting local data. If the lock stays busy, reset reports an error so the operator can retry.
- 2e1b920: Copy Hyper-V disks when the state directory path is longer than the Windows path limit.
- 32bc2c8: Count the relay flush budget from the closure of the agent channel. A receive loop that is still in a synchronous step no longer delays the cancellation of an established relay connection.
- 8ff3261: Report the logical CPU count of every Windows processor group, so a host with more than 64 logical processors no longer under-reports its capacity.
- aa59d57: Create missing parent directories when a snapshot archive lists a symbolic link before its directory.
- c668b90: A `delete_snapshot` command that arrives after a `create_snapshot` command of the same snapshot ID, and before that create ended, now cancels the create on the same channel. The agent registers each `create_snapshot` in the order in which it receives the commands, so the delete is no longer lost when it runs before the create reaches the snapshot code or while the create waits for its sandbox's command lock. The create fails with `ABORTED` and captures nothing, or discards its capture, so the device keeps no local copy and reports no snapshot until a reconnect. Before, such a delete succeeded without effect and the create then published a ready copy of a snapshot that the control plane had deleted.
- c209d3b: Cancel running snapshot exports and wait for them to release their temporary archives before the device removal wipes local data. New exports are refused once the removal starts.
- cdcc2e0: Remove the record of each sandbox as soon as device removal deletes it, so that a restart after a partly failed removal does not delete it again.
- ffa5fe8: Close the agent channel at the heartbeat acknowledgement deadline with a watchdog timer instead of at the first heartbeat tick after it.
- cdc76d7: Fail a process runtime pause when the worker stop confirmation finishes after its deadline, even if the context timer has not yet published the cancellation, so the pause rolls back instead of publishing `PAUSED`.
- 9828e0a: Report an ambiguous case-insensitive Windows image edition name with the matching indices and names, and tell the operator to pass an index or an exact name.
- 67d3e14: Fail the Windows sandbox create when the compute system exits during the guest clock setup, even before the runtime watcher forwards the exit.
- 1c9a2f5: Make `service print` on Windows fail with an error, and print no registration commands, when the service environment cannot be encoded for `reg.exe`. `service install` writes the value directly and is not affected.
- c209d3b: Stop the exec retention sweep and exec admission from writing `execs.json` while the device removal wipes the state directory. A finished removal now leaves only the enrollment lock file.
- b8ab216: Wait for active image builds before deleting local agent state during device removal or reset. Reject new image builds while device removal is pending.
- bb4572c: Stop queued sandbox pause and resume commands from changing VM state after device removal starts.
- 3944d7a: Abort sandbox creation when device removal takes ownership before the sandbox reaches RUNNING. Device removal stops the sandbox and retries failed cleanup.
- 0fc562b: Prevent queued sandbox expiry and end retries from writing local state after device removal begins.
- 4a13ddf: Keep the removal record until the device key is deleted. A restart after a confirmed removal that failed or stopped during final cleanup finishes the cleanup without the control plane, and enrollment finishes or refuses it first.
- 034cf75: Let an orderly shutdown finish the bounded relay flush so queued session-end frames are delivered before the relay is canceled.
- dbb15ba: On Linux, flush the state directory and every ancestor before the first enrollment request, even when another process created the directories. If a required flush fails, keep the pending key for retry and leave the enrollment token unused.
- 27e3a63: On Linux, `ownsand-agent enroll` now flushes the pending device key and its directory entries (the state directory, and the parent of each directory that was created for it) to disk before it sends the `Enroll` call. Before, a power loss after the call could lose the key while the control plane had recorded its public key for the one-time token. If the flush fails, enrollment stops before the call and the token is not used. The identity file format and permissions are unchanged. Windows and macOS behave as before.
- 301c757: Flush the pending device key's directory entries before retrying enrollment on Linux.
- 4cd677e: Reject reparse points in the paths of Windows base image setup files.
- c5f82f7: The guest helper closes all write staging handles before releasing its state directory lock. A replacement helper in the same process can then remove expired upload files and their recovery records on Windows.
- 7f7745b: The guest helper now resolves a bare program name of an `Exec` request with the `PATH` of the request `env` when the request sets one. Before, it searched only the `PATH` of the helper process, so a program that the request `PATH` names failed with `PROGRAM_NOT_FOUND`. A request without `PATH`, and a program name with a path separator, keep the earlier lookup, and the helper does not change its own environment. On a Windows guest the `PATH` key is matched without regard to case and the search uses `PATHEXT`.
- 04422cf: The guest helper sends read keepalives and handles cancellation while it waits to remove an earlier snapshot for the same read ID.
- 54c39e3: Two guest helpers that start at the same time on one stale `unix://` socket file no longer both remove and bind it. Before, the second helper could delete the live socket file that the first helper had just bound, which left the first helper running but unreachable. Now the helpers take an advisory lock on the sidecar file `<path>.lock` around the probe, the removal and the bind, so exactly one helper binds. The other fails with the path-free in-use error and leaves the path of the winner. A helper that finds the lock held for 5 seconds fails with a path-free lock timeout error. The empty `<path>.lock` file stays next to the socket. `vsock://`, `hvsock://` and `tcp://` listeners and Linux abstract `unix://@name` addresses take no lock.

  This fix applies to filesystem `unix://` listeners on Linux, macOS, and Windows. The standard guest images use `vsock://` or `hvsock://`. For the `process` test runtime, replace the helper executable that the runtime launches. If you run the affected listener from a guest image, update the image separately from the host agent. For Linux, replace the configured `rootfs.ext4` with one built with the updated helper. For macOS and Windows, rebuild the base image on the corresponding host with `ownsand-agent image build` and pass the updated helper with `--guest-binary`. Supply the installation ISO with `--iso` for Windows. Create a new VM from the updated base image to use the fix.

- 42b1c3d: Keep the guest helper's first write record when startup cannot rename it. The helper can still expire the unfinished write and remove its staging file if the file identity matches. A later restart can retry the rename.
- 5462152: The guest helper no longer hangs when a file that a read snapshot is preparing is replaced by a FIFO between the check and the open on Linux and macOS guests. Before, the open of the FIFO blocked forever, so the snapshot never became ready and the helper never reclaimed its entry. The open now returns at once, and the read fails with `aborted` so that a retry of the `read_id` starts a new snapshot.
- cdcf447: The guest helper now recovers the first write record of a staged write when a crash left it as a temporary file. Before, a crash between the sync and the rename of the first record save left only `<hash>.json.tmp`, and the next start removed it. The staging file then stayed untracked and never expired, and a retry of the same write ID failed because the staging file already existed. The helper now renames a complete, valid temporary record to its canonical name when no canonical record exists, so the staging file is tracked and expires like any recovered write. A temporary file next to a canonical record, and any malformed, wrong-name or unsupported-version temporary file, is removed.
- b34209c: The guest helper reports file system errors when closing a read snapshot fails. After cleanup, the same read ID can prepare a fresh snapshot.
- 41e3602: The guest helper now keeps retrying the removal of an expired read snapshot that it failed to remove. Before, a failed removal was logged once and the snapshot file stayed on the guest disk until the next helper start. Now the helper keeps the snapshot as a pending removal, independent of its 30-minute memory of expired `read_id` values, and retries it in every 30-second sweep until it succeeds or the file is already gone. The `read_id` still fails with `read expired` in the meantime, and the helper logs one path-free warning for the failure, not one per retry. A new read with the same `read_id` after that memory ended first retries the pending removal and fails with `unavailable` while it still fails, so the retry cannot delete the new snapshot.
- adf294c: The guest helper no longer extends the lifetime of a staged write when a chunk fails. Before, a rejected chunk (for example, one that overlapped written bytes with other content) refreshed the live expiry time, so the helper kept the staging file longer than a restarted helper would. Both the live time and the recovery record now keep the time of the last accepted chunk.
- b6add25: Require the concurrent Windows status read test to observe a report published during the writes.
- 08c6fdc: When creating a sandbox on Hyper-V, the OwnSand agent attempts to stop a leftover compute system for that sandbox before removing its VM directory. If the agent cannot confirm the stop, it logs a warning and still attempts removal. A leftover VM that still holds its disk open can cause a sharing violation.
- 8383212: Stop a macOS image build promptly when its context ends during the restore image lookup or load. The build returns the context cause and never starts the installer.
- 446f1e8: Honor command cancellation before a native VM pause or resume on Hyper-V and Virtualization.framework.
- 64589b2: Stop dialing a macOS guest when the request is already canceled, and close a guest connection that completes after cancellation.
- 96ff7fd: Stop promoting a snapshot record when its command context ends, including during the Windows retry wait.
- b13b251: Start the guest helper under a restrictive umask such as `0200`. The helper now creates its missing state, read snapshot and write record directories with mode `0700` on Unix regardless of the process umask, so it can create its lock file and snapshot directories. Existing directories keep their mode.
- d9f3133: Install the guest helper license in the Linux, macOS and Windows base images that `ownsand-agent image build` and the Linux image scripts produce, so a guest image that contains the helper carries its license.
- 3f967f5: Give each Windows image build a separate Hyper-V VM and console pipe so concurrent builds in different state directories can finish independently.
- 81b75e3: Wait for peer teardowns that a channel loss or revocation started when the data plane closes, so shutdown no longer returns while a peer still drains.
- d766733: Stop in-flight Hyper-V sandbox creates before the agent closes the runtime or deletes a sandbox. A create that holds a compute system handle no longer outlives shutdown, and a canceled create starts no console worker.
- 702dad4: Keep canceled snapshot imports out of the state report after an agent restart, even when cleanup leaves partial files on disk.
- b9ea270: Keep OwnSand guest uploads responsive when another upload stalls during setup or cleanup. Recover private reservations left by interrupted setup. After a helper restart, retries of possibly published uploads preserve any later changes to the destination.
- ea43a1a: On Windows hosts, deleting a Hyper-V sandbox now removes its VM directory and registration only after the exit of the compute system is confirmed. A compute system that opens but whose exit event does not arrive within the stop timeout, or whose terminate call fails, is an unknown outcome: the delete returns an error and keeps the files, so the sandbox manager retries it. A failed create with an unconfirmed stop keeps the registration and directory in the same way. A system that is absent or stopped already still lets the delete finish.
- 544ee89: Keep the read marker of a read that was still open when the guest helper restarted, fail a read whose marker lookup errors, remove a marker whose publication failed, and keep read snapshots usable under a restrictive umask.
- 24fc4a5: On macOS, the process test runtime now sets the private guest helper socket directory to mode `0700` after it creates the directory. Before, an agent umask such as `0277` or `0177` removed the owner's access, and the guest helper could not create or reach its socket.
- 6d2c580: Return the build context error, together with its cause when it differs, when a macOS image provisioning command is interrupted, so callers can match cancellation and deadline errors with `errors.Is`.
- 839723d: Keep `LOST_ON_DEVICE` when retrying cleanup of a paused sandbox after its VM exits. The maximum TTL still takes precedence if it expires before the retry.
- 41cb762: Keep the bounded peer drain wait of a revoked session off the control receive loop so heartbeat acknowledgements and other commands keep flowing.
- 9a30659: Keep a state directory flag that walks `..` after a symlink pointing at the same directory in the service definition of `service print` and `service install` on Linux and macOS.
- 169ca1d: Keep snapshot upload and download redirects on the signed storage origin. Omit the referrer and reject redirects that change the upload method.
- 84318c4: Keep the holes of a sparse sandbox disk image sparse when a disk copy cannot use a reflink, and test that a canceled chunked copy removes its partial file.
- eba0edd: Keep unfinished sandbox cleanup retryable when the macOS agent runs without cgo. The fallback runtime no longer reports a delete as complete while the runtime files of the sandbox remain on disk.
- 53e0e45: On Windows guests, a command whose direct child already ended before its timeout keeps its exit code and is no longer reported as timed out, even when the timeout fires before the helper has reaped the child. The fix requires a guest image with the updated helper.
- 43a5e00: Keep Windows agent status readable while the agent replaces the report.
- 39e061e: Limit the peer-to-peer data path of the agent to 256 sessions and 64 open request streams per session. An offer beyond the session limit gets a `resource_exhausted` answer without an SDP, so the SDK with the automatic transport uses the relay, and a request on a new stream beyond the stream limit gets one `resource_exhausted` error frame while the session stays open.
- 37cd6d5: Skip Windows hosts for Linux sandboxes with a disk above 2040 GiB and reject such a disk in the Hyper-V runtime before it allocates a disk.
- 0973d6f: Reject release executables larger than the 512 MiB update download limit before adding them to the release manifest.
- 1351979: Stop the exec workers of a Linux process-runtime sandbox when the agent exits abruptly, including after SIGKILL.
- 870123b: Log the console log cap event once per file when a restore falls back to a cold boot or the console pipe is re-dialed.
- 906400b: Keep the macOS base image stable while a sandbox create validates and copies its files. A rebuild can stage a new image during a create and publishes it after the create finishes source preparation.
- 20ffee6: Keep macOS base image staging when disk detach is unconfirmed. Check for attached disks and active mounts before removing stale staging.
- ef33f50: Apply macOS base-image CPU and memory minimums only when creating a sandbox from that image. Snapshot restores use the snapshot's hardware model and native VM configuration checks.
- 5dba638: Report a used-up disk quota (`EDQUOT`) of a file operation on a Linux or macOS guest as `RESOURCE_EXHAUSTED` with a path-free message, instead of `INTERNAL`.
- 78df9ef: Migrate a saved legacy API origin that writes the HTTPS port with leading zeros, such as `:0443`, to the relay host. The saved URL stays unchanged.
- 326eb5d: Observe the Windows build VM exit during setup. A disconnected HCS handle no longer leaves the image build waiting for the guest helper until its deadline once HCS confirms the VM stopped.
- 9d0afdb: Reject stale or conflicting signed release manifests and retain the last accepted manifest sequence across agent restarts.
- cb8cee5: A snapshot import whose command context already ended before it took the per-snapshot lock now ends with `ABORTED` even when the lock is free. Before, the lock and the ended context were both ready, the lock could win, and the import could return a ready copy or continue to the download. The aborted import gives the lock back and leaves no lock entry or content behind.
- 5f9b7ac: Abort snapshot creation before preparing its directory or calling the runtime when deletion wins before capture starts.
- 1f4c6d4: Abort pending pause and resume commands when the sandbox expires before the agent records the new state.
- db40fb7: Count each Hyper-V sandbox at its rounded memory size when checking whether a new sandbox fits within the device limit.
- d06fe46: Report the console log cap only when an open, healthy log discards output because of the cap.
- 183a333: A peer session now ends as idle only when no request is open and no frame arrived for the idle time at the moment the session ends. Before, the agent checked the idle condition, released its lock and ended the session in a second step, so a request that arrived in between was cut off with an `IDLE` session end. Activity before the transition now keeps the session open, and a request that arrives after the transition cannot register or reach the dispatcher.
- 07079cd: Preserve the failing RPC step and the control plane's deadline error when a shorter caller deadline controls an authentication or removal confirmation attempt.
- f640d4b: The relay now counts the received bytes of a response for the connection that issued the request. Before, a read of a retired response that completed after the replacement connection was installed refreshed the replacement's receive clock, which delayed its receive timeout and echo probe. Partial frames of the active response still refresh its own clock, and the timeout thresholds and bounded teardown are unchanged.
- d639926: Use one deadline to confirm that the guest helper has stopped before Pause or Delete lists workers in the process runtime. Cancel a process probe that reaches the deadline and reject late stop results.
- 8a33d9a: Apply the macOS VM stop timeout to the stop request and the wait for termination. Cleanup retries share an outstanding stop request and keep the VM disk until termination is confirmed.
- 43c77ef: Remove revocation tombstones from storage as soon as the agent consumes them. The agent retains at most 1,024 tombstones, including when offers arrive out of order.
- 1e3aa41: Bound the Virtualization.framework snapshot resume-state wait. A stopped or failed VM releases the source command lock so the agent can reconcile its exit.
- 7aaebcd: The Windows image build VM now ends the closer goroutine of each COM1 console connection when that connection ends. Before, every redial of the console pipe while the build VM ran left one goroutine behind until the build ended. The build VM now uses the same console copy loop as the sandbox runtime.
- e75debc: The agent now counts a sandbox in `DELETING` state as busy until its VM stop is confirmed. Before, a pending or failed stop could leave a live VM while a staged update installed and restarted the agent. A stop that the runtime confirmed, and the retry of a failed stop, behave as before.
- 74fac3c: Hyper-V sandbox creation now stops when a delete or TTL expiry cancels disk preparation for a Linux or Windows guest. The agent cancels disk copies, waits for any resize in progress to return, and removes the sandbox directory before starting a VM. A control channel disconnect still allows creation to finish.
- 0cdd517: Preserve the installed macOS base image when the build is canceled before publication.
- c925be5: Stop in-progress process and Virtualization.framework snapshot copies when the agent channel closes. The agent removes unfinished snapshots and resumes any VM it paused for capture. A native copy or memory save without an interrupt API can finish before the agent cleans up.
- f897574: Discard a verified agent update if its command channel closes before the update reaches the installation queue.
- 0465e97: Stop a restored Linux or macOS VM when its create request ends during the guest clock update.
- e5c83a5: Limit each sandbox to 32 held execs. At capacity, a new exec evicts the oldest ended result or returns a retryable capacity error if all held execs are running.
- c9298a5: Stop the agent channel loop before it starts a reconnect attempt when shutdown or device removal is already observable, so shutdown no longer waits for one more state read.
- 9de71c0: Start relay cancellation when signaling disconnects and let signaling reconnect while peers finish sending buffered data.
- defd448: On macOS, reject a Linux sandbox create if a base image rebuild causes the copied disk to exceed the requested capacity. The agent removes the sandbox directory and reports a failed precondition before starting the VM.
- f8022fb: Remove abandoned update downloads and partial files when the agent starts. If cleanup fails, log the error and continue startup.
- c3cdd4c: Close the original macOS sandbox network socket descriptor as soon as network device configuration returns.
- 0aa0003: Close pending outbound TCP sockets when an OwnSand sandbox stops on macOS or Windows, even if the guest handshake is still waiting.
- 776ca77: Close relay HTTP response bodies when their requests end so unread data can release HTTP/2 flow-control credit on the shared connection. Response cleanup runs independently of reconnect.
- 19147f6: Release the temporary guest clock connection after a Firecracker or Virtualization.framework memory-state restore, even when the clock update fails.
- 8fc47ec: Closing a sandbox's DNS forwarder now ends its in-flight UDP queries at once. Before, a UDP query whose resolver stayed silent held `Close` for the rest of its 5-second upstream deadline, because the upstream socket and its dial did not follow the forwarder. Now the dial and the wait for an answer end when the forwarder closes, a socket that a dial returns during the close is closed, and `Close` returns after every admitted UDP query has released its slot. A running forwarder keeps the 5-second dial timeout and the 5-second exchange deadline, and the TCP behavior and the UDP admission limit do not change.
- ea4d317: Agent shutdown now waits for every exec that it already admitted and refuses an exec that arrives after shutdown started with `unavailable`. Before, `Close` could return while a request handler had admitted an exec but not yet registered its forwarding worker, so that worker started after shutdown and was not waited for.
- 973584e: Compare the aggregate vCPU caps from the placement command and current device configuration so eligible sandboxes can start after a limit change.
- 87a3c24: Confirm Hyper-V VM exit before deleting sandbox files or publishing a Windows base image. If the Host Compute Service disconnects, the agent checks the VM's status through a fresh query. Closing the original handle releases its watcher and preserves sandbox files when exit remains unconfirmed.
- ab4d006: Retry process sandbox state changes after a failed pause or resume rollback, even when the request matches the last confirmed state.
- 96f90e9: After a Firecracker snapshot cannot confirm the source VM's state, the agent rejects new captures until pause or resume confirms the state.
- e20da7b: Fix process runtime snapshot capture and restore when the agent umask masks owner write or search permission. New copy directories get temporary owner access so the agent can fill them or remove a partial copy. Completed copies preserve the source permissions.
- ec3f413: Wait for sandbox cleanup to finish before installing an agent update, even if the control plane has acknowledged a failed create.
- 2c6b631: The process test runtime now removes the files of a sandbox that it does not track. After an agent restart, the start-up cleanup and `Delete` removed no directory of a lost process-runtime sandbox, so `vms/<sandbox ID>` (`root` and `guest-state`) stayed on the device while the record ended as deleted or lost. The runtime also records the socket directory that macOS keeps outside the sandbox directory, removes it with the sandbox, and removes a sandbox whose helper exited when the runtime closes.
- 1c931c7: `ownsand-agent image build` for Windows now detaches the ISO that it attached when it cannot read the drive letter of the ISO, for example after a `Get-Volume` failure, a canceled build or a malformed result; before, the ISO stayed attached. It also reads the attach state again after a failed `Mount-DiskImage`, runs the cleanup on a fresh bounded context, reports a failed cleanup together with the primary error, leaves an ISO that was attached before the build attached, and runs builds of the same ISO file one after another.
- 98504b5: Allow macOS image build recovery when an attached image has a case-equivalent path and the filesystem confirms it is a separate file.
- cf4360c: Drop every IPv6 packet that a sandbox tap sends into the forward chain of the Linux network policy. Guests get no IPv6 address, but the forward chain only dropped IPv6 packets to the blocked6 prefixes, so a guest that spoofed an IPv6 source could reach any other IPv6 destination through the host. The new rule `iifname "osb-*" meta nfproto ipv6 drop` follows the per-tap IPv4 source guards and precedes the blocked-set drops; the input chain (IPv6 neighbor and router discovery), the IPv4 rules and masquerade are unchanged.
- cf4360c: Drop packets to the guest subnet `172.30.0.0/16` that arrive on an interface other than a sandbox tap or `lo` in the input chain of the Linux network policy. The DNS forwarder listens on the gateway addresses without binding to a device, so a LAN peer that routed the guest subnet through the host could query it. The new rule `iifname != "lo" iifname != "osb-*" ip daddr 172.30.0.0/16 drop` follows the per-tap accepts and precedes the final `iifname "osb-*" drop`; guest DNS and host-local queries on `lo` are unchanged.
- 219b691: A duplicate snapshot create now reads the existing snapshot while it holds the manager lock, so a delete that marks the snapshot at the same time no longer causes a data race. The create returns the ready snapshot when it runs before the delete mark, and FAILED_PRECONDITION after it.
- 1f5e14c: Keep control-plane redirects for Agent and Relay requests on the configured origin.
- ad478d8: End a sandbox with `MAX_TTL_EXPIRED` if its maximum deadline passes before startup completes. Skip VM creation if the deadline has already passed.
- 68e5aff: An exec whose first connection to the guest helper fails before any request is sent now sends its start request again on the next connection and runs the command once. Before, the agent attached to an exec that the helper had never seen and ended the exec with the failure "exec is unknown or its result is no longer kept". After any other failure of the first request (an error after a successful send, a lost response, a restarted helper), the agent still only attaches, so a command that may have run never starts again.
- 057295f: A snapshot export now returns the context error when the context is cancelled while it reads the response of a part upload or after the final part. Before, the export dropped the read error and returned success for a cancelled upload.
- 84111d2: Reject new sandbox starts once device removal closes admission. Removal accounts for sandboxes that registered before that point.
- 30bfe9a: Reject sandbox delete commands during device removal and wait for admitted teardown before wiping local state.
- 250f76f: The device removal now fences snapshot imports. A snapshot import that is still running when the clean-up starts either publishes before the clean-up boundary, and the clean-up deletes it, or is refused and removes its partial content, so no import creates snapshot metadata or a snapshot directory after the clean-up. A snapshot import that starts after the removal began is refused with `FAILED_PRECONDITION`.
- 7922a62: Stop fresh snapshot captures when their command context ends or device removal starts. If a delete was accepted during a capture that fails, return `ABORTED` and retain any failed cleanup for a later delete retry.
- 6ba591f: Reject directory destinations when fetching the Firecracker guest kernel. If a directory appears before publication, the fetch fails, names the output path and cleans up staging without changing the directory or its contents.
- ce7aabe: `fetch-kernel.sh` now downloads the Firecracker guest kernel into a unique staging directory named `<output>.download.XXXXXX` beside the output. The staged file has the same basename as the output. For example, for `images/linux/vmlinux`, the staged file is `images/linux/vmlinux.download.XXXXXX/vmlinux`, with a generated suffix in place of `XXXXXX`. The previous shared staging path, `<output>.download`, let overlapping fetches verify or publish each other's bytes.

  The script verifies the pinned SHA-256 before replacing the output. A failed download or checksum mismatch leaves any existing output unchanged. The script removes the staging directory on exit, including after `INT` or `TERM`. The published kernel has mode `0644`.

- f3de438: Grant each Hyper-V VM access to its own writable disk. Remove legacy shared write access and clear VM access entries before publishing Windows base images.
- d255465: Reject guest readiness replies that arrive after the caller cancels or reaches its deadline.
- cc7a6e3: Keep the guest helper's state directory locked until admitted file writes and write sweeps finish during shutdown. A replacement helper can open the directory once those operations finish.
- 78000b8: Keep a verified update pending until snapshot export cleanup finishes.
- b001ea2: Stop the restore attempt when a sandbox create is canceled during memory restore on a macOS host. The agent returns the create context error and skips disk fallback for both Linux and macOS guests.
- 5ba689f: Reject a canceled offer when ICE candidate gathering completes and release its session slot.
- 741fe53: `ownsand-agent image build` now holds an exclusive lock on the image destination (`images/<os>.build.lock`), so a second build of the same guest OS fails at once with `build in progress for <os> image` instead of deleting the staging directory of the first build. The operating system releases the lock when the first build ends, also when it is killed.
- ec66442: An `ownsand-agent image build` that ends between the two renames of its install no longer loses the previous base image. The agent at start, the macOS and Windows capability checks and base-image boots restore `images/<os>.old` when `images/<os>` is missing or incomplete, a valid `images/<os>` wins over a leftover backup, an unfinished `images/<os>.build` is never used, and the next install keeps the backup until the new image is in place.
- 090cf80: Keep the reservation-based idle deadline (create time plus idle TTL) in the first RUNNING report of a sandbox whose VM start was delayed, instead of restarting the idle clock at publication.
- 6c71f75: Allow OwnSand devices with large retained snapshot inventories to reconnect. The control plane assembles the complete report before it reconciles inventory or makes the device eligible for placement. Deploy the control plane before the agent.
- d989609: Prevent a crash during sandbox shutdown by waiting for network tunnels to stop delivering Ethernet frames before removing the network interface.
- f2c2e6e: The macOS image build now stops a failed first-boot VM within a 10 second bound and reports the stop failure together with the original error. Before, the cleanup waited without a limit for the stop notification and dropped the stop error. When the VM may still run, the build keeps the staged build directory instead of deleting a disk that the VM may still use.
- a9203c5: The `release-manifest` tool now replaces its `add-release` manifest and `sign` signature output atomically. It writes a temporary file in the output directory, syncs it and renames it over the target, and removes the temporary file when a step fails. Before, a failed write (for example a full disk) could truncate an existing manifest or signature in place. A failed run now leaves the previous file with its old bytes; new files and replacements still work.
- 72345e7: `fetch-kernel-source.sh` now fails with a non-zero status that names the path when the archive path `linux-<version>.tar.xz` in the kernel cache is a directory. Before, it moved the downloaded archive into that directory under a temporary name, left it there and reported success. The directory and its contents stay unchanged and no temporary download is left.
- 7c03ed3: The launchd plist that `ownsand-agent service install` and `service print` write now keeps a carriage return in the executable path and in environment names and values: it is written as `&#13;`, so launchd reads back the original text instead of a line feed. Text that XML 1.0 cannot represent (a control character other than tab, line feed and carriage return, U+FFFE, U+FFFF or invalid UTF-8) is now an error before any file is written, so an existing plist stays untouched, and `service print` reports the same error.
- 2220dcf: End a lost VM whose first end failed as `FAILED` with `LOST_ON_DEVICE` at a later tick or restart, not as `DELETED`.
- e1894be: Reject symbolic links in installed macOS base image storage and restore a complete backup when available.
- 6eafec3: The relay keepalive of the agent now counts the 30-second interval on the monotonic clock. Before, it compared wall-clock times, so a clock step could delay the keepalive until the 90-second receive timeout of the control plane closed the connection, or send keepalives too early. A successful send still resets the interval, and a full outbound queue still skips the keepalive without waiting.
- eabfc0c: Grow a Firecracker sandbox disk by extending the image file only and stop running e2fsck and resize2fs on a guest-controlled disk image on the host; the guest helper grows the root file system online at boot.
- b84b11a: Retry failed helper status probes before Pause or Delete lists workers in the process test runtime. If the probes keep failing, Pause rolls back and Delete keeps the sandbox tracked for retry.
- 673a7e0: Omit filesystem paths from the warning when the Windows guest helper starts with an old read snapshot directory it cannot remove. The warning still includes the operating system's reason.
- 8eca479: Keep an OwnSand relay stream's terminal frame last. A caller close or error now stops pending output and acceptance notices from entering the queue. If the agent needs to end a stream and the queue is full, it closes the relay connection so blocked sends can return.
- 44eaecc: Fail a sandbox pause when the process runtime helper exited during the pause, instead of publishing `PAUSED`.
- 2fcdb43: Send `started` before `paused` when attaching to an exec that the agent has admitted and the guest has yet to start. The first response omits the start time. Later attachments replay the guest timestamp once it is available.
- f22c208: Report cancellation or a deadline when a macOS image build interrupts disk attach. Keep the host tool and detach error details.
- 651d013: Mount host directories into the Linux image and kernel build containers with `--mount type=bind`, so a host path that contains a colon stays literal.
- 198ea2b: Preserve the failed-create reason when the agent restarts with a saved cleanup marker. Retry cleanup on subsequent ticks if startup cleanup fails.
- 4b5f2c4: Preserve guest connection errors and RPC status when a provisioning or disk flush command encounters EOF while sending its request.
- f87de65: Preserve filesystem traversal through symlinks in the configured process runtime guest helper path.
- e80c047: Preserve the configured control plane redirect policy on relay connections.
- 7192cfa: OwnSand keeps a revoked device out of sandbox placement while its agent retries an update. The agent reports the retry target and keeps rejecting new sandbox creates until a verified release manifest clears the revocation.
- 30734f3: Keep the recovery update when a policy pins the agent to its revoked running version.
- 0878f31: Keep the correct routing table when a Linux interface name matches a route keyword. Preserve outbound sandbox connectivity when two complementary routes form the default route.
- 8cf7250: Preserve spaces in the state directory path configured through `OWNSAND_AGENT_STATE_DIR` so an OwnSand service can find existing enrollment data in a directory whose name ends in a space.
- 4470941: Preserve the signaling channel loss reason when a peer-to-peer offer is interrupted during ICE candidate gathering.
- 5fd0748: Preserve cancellation and deadline errors alongside host-tool diagnostics during Windows image builds.
- 076d97f: Read the Linux process table directly when pausing a sandbox in the process test runtime. Include the last unconfirmed worker in timeout diagnostics.
- a078b35: The process test runtime now waits until the guest helper is observed stopped before it enumerates the exec workers on pause and delete. A helper that does not stop in time makes pause roll back and delete return an error, so a worker that the helper starts after the enumeration is no longer left running or orphaned.
- 22fe542: `ownsand-agent status` keeps showing readable device information when a local inventory is missing, damaged or unreadable. It reports the affected inventory as unavailable and leaves local state and permissions intact.
- 3e7cfc7: Fix OwnSand guest file reads on Linux when a sysfs attribute reports a different size from the bytes it returns. The guest streams the copied bytes and uses their count as the snapshot size for initial and resumed reads.
- 3c5bfd4: Require the authorizing release manifest to be current when the agent stages an update and when it starts installation.
- ff42a3c: Classify each live sandbox at startup with the time after its own cleanup, so a TTL that passes during an earlier cleanup ends the sandbox with its TTL reason and not LOST_ON_DEVICE.
- f897e7f: Let the VM exit watcher report the terminal state if a Firecracker VM exits before snapshot resume can be confirmed.
- 0ff5830: Reset reconnect back-off only after an established agent channel stays open for more than one minute.
- b28dbd6: Recover unfinished guest uploads when the helper restarts before it accepts the first chunk. After expiry, the helper removes staging files whose ownership it can verify and preserves the destination.
- 2c79d8d: Report changes to available base images and hypervisor checks on the next heartbeat.
- 2c304a4: Reject queries and fragments in control plane URLs before enrollment writes an identity or the agent starts its runtime.
- c99f513: Reject snapshot exports whose source is a file.
- 1e29bba: `ownsand-agent image build` reports the first unexpected positional argument and exits with code `2` before starting a build.
- 25cbe59: Reject an absent answer that arrives after the Windows setup cleanup deadline, an earlier build deadline or a build cancellation. The cleanup now fails with `ErrSetupCleanup` and names the phase and path.
- 1bd600f: Fail macOS base image builds when the first-boot VM reports an error during shutdown. A failed shutdown preserves any previously installed image.
- d279285: Report an identity file containing JSON `null` as a read error. The agent exits with code 1 when it reads this file during startup, status, or enrollment.
- fc4dc0f: `ownsand-agent status` now reports a read error and exits with code 1 when the status file contains JSON `null`. The command still prints both inventory counts.
- add3d7e: Reject out-of-range control plane URL ports before enrollment or runtime startup.
- 7451202: The `release-manifest` tool now rejects a release version whose component is too large for the agent's version parser, for example `9223372036854775808.0.0`. `add-release` refuses it before it writes any output, including for the first release, and manifest validation refuses it too. Before, only the spelling was checked, so such a version passed the tool and then failed every version comparison. Canonical `MAJOR.MINOR.PATCH` versions still work, and prefixes, pre-release suffixes and leading zeros stay invalid.
- 2159efe: Reject unexpected arguments to `ownsand-agent reset` before starting host cleanup or deleting local state.
- bd24030: A Windows sandbox create whose disk size is below the virtual size of the disk it starts from (the base image disk, or the snapshot disk) now fails as a failed precondition before the VM starts, names the requested and the required size in GiB and removes the VM directory. Before, the agent ignored the smaller request and booted the guest with the larger disk.
- 210e404: Reject unsupported image builds before opening agent state or taking an image build lock.
- a3a1e92: Cancel a stalled relay connection when its outbound queue cannot accept a new stream's initial window. The agent releases the connection's streams and reconnects while a live grant remains.
- 9d5ce23: Bound the shutdown of a relay connection after its agent channel was lost to 5 seconds, also when the writer is blocked behind a queued marker or the request close stalls, so a live grant of the new channel gets a new relay connection.
- e8866d3: Keep reading relay stream frames when outbound backpressure delays a keepalive echo reply.
- 9d5ce23: Keep a relay grant that admitted no stream, or whose last stream ended before its expiry, until its expiry plus the 30-second admission tolerance, so a first request that the control plane still admits no longer meets a released grant.
- 73c0d04: Enroll new devices with the relay host `https://ownsand-relay.api.delino.io`, and connect devices that recorded the earlier API host `https://ownsand.api.delino.io` to the relay host, so that the agent channel and the relay connection do not pass through an HTTP proxy.
- 9d5ce23: Restart the relay reconnect back-off at its 200-millisecond first step after a relay connection that was open for at least 60 seconds ended, so earlier failures do not delay the next dial by the maximum back-off.
- 87256f2: Release each guest exec stream after its forwarding attempt ends. Long-running commands can reconnect without retaining completed streams.
- 8e4ba6a: Release packet references after the userspace network stack handles new UDP flows. This avoids retaining packets after the agent accepts or drops the first datagram.
- 2031804: A device removal now keeps a sandbox whose runtime deletion failed. Before, the clean-up forgot every sandbox and wiped the sandbox records and VM files even when the runtime failed to delete a VM, so the retry found nothing to delete and could leave that VM running. Now the clean-up wipes the local data only after every runtime deletion succeeded, and the retry deletes the failed sandbox again before the agent confirms the removal.
- 56bca12: Stop queued updates when authenticated device removal begins. Wait for any active installation to finish before deleting local data, and suppress its restart during removal.
- 4df411e: Remove the staged executable after a failed update install when the previous executable is intact or restored.
- fa9c208: Renew the sandbox idle deadline before publishing an exec's final result. This prevents the previous idle deadline from expiring the sandbox as the exec finishes.
- 4c24678: Keep the agent state directories readable and writable by the service account on Linux and macOS when the process umask masks owner access. Repair the required directories when the agent opens an existing store.
- 00ca251: Report snapshot import cancellations as `CANCELED` and expired deadlines as `DEADLINE_EXCEEDED` in command results and logs.
- 963bd40: Report interface address read failures during network policy refresh and keep the last successfully applied policy.
- b08810d: Send an idle notice before closing a peer session so that the next SDK operation can open a fresh peer session.
- 40ccb63: Preserve a received sandbox create when the agent reconnects before it registers the sandbox.
- 78a915d: `ownsand-agent version` and `ownsand-agent service print` now report stdout write errors on stderr and exit with status 1.
- 8944046: Report the `shutdown.exe` exit code when it fails during a Windows image build. The build stops and cleans up the VM.
- c8e2170: Report macOS virtualization support only when the signed entitlement is Boolean true. Release signing checks the same value before submitting the binary for notarization.
- 74f0627: `ownsand-agent image build` now rejects a guest helper that has the right CPU but is not an executable, before it provisions the image. A macOS helper must be a Mach-O file of type `MH_EXECUTE` (an arm64 relocatable object or dynamic library is refused). A Windows helper must be an amd64 PE image with the executable flag and an optional header and without the DLL flag (a COFF object file or a DLL is refused). Valid executables built with `go build` for `GOOS=darwin GOARCH=arm64` and `GOOS=windows GOARCH=amd64` are still accepted, and wrong-architecture helpers are still refused.
- af4ac47: The agent now resends the unacknowledged terminal update of an ended sandbox every 10 seconds until the control plane acknowledges it. Before, the update of a sandbox that ended by a delete command, a TTL expiry or a lost VM was sent once and then skipped until the next channel reconnect or agent restart. A sandbox whose end is still running is still not resent as ended.
- af7ab38: An `import_snapshot` command now reserves the device against the update installation before it removes a stale copy that a delete marked. During an installation, an import of such a copy fails with `unavailable` and leaves the copy, its directory and its manager entry untouched. Before, the removal ran first and only the later transfer check refused the import. An import that reserved first now holds the installation back through the removal and the import.
- ea0cf6c: `ownsand-agent reset --yes` now deletes the local data of a damaged state directory. It no longer creates the runtime subdirectories first, so a regular file where `images` belongs no longer makes it exit with `1` before it deletes anything: it removes `identity.json` and every other entry and exits with `0`. A failure to delete one entry still does not stop the others and makes the reset exit with `1`. An absent state directory counts as empty: `reset` does not create it, still runs the host clean-up and exits with `0`. A state directory path that is not a directory, or that cannot be read, is an error. The local data is still deleted when the Firecracker host clean-up fails, and `reset` without `--yes` still changes nothing.
- eeefa2c: `build-kernel.sh` now mounts the kernel source cache by its absolute host path. Before, a relative `OWNSAND_KERNEL_CACHE` without a slash, such as `kernel-cache`, reached Docker unchanged and was read as the name of a Docker named volume, so archives in the host directory were not visible and the archive was downloaded again. The script now creates the directory under the working directory of the caller and resolves it with `cd` and `pwd -P`, which prints the physical path with symbolic links resolved (for example `/private/var` for `/var` on macOS). A cache path that cannot become a directory, for example a regular file, stops the script with a non-zero status before Docker runs. The default `$HOME/.cache/ownsand-kernel`, an absolute override and a path with a space keep mounting their own host directory as one argument.
- 0585417: Apply the last tar header’s permissions when multiple paths resolve to the same snapshot directory.
- c8829ef: Fix Firecracker sandbox creation when the create context ends during the guest clock update after a memory restore. The agent returns the context error and runs failed-create cleanup without starting a replacement VM.
- f91ff1e: Restore directory permissions on Unix from the last matching snapshot archive header, including when equivalent names use different separators or dot components.
- bbc30c1: Keep refusing new sandbox creates after an agent restarts on a version that a signed manifest revoked. The agent continues to report the verified recovery target while it retries the manifest fetch.
- 3748c74: On Windows, the agent now restricts its state directory to `NT AUTHORITY\SYSTEM` and `BUILTIN\Administrators` with a protected ACL that its content inherits, so other local accounts can no longer read the device key. Before, only the POSIX mode was set, which Windows ignores, and the directory kept the default `%ProgramData%` permissions. An existing state directory gets the same ACL at the next start, and the agent refuses a state directory that another account owns.
- 12910f7: Keep the macOS process runtime's socket directory record when cleanup after a canceled restore or failed helper launch cannot remove the socket directory. The agent can then retry cleanup.
- d78e5ba: Retry failed removal of abandoned update downloads while the agent runs.
- d0ef170: Retry a transient release artifact download failure once while the update command is current.
- b6ac1ff: Retry saving and reporting a sandbox startup failure when local storage recovers. The agent then retries cleanup of any retained VM and files.
- 35b2b49: Keep failed or canceled snapshot captures unavailable and retry their cleanup when a later delete arrives.
- a21acee: Retry saving pause and resume records after local storage recovers, including after the control plane acknowledges the update.
- 16f543a: Retry the running record of a create after the VM started, and end the sandbox as create-failed instead of leaving a running VM behind when the record cannot be written.
- ad87a96: Resume failed sandbox cleanup after an agent restart. Retry failed stops of VMs found at startup and wait for cleanup before confirming device removal.
- 0fee255: Keep OwnSand agent startup available when an unpublished snapshot directory cannot be removed. Retry removal at the next startup.
- 48abc65: Report update withdrawal cleanup errors and retry removal on a later eligible withdrawal. The withdrawn update cannot install, even if its file remains on disk.
- c6701a2: Return an aborted result when a newer command or device removal interrupts an agent update before it records its early result.
- 27ccd4d: Report a delete of an unknown sandbox as successful only after the delete marker is saved.
- 9965166: Keep a new sandbox in `CREATING` until the agent saves its `RUNNING` state.
- cf4360c: Scope the DHCPv4, DHCPv6 and IPv6 neighbor and router discovery accepts of the Linux network policy input chain to one sandbox tap each. They matched every `osb-*` interface with only a port or ICMPv6 type, so a guest could reach UDP port 67 or 547 on any host address from any source address, or send discovery messages that RFC 4861 rejects. The agent now renders, for each attached sandbox in tap order after the DNS rules, DHCPv4 from `0.0.0.0` or the guest address to the gateway address or `255.255.255.255`, DHCPv6 from `fe80::/10` to `ff02::1:2`, and neighbor and router discovery with hop limit 255 to `fe80::/10` or `ff02::/16`; the final `iifname "osb-*" drop` stays last and the forward chain, source guards and masquerade are unchanged.
- a982d87: `ownsand-agent service print` and `service install` now put an explicit `--state-dir` into the service definition, also when `OWNSAND_AGENT_STATE_DIR` names another directory. Before, the flag was dropped and the service ran with the state directory of the environment or the host default. Without the flag the definition is unchanged.
- 68a4e6d: Let macOS image builds remove stale staging when an unrelated mount point disappears or cannot be read.
- 3dee554: A snapshot capture whose channel context ended is no longer published as ready, even when the runtime returns success after the cancellation: the agent removes the record and the content directory, releases the pending capture and fails the command with `ABORTED`. A snapshot that was published before stays available. The Firecracker disk copy now stops at the next chunk and removes its partial file, and the Hyper-V disk copy uses `CopyFileExW` and stops when the context ends. The resume of the VM after a capture does not depend on the context.
- 0460438: Apply snapshot deletes in command receipt order. An earlier delete can no longer cancel a later snapshot create or remove the copy it publishes. Disk cleanup runs in the background.
- 84d4a7e: A `delete_snapshot` whose removal of the snapshot directory fails no longer drops the snapshot from the agent state. The entry stays in the state report and stays unusable until a removal succeeds, the immediate delete reports `INTERNAL`, a removal after the last reader's release is logged and retried by the control plane's next delete, and a repeated delete retries the removal. The agent serializes removals per snapshot ID, so a late cleanup never deletes the content of a replacement copy, and an import first finishes the removal of an old copy of the same ID.
- 22a5a94: Allow Unix agents to import snapshots when the process umask removes owner access from new directories. Imported files and explicitly archived directories keep their original permission bits.
- 6a72191: Check that a queued pause or resume command can run before it records a pause left by a failed snapshot.
- 89168ca: Honor snapshot transfer cancellation and deadlines when a signed URL reply arrives as the wait ends.
- f433499: Keep reporting the previous sandbox state when the agent cannot save the deletion record before stopping the VM.
- 921bc2b: `cmds/ownsand-agent/images/linux/build-image.sh` no longer builds the guest helper into `<output-dir>/ownsand-guest` and then deletes that path. It builds into a unique staging directory inside the output directory, mounts it read-only into the root file system container, and removes it on success, on a failed Go, root file system or kernel step, and on `INT` and `TERM`. A file that already exists at `<output-dir>/ownsand-guest` stays unchanged byte for byte, and the outputs `vmlinux` and `rootfs.ext4` are the same.
- f443799: Make `images/linux/build-rootfs.sh` build the ext4 image as a staged file next to the output and publish it with one rename. A failed allocation or format now leaves an existing image unchanged and removes the staged file, and a failed first build leaves no image at the output path. Before this change the script deleted the output before it allocated and formatted the new image.
- b749ec6: Retry failed startup cleanup of abandoned update downloads and a failed startup listing of the update directory.
- 40b61c9: Make `ownsand-agent status` report a standard output write error and exit with code `1` when it cannot write the enrolled status report.
- 29048ad: On Windows, a concurrent `ownsand-agent status` or another reader of a state file no longer makes the running agent lose a `status.json` update. The atomic replacement of a state file now retries for about one second while another process has the file open, before it reports the error.
- f90abf6: `ownsand-agent status` shows the control-plane URL from the same runtime snapshot as the connection state. If the snapshot has no usable URL, the command displays the saved enrollment URL when available.
- 3f0607b: Stop sending the remaining fragments of a peer response when session teardown begins.
- 10d8dad: Prevent the OwnSand agent from starting an update installation during service shutdown. Let an installation that has already started finish.
- 0451902: Compare free disk with the value in the last queued capability report. Report changes greater than 1 GiB on the next heartbeat.
- c2a4f21: Accept universal Mach-O guest helpers with an arm64 executable slice when building macOS images.
- 0261808: Validate the Windows ISO flag and guest helper before opening agent state. The command exits with code 2 for a missing Windows ISO flag or an invalid explicit guest executable. Rejected inputs leave agent state untouched.
- 7f1e119: The `release-manifest` tool now parses the URLs it writes and signs. `add-release` refuses a `--url-prefix` that is hostless (`https:///releases`), malformed (a space in the host, an invalid percent escape or port) or has a query or fragment, including an empty `?` or `#`, before it writes the manifest. Manifest validation, which `sign` runs before it emits a signature, refuses a hostless or malformed artifact URL. Before, only the `https://` text prefix was checked. Prefixes with or without a trailing slash, escaped tag paths such as `ownsand-agent%401.2.3` and complete artifact URLs with a query still work.
- 68964ad: The `release-manifest verify` command now rejects a manifest larger than the 1 MiB limit that the agent downloads, even when its signature and structure are valid. Before, `verify` accepted such a manifest, although the agent would refuse it. A manifest at or below the limit still verifies.
- 090c487: The `release-manifest verify` and `sign` commands, and the signature check of `add-release`, now accept an unpadded base64 `.sig` file. Before, they accepted only the padded form, although the agent accepts both. A signature with another length, malformed data, or a signature of a key that is not built into the agent is still refused.
- d22bb70: Reject Linux and macOS guest memory sizes on macOS hosts when the byte count would overflow.
- e3fde6c: The Firecracker runtime now stops a vsock dial to the guest helper as soon as the caller's context is canceled or its deadline passes. Before, the handshake wait ignored the context after the socket connected, so a canceled caller waited for the guest acknowledgement or the 10 second default, and a late acknowledgement returned a connection to a caller that had already given up. The dial now closes the pending connection and returns the context error.
- a8ea663: The Windows image build now reads the edition names of a Windows installation image as UTF-8 whatever the console code page of the host is. Windows PowerShell wrote the names in the OEM code page of a localized host (for example 932, 949 or 850), so an edition name with non-ASCII characters came back damaged, and selecting an edition by its name failed. Selecting an edition by index and the names of ASCII-only images are unchanged.
- 9f166e8: Keep Windows service file logging available when the state directory puts `agent.log` beyond `MAX_PATH` and Windows long-path opt-in is disabled.
- e25ce89: Windows services now use the explicit `--state-dir` for startup configuration errors. The diagnostic goes to `agent.log` in that directory, with the Windows Application Event Log as a fallback if the file cannot open.
- bd20e54: Report Windows service startup diagnostics in the Application Event Log when the agent cannot create its state directory or open `agent.log`.
- 5eabe35: Protect and verify the Windows agent state directory before first use, including when service configuration is invalid. Reject reparse points at fixed state paths and check the owners of deeper links without following them.
- da81fa1: Fix a data race in the agent update withdrawal that logged the target version after releasing the updater lock.
- 7079730: Use jittered retry delays when the DNS forwarder's TCP or UDP socket reports a temporary error.
- c012e08: Release a Linux sandbox DNS TCP slot promptly when the resolver ends its reply stream and a request write is still pending.
- d458fdb: Drain console output from a failed restore on a macOS host before the cold-boot fallback writes to the same capped log.
- 84821e6: When an exec response stream ends, the guest helper and device agent stop reading ready events for that response. A caller can still attach from its last received offsets to read the retained output and final result.
- c42fe18: Keep the billing pause mark while an automatic resume may still finish. Return a retryable error for a caller pause until the control plane receives and reconciles completion from the device.
- 54a0767: Allow Windows guest exec to use a bare program name when an absolute request `PATH` entry selects the same executable as the helper's current directory. Skip empty entries in the request `PATH`.
- b2a7002: The guest helper converts the time of a `SetClock` request to the `timeval` of `settimeofday` from the Unix seconds and the sub-second part separately. A time after 2262-04-11 (for example 2300-01-01) no longer overflows the 64-bit nanosecond count and sets a wrapped time, such as 1715-06-13 for 2300-01-01 on 64-bit Linux. The microseconds still round up, and 1,000,000 microseconds now carry into the seconds. On a guest whose `timeval` fields are narrower than the value, such as the 32-bit seconds of 32-bit Linux, the helper returns an error and does not set the clock, instead of setting a truncated time. The error mapping of a rejected `settimeofday` call and the `ignore` clock mode are unchanged.

  This fix applies to Linux and macOS guests. The host agent update does not replace the helper inside a guest image. For Linux, replace the configured `rootfs.ext4` with one built with the updated helper. For macOS, rebuild the base image on the macOS host with `ownsand-agent image build --os macos --guest-binary <path>` and supply the updated helper. Create a new VM from the updated base image to use the fix.

- 5d5d8a2: Close all accepted Linux guest tunnel connections before the helper exits after a terminal tunnel error.
- 6e5d92b: Keep guest exec timeouts and exit reporting on schedule when diagnostic logging blocks.
- c49a4b9: The OwnSand guest helper cleans up expired uploads at long Windows paths, including after the helper restarts. Cleanup preserves the upload target and any file that replaced the staging file. Use a Windows guest image built with the updated helper to get the fix.
- a77a1c4: `ownsand-guest.exe flush-volumes` on Windows guests now enumerates volumes by GUID and flushes every mounted fixed volume once, including a fixed volume that is mounted only at an NTFS folder and has no drive letter, so a Hyper-V pause no longer leaves its writes in the guest cache. A volume with several mount paths is flushed once, and non-fixed volumes and volumes without a mount path are skipped. An error on one volume or in the enumeration is written to standard error, the other volumes are still attempted, and the command exits with code `1`.
- 2c3a173: On Windows, the guest helper uses the requested PATHEXT to resolve a bare program name even when PATH comes from the helper environment.
- ef124fd: The guest helper opens the network tunnel listener before it writes `/etc/resolv.conf`, so a tunnel startup that fails to listen leaves the previous resolver configuration unchanged, and a failed resolver write closes both the listener and the TAP device.
- 54b319c: The Windows guest helper records a failed log rotation as the first new warning in the active log, even at the error log level. The configured level still filters routine logs.
- fb7adea: On Linux and macOS guests, `ownsand-guest` keeps the write cleanup record, the reservation and the staging link when the lookup after the publication rename fails with an error other than absence, such as a transient I/O error. The finish still succeeds and the destination keeps its bytes. A later sweep or a restart removes the staging link. Before, the record and reservation were removed and the staging link stayed behind with no record.
- 0efddc8: The Windows guest helper now reports a failed rotation of its service log. When the move of an oversized `guest.log` to `guest.log.1` fails, for example because another program holds the archive open, the helper keeps appending to the active log, leaves the earlier archive unchanged and writes one warning record to the active log; the next start rotates again.
- 69af74e: The Windows guest helper can read files at long drive and UNC paths that end in a period or an ASCII space. The snapshot checks and the file open now resolve these paths using the same Windows rules. Use a Windows guest image built with the updated helper to get the fix.
- ed32d51: Preserve a replacement file's permissions when the guest helper retries a file write.
- 65d6841: On Linux and macOS, the guest helper keeps its state directory lock usable across restarts, even when a restrictive umask masks owner access. It can also restore access to a legacy lock in a private state directory without replacing the lock file.
- f776879: Preserve the last accepted chunk time when the guest helper restarts with a date outside the signed 64-bit Unix nanosecond range. Recovered writes keep their 15-minute retention, and the helper still reads existing write records.
- 85be15c: The guest helper no longer lets a late read snapshot worker write into the state directory of its replacement. Closing the helper now ends snapshot preparation before it releases the state directory lock: new reads fail with `unavailable`, no worker creates a snapshot file any more, and a running copy stops and removes its partial file. Snapshots live in a directory with a unique name for each helper process, so a worker that is stuck in source file system I/O, which the helper waits for at most 2 seconds, cannot create or remove anything in the replacement's snapshots.
- 8c6e2d6: The OwnSand guest helper rejects the automatic vsock port (`4294967295`) in its main listener and Linux Hyper-V tunnel configuration. Both configurations require a fixed port. Use a guest image built with the updated helper to get the fix.
- 2fb3f45: Linux guest init closes the helper's process descriptor before the restart delay. Repeated helper restarts no longer leave descriptors open until garbage collection.
- 69210d9: On Linux guests, `ownsand-guest` now reports `EXEC_FAILURE_REASON_OTHER` with the message `program interpreter is not available` when an exec request names a program that exists but whose script interpreter or ELF loader is missing. It no longer reports `EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND` for this case. A program that does not exist still reports `EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND`, and the message names no path. Windows and macOS guests behave as before.
- 4fdf9d0: On Linux and macOS guests, `ownsand-guest` now reports `EXEC_FAILURE_REASON_PERMISSION_DENIED` when an exec request names a program without a path separator, the `PATH` search finds a file with that name that the helper cannot execute, and no later `PATH` directory holds an executable one. It no longer reports `EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND` for this case. A later executable match still runs, and a program that no directory holds still reports `EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND`.
- a42ac16: The Windows guest helper service reports `START_PENDING` until it owns its listener and its state directory and reports `RUNNING` only then, so a helper that fails to start never appears as running, and a stop request during the startup ends it. A stop or shutdown request also cancels the `--grow-disk` PowerShell command and waits for it to end, up to 5 seconds, before the service reports stopped, so a stopped or restarted service leaves no PowerShell child behind.
- baa9faf: Allow a guest file write to resume after the staging file reports a close error.
- b4b0e79: The guest helper returns a terminal stream receive error immediately while admitted file writes finish in the background. A matching finish retry can recover the saved result on a new stream.
- 3b11248: Skip files the guest helper lacks permission to execute when searching the request PATH on Linux and macOS.
- 0bf2a2e: The guest helper reports the failed operation and cause when it cannot prepare read snapshots or load write records. The startup diagnostic omits filesystem paths.
- 60da7be: The guest helper now owns its state directory before it deletes anything. It opens its listener first, then takes an exclusive lock on `guest.lock` in the state directory. Before, a second helper that failed to bind the listener of a running helper, or that used another listener, had already deleted the read snapshots of the running helper. Now the second helper exits with `state directory is in use` and leaves them alone, and a replacement of a stopped or crashed helper starts at once, because the operating system drops the lock when the process ends. The helper also waits for open streams, for at most 5 seconds, before it exits after a stop request, so an exec that ends in that time still reports its result.
- 8b5d137: OwnSand guests continue expiring partial writes while read snapshot cleanup is blocked.
- 1d80595: The guest helper now treats a failed write of `/etc/resolv.conf` as a network tunnel setup failure. Before, it ignored the error and started the tunnel without the gateway as name server, so the guest could not resolve names. Now it closes the TAP device without opening the vsock listener, logs `network tunnel failed` with an error that names `/etc/resolv.conf`, and serves without a tunnel.
- 6deee0c: Enforce the five-second wait limit for a contended OwnSand guest helper Unix listener lock. A helper that misses the deadline leaves the socket path untouched.

  Create macOS Unix listener lock files with owner read and write access even under a restrictive umask. Restarts reuse the same lock file.

- ef88811: The Linux guest helper now gives a new filesystem Unix listener lock file mode `0600` even when the umask masks owner permissions. Later starts can reopen that same file.
- b372ab3: The Windows guest helper explicitly releases the state directory lock on shutdown or failed startup. A replacement in the same process can acquire the lock immediately after release.
- 76fe8a1: The OwnSand guest helper publishes the same staging file that it validates for a completed upload. If the staging file is gone or its identity cannot be verified, the helper retires the upload and preserves the destination. Use a guest image built with the updated helper to get the fix.
- 18676ce: The Linux guest helper interrupts pending TAP I/O and waits for the network tunnel to finish cleanup before reporting a terminal error.
- 0d9a34d: The guest helper now reports a unix socket bind that fails with Winsock error 10048 (`WSAEADDRINUSE`) on Windows as an address-in-use error, the same as `EADDRINUSE` on other platforms. Before, the Windows build compared the error only with the placeholder `EADDRINUSE` value of the Go `syscall` package, which a Winsock error never carries, so the failure appeared as a generic bind failure.
- 687de06: The guest helper on Windows now maps Win32 errors to the documented error codes. Before, it compared POSIX placeholder values that no real Windows error matches. A write to a full disk (`ERROR_DISK_FULL`, `ERROR_HANDLE_DISK_FULL`) now returns `RESOURCE_EXHAUSTED` instead of `INTERNAL`. An exec of a file that is not a valid executable image (`ERROR_BAD_EXE_FORMAT` or `ERROR_EXE_MACHINE_TYPE_MISMATCH`) now fails with `PERMISSION_DENIED`, and an exec that finds no memory to start the process (`ERROR_NOT_ENOUGH_MEMORY`, `ERROR_OUTOFMEMORY`) now fails with `RESOURCE_EXHAUSTED`; both used to report `OTHER`. Linux and macOS guests are unchanged.
- 113faf7: The Windows guest helper reports failures to create its state directory or open `guest.log` in the Windows Application Event Log. The diagnostic identifies the failed operation and includes the Windows error code and system message when available. The fix applies to guest images that include the updated helper.
- 8b4082c: The guest helper on Windows now reads a file at a long absolute path (248 bytes or more, drive or UNC) for a file read. Before, the first check of the file used the path without the extended-length prefix and failed, although the open that follows it would have worked. The check now uses the same prefix as the open (`\\?\` for a drive path, `\\?\UNC\` for a UNC path), and still compares the identity, size and modification time from one handle, so a path swapped after the check is still detected.
- e6c60b1: The Windows `ownsand-guest` service now reports a normal stop when a stop or shutdown request is pending at the moment the helper ends with a failure. Before, the failure could win, and the service-specific exit code made the Service Control Manager restart a service that was stopped on purpose. A helper failure with no pending stop request keeps its service-specific exit code.
- 668947e: The guest helper now lets an unprivileged guest user repeat a file write finish after a failed rename when the finish mode has no owner write bit (for example `0444`). Before, the staging file kept the read-only mode, the reopen failed, and the repeated finish failed on a closed file. The helper now restores owner read and write permission before it reopens the staging file, and the repeated finish applies the requested mode again. A repeat on a staging file that cannot be reopened now returns a clear `failed_precondition` error.
- c35996c: Keep caller pause ownership when a sandbox pause completes after the API wait. Defer automatic billing actions while a caller pause is pending, and reconcile the outcome after reconnect.
- c9a3088: Reject incomplete Firecracker vsock acknowledgements before handing the connection to the caller.
- 0d7c11d: Retry cleanup of an unexpectedly exited VM when revision storage recovers. The agent keeps the last visible state and revision during the failure and preserves applicable TTL end reasons.
- fd02da5: Bridge approved OwnSand agent and guest runtime logs to the OpenTelemetry Logs SDK. The shipped binaries keep local JSON logs and use no network exporter.
- 358e3aa: Preserve Unix file and directory permissions when importing snapshots on another device. Remove incomplete imports even when they contain read-only directories so the same snapshot can be imported again.
- 8fa79b3: On Windows, the OwnSand guest helper starts with a fresh read snapshot directory when only open handles block deletion of old snapshot trees. Other cleanup failures stop startup and report the cause.
- be5cb0f: Boot the Firecracker kernel that validation selected. A configured kernel path with a symlink followed by `..` is now resolved physically, so cold boot no longer picks a different file than the readiness check.
- 18b58bb: Stop verified Firecracker processes before deleting local state during reset. Keep the launch records and report an error if reset cannot confirm exit.
- ad2df6a: The Windows guest helper keeps JSON log records on separate lines in `guest.log`. When an earlier run left an unfinished last record without a newline, the helper now ends it with one newline before it appends the first new record, including the failed-rotation warning. Old bytes stay unchanged, and an empty file or a file that ends with a newline gets no extra blank line.
- 469d8a8: Apply the last archived mode when snapshot import resolves multiple headers to the same directory on disk.
- 01a0845: Keep the build cancellation cause when a macOS image provisioning command is interrupted, so callers can match it with `errors.Is`.
- 37d5202: `image build --os macos` now refuses an `--ipsw` path inside the installed image directory or its backup directory, including through a symbolic link or `..`, before it changes staging. A successful build no longer deletes the restore image that the operator selected. Paths outside those directories, first installs and downloaded restore images behave as before.
- 1625db2: Keep the process test runtime's socket directory record when removal fails so a restarted agent can retry cleanup.
- cef982f: Keep the TTL end reason when sandbox creation exhausts its attempts to save the running state after the TTL sweep claims teardown.
- e82231c: The process test runtime now copies the permission bits of every file and directory when it captures or restores a snapshot, whatever the umask of the agent process is. Before, a copied directory was always created owner-writable and never restored, and the umask cleared bits of copied files, so a read-only source directory ended writable and a file mode such as `0660` ended as `0640` under umask `022`. A read-only directory now copies with its content and ends read-only (on Windows, directories keep the mode that the create call gives them). A copy that fails or is canceled leaves its directories owner-writable. Symbolic links and error reporting are unchanged. Because a copied tree now keeps read-only directory modes, the agent deletes sandbox directories and snapshot copies with a removal that makes the directories of the tree owner-writable when the first attempt fails with a permission error, so deleting such a tree still works for a user that is not root.
- d0cab9f: Report cancellation or deadline expiration when a snapshot import is interrupted while requesting its signed download URL.
- 934e26e: Keep the Windows ISO when the image build clears staging: a `--iso` path that uses `images/windows.build`, even through a symbolic link, now stops the build before the cleanup. A directory passed as `--iso` now reports that the ISO must be a regular file instead of an unreadable-file error.
- 5c10d18: Keep the deadline error of a Windows image provisioning command and name the timer that expired.
- 51cce86: The Windows service writes its startup diagnostic for an invalid configuration to the exact `OWNSAND_AGENT_STATE_DIR` value that a valid configuration uses. Before, it trimmed the value, so `agent.log` could land in a different directory. A blank value still selects the default state directory.
- 9080c48: Stop a macOS image build before it changes staging when `--ipsw` lies inside the `.invalid` recovery directory, which the install and recovery steps delete.
- 358fbcf: The guest helper now fails a resumed file read with `aborted` when its snapshot was lost to a helper restart, instead of snapshotting the file again and returning bytes of a newer version after bytes of the older one. A new `read_id` still starts a fresh snapshot at any offset.
- 9459862: Keep the selected macOS restore image and macOS or Windows guest helper accessible when clearing image build staging. If cleanup would remove the input or a link needed to reach it, ask the operator to move the input outside staging and retry.
- 46e1e25: The Windows service launcher now removes abandoned temporary files that an interrupted payload write left in its directory (`.payload-<digest>.exe.tmp-<n>`, `.run-<digest>.exe.tmp-<n>` and `.run-<digest>.exe.new.tmp-<n>`) when it starts. It keeps files changed within the last 10 minutes, the selected and previous executables, and unrelated files.
- 41f1d06: Prevent concurrent Windows image builds from selecting the same temporary drive letters.
- 93694c4: Read the macOS hardware model for the capability report from a stable base image generation, so an image install in progress no longer hides the macOS capability.
- faadde9: On Linux, boot from a fresh copy of the captured disk when Firecracker falls back to a cold boot after a failed memory restore.
- 8cba337: Fail a Windows guest create when the create context ends or the guest exits while the guest clock is set, instead of reporting the VM as started.
- 5ab45fd: Check the maximum TTL again after the pause record of a failed snapshot is saved. When the deadline passed during the save, the agent sends no PAUSED update and ends the sandbox with MAX_TTL_EXPIRED.
- 8409444: Retry a failed clear of the pending update record before a same-version pin or a withdrawal settles the update, so a restart no longer reports an old failed update.
- 9b216a6: Retry recording a paused sandbox after a failed snapshot when local storage recovers, so an explicit resume can reach the sandbox.
- a7acc14: Confirm the sandbox runtime state on pause and resume after a failed rollback.
- 692d807: Recover a running Firecracker sandbox when the temporary pause reply for a snapshot is lost. If Firecracker confirms that the sandbox remains paused after recovery, report it as paused so an explicit resume can reach the VM.
- 9e0c6ec: Restore an interrupted unix listener lock sidecar in place so a restart no longer fails.
- 101bc17: Recover a staged macOS disk attachment when the attach command succeeds without naming the device.
- a846864: Publish a verified Windows update directly when an earlier install failed to publish and to restore the executable.
- e89b5c2: Restart the sandbox idle clock when a file write succeeds. The sandbox gets a full idle TTL from write completion unless its maximum TTL expires first.
- 8908c46: Refresh the host DNS resolver for running Linux OUTBOUND sandboxes when the host's resolver changes.
- 80499af: Refuse file reads and writes with a state error while a failed snapshot resume leaves the sandbox VM paused, instead of waiting for the guest to time out.
- 933e1d7: Refuse a relay grant whose revocation reached the agent first, so a revoked pending grant no longer holds a grant slot.
- 5a31e2a: Reject a Windows build VM guest readiness answer when the VM exit is already confirmed.
- e19efdc: Reject an empty machine identifier in a snapshot before the Virtualization.framework restore, so a memory-state restore fails with an ordinary error and the create falls back to a cold boot of the snapshot disk.
- 621b7cc: Reject an enrollment reply that has no organization ID. The agent now keeps the pending key and reports a missing organization ID, like it does for a missing device ID, so a retry can finish enrollment.
- ad2ba68: Reject exec requests for sandboxes retained after failed restart cleanup and let their original idle deadlines trigger cleanup.
- 730699c: Fail sandbox creation if the device confirms that the VM exited before a running-state write attempt.
- deecf28: Fail a Firecracker memory-state restore when the process exits while the guest clock is set, instead of returning the dead sandbox. A live restore whose clock call only fails still starts, with a warning.
- 41d443d: Reject control-plane URLs without a hostname before agent startup or enrollment.
- eb67dfb: Report an error if the enrollment response omits the device ID. Keep the pending device key for a retry with the same token.
- 9d30545: Reject an Enroll reply that arrives after the caller cancelled or the enrollment deadline ended. The command now persists no device ID or API origin, keeps the pending key and reports the cancellation or the timeout. A retry enrolls with the same key.
- 3491e43: Stop a file operation that reaches a sandbox after its idle deadline from renewing the deadline. The next tick now ends such a sandbox with an idle TTL expiry unless an exec is running.
- bcc1e05: Reject named pipes passed as macOS image guest helpers before opening agent state.
- 9341dee: Reject a macOS image guest readiness reply when the first-boot VM has already exited. Before, a reply that reached the builder together with the VM exit could start the provisioning commands on a stopped VM. The build now fails with the existing "the guest stopped during its first boot" error and runs no provisioning command.
- af5acdd: Fail Windows agent startup and the Hyper-V capability check when the Host Compute Service returns a missing inventory.
- 8b76cea: Reject named pipes passed as Windows guest helpers before opening agent state.
- 248a09d: Treat an `agent.json` that holds a JSON `null` as an error, like `identity.json`. `status` reports it and exits with `1`, `run` stops before it builds the control plane client, and the file is never rewritten.
- a9b4925: Reject invalid GUID partition table layouts before modifying a macOS guest disk image.
- 3034fe1: Creating a sandbox with a `disk_gib` above 8589934591 now fails with `invalid_argument` that names `resources.disk_gib`, on the control plane before scheduling and on the device agent before its capacity check, because the byte count of a larger disk overflows a signed 64-bit integer. The OwnSand CLI rejects `--disk 8589934592` locally with a usage error and sends no create request.
- 6398c85: Reject stray operands for `status`, `service print` and `version` with a usage error instead of silently ignoring the flags after them.
- a79d4f3: Make `ownsand-agent service print` on Windows fail with a clear error, and print no command, when a selected service environment value holds percent signs that Command Prompt would expand. `service install` writes the value directly and keeps working.
- 26d4d56: Reject successful guest readiness when the VM or helper has already exited during startup.
- 1c3c05b: Reject Linux and macOS base-image creates on macOS when the requested disk is smaller than the base disk.
- ee61c79: Reject Linux base-image creates on Firecracker and Hyper-V when the requested disk cannot hold the base image.
- cdbb62f: Reject a Windows image input that reaches the staging directory through a directory junction, so the build no longer clears an ISO that it still needs.
- cfaff5b: Release the state watcher for a failed Virtualization.framework memory restore after the VM stops, before booting from the snapshot disk.
- d7d05cf: Release completed relay file grants when the last stream closes, including when the control plane closes the stream before the agent records completion.
- 4593dfd: Release the macOS first-boot state watcher on every return path, including a failed VM start.
- c73db40: Remove the kernel source download stage when an `INT` or `TERM` signal arrives while the stage is being created.
- 557cf2d: Keep `status.json` present and renewed while the device removal retries its confirmation, also after a restart that continues an interrupted removal, so `ownsand-agent status` shows the removal in progress instead of reporting that the agent has not run.
- 4bb07a0: Give the image build and publication lock files owner read and write access on Unix, even under a restrictive umask. The agent repairs a lock that an earlier version left without owner access, so later image builds and sandbox creates can open it again.
- d3b02b4: The guest helper now reopens the retained staging file of a write at the start of every later chunk or finish when a failed finish could not reopen it, instead of failing every retry with `write: staging file is not open` until the write expires. When the staging file is gone or was replaced by another file, the write ends with `not_found` (`write staging file is gone`) and the next sweep removes its record.
- 52f51c8: Keep the enrollment lock usable after a restrictive umask so an enrollment retry can reuse its pending device key.
- 9a1231d: `ownsand-agent status` now reports a sandbox record inventory or a snapshot directory that it cannot read: the affected count shows `unavailable` instead of a partial or zero count, a diagnostic on standard error names the inventory, the other inventory still prints and the command exits with code 1. Successful reads keep their counts and exit code 0.
- a8965ce: The OwnSand guest helper now exits with status 1 and reports the failure on standard error when `--version` cannot write its output. A terminal accept error no longer logs the unix socket path; the log names the operation and the cause. The fix requires a guest image with the updated helper.
- 51cce86: The Windows service connects to the service control manager and reports an invalid `run` flag or `--service-manager` value as a service-specific error with exit status 2. Before, the process exited before it connected, so the start ended in a start timeout (error 1053) without a diagnostic. The diagnostic goes to `agent.log` or the Event Log and holds no argument value. Interactive `run` prints the same usage text as before.
- db7cd58: Report a macOS image build whose deadline passes during a provisioning command as interrupted, also when the guest answers deadline_exceeded a moment before the build context's own timer fires.
- ce1b229: Report the control-plane connection as connected only after the first channel response, so a pending or rejected stream keeps the status disconnected and leaves the last connection time unchanged.
- 374d28c: Report free disk space for a Windows UNC state directory that has no trailing backslash.
- b70d493: Report an unreadable or malformed `agent.json` in `ownsand-agent status` and exit with code 1, after the readable sections print. An absent file is still not an error.
- 22615bc: Report the requested and the minimum disk size in GiB in the command message when a create asks for a disk smaller than the base image disk.
- f8dcc5d: Report the Windows service as Running only after the recovery launcher prepared the payload, so that a preparation failure ends the service without Running.
- 8a5df02: Count peer sessions against the device limit before the agent creates a peer connection. Release the slot when setup fails or is canceled.
- b1902a2: `ownsand-agent reset --yes` with the Firecracker runtime now deletes the host tap devices and the nftables table only after it confirms that every recorded VM process has stopped. Before, the network clean-up ran first, so a reset that kept the local data because it could not verify or stop a VM had already removed the network of a VM that might still run. An absent state directory, a damaged layout without launch records and a verified stop still run the clean-up, and a failed clean-up still makes reset exit with status 1 after the local deletion.
- 53adb7a: Resolve the state directory like startup in reset, so the enrollment lock, the Firecracker VM stop and the deletion address the same physical directory when the path has a symlinked parent or `..`.
- 986fd6f: Reset guest TCP connections when the pending handshake limit is full. Count these rejections in the rate-limited TCP capacity warning.
- ac81692: Resolve relative Firecracker executable paths from the agent's working directory so cold boots and memory restores can launch Firecracker from the sandbox directory.
- 6190c62: Use the same state directory for startup and status on Linux and macOS when the configured path passes through a symbolic link before a parent traversal (`..`).
- 7a48ba8: Save the published CREATING record again when a create crosses its maximum deadline during the RUNNING save and the first DELETING commit fails, so the saved record, the state report and the create reply agree and a restart before the retry keeps the MAX_TTL_EXPIRED end.
- 755154d: Restore the Linux outbound network policy on the next refresh if the agent's nftables table is missing.
- 537351f: Restore a sandbox VM to its recorded state on the next manager tick after a failed pause or resume whose record write and inverse runtime move both failed. Before, the VM stayed in the opposite state until another command reached the runtime.
- 460944c: Keep the Windows service restartable when an agent update is interrupted. Use `ownsand-agent service migrate` from an elevated prompt to move an existing stopped service to the recovery launcher.
- e252b32: Preserve Windows snapshot directory symlinks when their targets appear later in the archive.
- f746d72: Remove only the transfer archives that carry a UUID v7 snapshot ID at startup, and keep a similarly named file with another ID label.
- 5bef0be: If the agent loses its control channel while Firecracker is replying to a snapshot pause, the agent waits for the reply and resumes the sandbox before returning from the canceled command. The agent saves no snapshot. If Firecracker rejects the resume, the agent reports the sandbox as paused so an explicit resume can retry it.
- 521383b: Keep `BASE_IMAGE_MACOS` and the hardware model of the image in capability reports while an image install replaces the macOS base image. The probe now reads the image under shared publication access and defers instead of reporting a missing image, the agent keeps its last macOS image result and retries on the next heartbeat, and both initial reports wait for one authoritative result.
- 93831e3: Keep a temporary write record and its reservation when startup cannot read the record.
- 4cf7845: Keep the virtual machine alive until a pending guest connect returns, even after the dial gave up.
- 251eb55: Keep `BASE_IMAGE_WINDOWS` in capability reports while an image install replaces the Windows base image. The probe now defers instead of reporting a missing image, the agent keeps its last Windows image result and retries on the next heartbeat, and both initial reports wait for one authoritative result.
- aeccb75: Retry failed file removals for acknowledged terminal sandbox records. Keep the acknowledged records out of state reports while cleanup is pending, and preserve saved replacement records.
- f93c898: Retry cleanup on the next agent tick when a caller delete fails after the VM exits. Keep the original caller delete reason.
- 3c058ef: Retry saving the terminal record of a caller-deleted sandbox after its VM stopped, without waiting for a TTL.
- 9a2f402: Retry the stop of a VM that a failed create left behind while the agent runs, so a later successful stop releases the retained VM handle and files without an agent restart.
- 8bf3b5e: The OwnSand guest helper now retries removal of partial read snapshots left by failed preparation. Once cleanup succeeds, callers can retry with the same read ID. This fix requires a guest image that contains the updated guest helper.
- d30c69f: Report recovered guest writes as expired while cleanup is pending. Retry stale write record removal on the next sweep if startup cleanup fails.
- af93074: Retry Hyper-V exit checks after a Host Compute Service disconnect so the agent can report a stopped sandbox even when its exit event never arrives.
- dc50c2d: Keep a snapshot unavailable when a delete overtakes its creation. The agent can retry failed cleanup, and a restart cannot restore the abandoned capture as ready.
- d5ed7ec: Keep the process test runtime's sandbox and socket files when restart cleanup cannot read the socket directory record. The agent retries cleanup before reporting the sandbox as ended.
- 6ea53d0: Return the documented write diagnostic and exit code 1 when standard output or standard error is a closed pipe on Linux and macOS, instead of ending the agent with SIGPIPE.
- 1c18bd8: Report a canceled or expired context, not the transient rename error, when a snapshot publication ends together with its rename retry budget. Capture and import now map such a stop to the canceled or deadline-exceeded status.
- 4ede744: Return the context error from a snapshot export or import whose context has already ended, before the agent creates a temporary archive.
- e5c012b: Device removal before the terminal acknowledgement no longer calls the runtime `Delete` a second time for a sandbox that the agent already deleted at startup. Before, a failure of that extra call deferred the removal. A failed startup `Delete` and a pending cleanup marker still retry as before.
- b7ec25c: Revoke a peer-to-peer session whose `OpenSession` the caller canceled or whose signaling wait timed out after the offer was sent. The control plane sends the revocation on the agent channel that signaled the session, with a bounded enqueue that does not depend on the canceled request context. The agent remembers a revocation of a session ID that it has not registered yet (at most 1024 session IDs, each for 1 hour) and answers the matching offer with `FAILED_PRECONDITION` instead of creating a peer connection.
- 5b124b3: Reject a dynamically linked prebuilt guest helper in the Linux root file system builder before it formats an image.
- 8906a91: Run the recovery of an uncertain sandbox runtime state in the background, so a slow pause or resume of one sandbox no longer delays the TTL expiry of the other sandboxes on the device.
- 00e1e6a: On Windows guests, a command that times out now falls back to `taskkill /T /F` when the job object cleanup terminates the job but leaves a process that it could neither assign to the job nor terminate. Before, the fallback ran only when the job itself failed. A process that exited meanwhile does not start the fallback.
- 99d8882: Save the accepted release manifest checkpoint and the running-version revocation decision in one atomic write.
- de74170: Build the Linux guest kernel in a container of the Docker daemon's platform when `DOCKER_DEFAULT_PLATFORM` is unset and the cached base image is for another architecture. Give each build container a unique label before it is created, so the build wrappers also remove a container whose create response was lost, and keep the stage when removal cannot be confirmed.
- 16bd02f: `ownsand-api` now orders agent versions with a stricter shared `internal/semver` parser. A version that has a sign (`+1.2.3`), a zero-padded component (`01.2.3`) or an empty pre-release suffix (`1.2.3-`) no longer parses, so it is no longer treated as equal to the plain version. When the platform default or the running version of a device is such a string, the server sends no ordinary default target and logs `agent_update_skipped` with `version_not_comparable`. The `ownsand-agent` update path rejects the same target versions.
- bf00d75: Reject a malformed pre-release suffix when parsing a version. Each dot-separated identifier must be non-empty, use only ASCII letters, digits and `-`, and an all-digit identifier must not have a leading zero, so `1.2.3-rc.` and `1.2.3-rc.01` no longer parse and `1.2.3-rc.` no longer compares equal to `1.2.3-rc`. A malformed `revoked_versions` or release entry in the agent update manifest can no longer match a valid version, and the server skips the default update when a version is malformed.
- 6be0e66: Serialize network policy refreshes so that a refresh that read older host routes cannot apply its ruleset after a refresh that read newer routes.
- 715fcb5: Serialize Windows image builds that use the same ISO across processes so one build cannot detach the media while another build reads it.
- 043a994: Share one atomic file replacement across the agent state, the guest write records, the credential file and the `sandrun` settings file. The `sandrun` settings file is now synced before the rename and retries a blocked rename on Windows for up to 2 seconds. The agent retries a blocked Windows rename until a 1-second deadline.
- 9b8515c: Show unknown capabilities in `ownsand-agent status` before the agent writes its first status report.
- 6732762: Skip starting the Windows agent payload when the service receives Stop or Shutdown during launcher preparation.
- c8343e1: Skip the ISO attachment when the Windows image build is canceled while it reads the attach state. The build releases the ISO path lock and returns the cancellation error without running the mount command.
- 5dadaa9: Skip the native start of the macOS image first-boot VM when the build context has already ended.
- 3c7b577: Skip the macOS image first-boot VM when the build is already canceled.
- ec51254: Select the sibling guest helper of the process test runtime only when it is an executable file. A non-executable sibling no longer hides a helper on PATH.
- 4e978e9: Skip the paused update for a snapshot source whose VM exited during a failed snapshot, so the exit keeps its idle-TTL or lost-on-device end reason. The Hyper-V runtime no longer reports `PAUSED` once the exit of the compute system is confirmed.
- e4de116: Keep the Linux network policy table removed after device cleanup when a periodic refresh was waiting to run.
- ca6d943: A Windows image build that is canceled while it applies the image now returns after the ISO is released and before it creates the first-boot VM. Before, a canceled build still created the Hyper-V setup VM and tore it down again.
- 8a6f659: Start the executable that a Windows request `PATH` and `PATHEXT` lookup selected, even when it has no extension, instead of letting a second lookup with the helper `PATHEXT` reject or replace it.
- 51cce86: The Windows service connects to the service control manager before it prepares the state directory and opens `agent.log`. A slow or blocking state directory no longer ends the start in a start timeout (error 1053). A log setup failure is still reported to the Event Log.
- 7a03d85: Preserve the failed sandbox state when the agent retries cleanup after a create failure.
- 5481c79: Stop retrying the running-state write when sandbox creation is canceled. Clean up the VM and report a failed create if the create still owns teardown.
- b62043d: Stop only the guest helper process first when the process runtime pauses or deletes a sandbox on Linux, and the rest of its process group after the helper stops. A group-wide stop could stop a child that the helper had started but not yet executed and leave the helper blocked, so Pause and Delete failed after 5 seconds with "helper did not stop".
- 37d5202: `image build --os macos` now stops before it replaces the installed image when it cannot remove the downloaded restore image from staging, and reports the removal error. Before, it ignored the error and could publish the multi-gigabyte download inside the active image.
- fe56390: Stop and reap the macOS process-runtime test guest when the agent exits abruptly, including during startup or while the sandbox is paused.
- 3a67866: Stop sandbox exec workers and their children when the macOS process test runtime loses its agent.
- 2c23247: Wait for the runtime to delete VMs retained after a failed sandbox create before clearing local data and confirming device removal.
- 1931cf0: Synchronize helper process-group signals with reaping in the Linux process test runtime.
- 6dec343: Tolerate unreadable unrelated /proc entries when discovering and stopping sandbox workers on Linux.
- b4e7917: Use google/uuid to generate UUID v7 identifiers. Within a process, new identifiers still sort in generation order.
- a1f9444: Restore the previous base image when the current image belongs to a different guest OS. Reject backups that do not match the image slot.
- aba09a5: Reject incomplete macOS and Windows base images before publication. A failed validation preserves the previous complete image and reports which check failed.
- 044ec91: Verify the backup GUID partition table when a guest disk already has the requested size, so a damaged backup header or entry array fails with a clear error and not later in the guest.
- 21a99c1: Verify the artifact set of a Firecracker snapshot after the capture. A missing file or a size read failure now fails the snapshot, so no `READY` snapshot has a missing artifact or an understated size.
- 7511663: Reject a macOS disk whose backup GPT header points at the primary entry array or carries another disk GUID, instead of accepting it as an intact backup table.
- a01e2e8: Verify that the staged macOS image still owns the attached whole disk before each detach attempt, and skip the detach when the image is already absent.
- 3674626: Confirm that the Windows image build removed the setup script and the answer files before it shuts the guest down. The build now fails before it writes metadata or installs the image when cleanup cannot be confirmed.
- 3c46d51: Print the version with `ownsand-agent version` even when the `OWNSAND_AGENT_*` environment is invalid.
- 84fbd26: Wait for the running command workers when the agent stops, so a canceled sandbox create no longer saves its failed record after the agent returned.
- eeb62ff: Wait 15 seconds after DiskPart returns before another Windows image build starts DiskPart.
- 6540207: Wait for the native macOS installer to finish before removing staged image files after cancellation.
- 008f3b3: Use one Windows base image for resource checks, the sandbox disk and its metadata during concurrent image rebuilds.
