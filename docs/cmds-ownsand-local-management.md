# OwnSand local management

## Scope

The [OwnSand](project-ownsand.md) system service provides a local interface for an ordinary desktop user. [Device agent](cmds-ownsand-agent-foundation.md) enrollment, device removal, updates and sandbox isolation still apply. The interface never forwards shell commands, file paths, URLs or device credentials.

## Runtime and Language

The Go service enforces one running system agent across state directories. A privileged Unix process holds an exclusive advisory lock in the system run directory. The Windows service holds the first instance of `\\.\pipe\ProtectedPrefix\Administrators\ownsand-agent-instance`. Windows allows only administrators and SYSTEM to create pipes under this prefix. The process test runtime does not claim the machine. A legacy installation with no management grant continues to use CLI enrollment and the existing exit codes. When an installer has supplied a grant, a service without an identity waits for enrollment. It also notices a completed CLI enrollment.

## Interfaces and Contracts

The installer records exactly one desktop principal in the protected state directory as a single line in `desktop-owner`. On macOS this is a decimal user ID. On Windows it is a SID. Replacing this grant requires administrator access and a service restart. The file is not a secret. Keep it across package repairs. Reset and completed device removal delete it with the rest of local state.

- On macOS the root service binds `/var/run/ownsand-agent.sock`. It checks the kernel peer UID at connection time against the grant. The client checks for a root-owned socket before connecting.
- On Windows the service uses `\\.\pipe\ownsand-agent`. The pipe rejects remote clients. Its protected DACL allows SYSTEM and grants the selected SID read and write access without the right to create a pipe instance. The client requests access mask `0x0012019b`, disallows impersonation and verifies SYSTEM ownership before sending credentials.
- If Windows cannot open the desktop listener, the service logs the pipe name and retries with exponential backoff from 1 to 30 seconds and up to 20% downward jitter. The agent continues to run, and a service without an identity continues to wait for enrollment. When a retry succeeds, the service logs recovery and desktop management becomes available.
- The listener retries unexpected accept errors with downward jitter of up to 20%: 4–5 ms at first, doubling to 800 ms–1 second. The delay resets after a connection is accepted. Service shutdown stops the retry promptly. A closed listener ends the accept loop and reports the failure to enrollment waiters.
- Each connection carries one UTF-8 JSON request (at most 8192 bytes including the final LF) and one JSON response ending in LF. The request has `action`, `organization_id` for mutations and `token` only for enrollment. Unknown fields and actions fail. No TCP listener or network discovery is involved.
- `status` returns `version`, `supported` (the hypervisor can run Linux guests), `organization_id`, `device_id`, `enrollment_pending`, `pending_organization_id`, `connected`, `new_work_paused`, `linux_ready`, `cpu_count`, `memory_mib`, `free_disk_bytes`, and counts of live `sandboxes`, `snapshots` and `images`. A successful response has an empty `error`. A failure reports one of `invalid_request`, `organization_conflict`, `enrollment_failed`, `enrollment_token_invalid`, `billing_required`, `not_enrolled`, `image_failed` or `unavailable`.
- `enroll` uses the configured control plane and the machine name. It reuses a completed registration in the requested organization without spending a token. A registration for another organization stays unchanged. The agent writes the private key and the selected organization before the RPC. This also binds a CLI retry to the same organization. If the response is lost, the client retries with the same token before expiry. After a definitive token rejection, the client may obtain another token for the pending organization. The [server](servers-ownsand-api-foundation.md#agent-channel) recognizes the same public key and recovers its device ID without registering a duplicate. The agent never stores the token or returns it to the caller. Billing gates apply as for CLI enrollment.
- `image` installs the verified Linux image from the configured distribution. Only the registered organization may request it. The operation has a 30-minute deadline.
- `pause` and `resume` persist the admission decision in `agent.json`. The agent reports it on its channel and locally refuses new sandbox creates while paused. Previously admitted creates, existing sandboxes, resume of existing sandboxes, transfers, updates and deletion continue.
- `impact` also returns `sandbox_ids` for all live sandbox records, including paused and creating machines. The administrator command `ownsand-agent impact [--state-dir PATH]` emits the same inventory as JSON, including for an unenrolled installation. An absent inventory counts as empty. Desktop responses and `impact` skip sandbox records that disappear before the scan can read them. A malformed or unreadable record fails the inventory read. The desktop cannot delete local data through IPC. The elevated uninstaller shows affected work and data before explicit confirmation. Cancellation leaves the service and data in place.

## Security

The enrollment token is a one-time secret. The service logs only stable result codes for failed desktop requests. Applications running as the granted desktop user share the grant. A desktop login does not itself confer local management rights. Do not add grants for other organization members. Local IPC does not authorize remote API access.

## Build and Test

Run `go test ./cmds/ownsand-agent/...` on each platform. Verify first enrollment, retries with the same token, denial for a different local user, denial for a different organization, pause across service restart, continued execution of admitted work and cancellation of removal. Verify Windows pipe security and the launchd socket using real system services in the package acceptance tests.
