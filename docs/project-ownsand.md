# Project: ownsand

## Goal

OwnSand turns devices that a team already owns into a private sandbox cloud. A team registers its Linux, macOS and Windows devices in an OwnSand organization. Members and programs then create, use and delete isolated sandboxes on those devices through one Connect RPC API. They do not need a third-party sandbox provider, and sandbox disks and snapshots stay on the team's own hardware by default. Exec output and file contents reach callers in two ways: directly from the device over the peer-to-peer data channel, or in transit through the relay of the control plane, which stores nothing. Sandbox disks leave the devices only in snapshots that a caller exports to R2 on purpose.

Success criterion: on one Linux, one macOS and one Windows device, an organization member runs the full sandbox lifecycle through the SDK. The lifecycle is create, exec, file read and write, pause, resume, snapshot and delete.

## Project ID

`ownsand`

## Domain Ownership Map

- `cmds/ownsand-agent/`: Go device agent that runs on each enrolled host.
- `cmds/ownsand-guest/`: Go helper that runs inside each sandbox guest and serves exec and file requests from the device agent.
- `cmds/delino/internal/ownsandcmd/`: the `delino ownsand` commands for people and programs, in the [`delino` command](project-delino-cli.md).
- `apps/console/products/ownsand/`: private React module for [Console](project-console.md) (workspace package `@apps/console`) served at `https://console.delino.io/orgs/{slug}/ownsand`.
- `protos/delino/ownsand/v1/`: Connect RPC schemas and the committed Go and TypeScript bindings.
- `protos/delino/ownsand/`: TypeScript binding package (workspace package `@delino/ownsand-protos`, not published) that the TypeScript SDK and the web console depend on.
- `packages/ownsand-sdk/`: TypeScript SDK (workspace package `ownsand-sdk`, not published).
- `go/ownsand/`: Go SDK: the client in the package root and the shared data path packages in its subpackages. It is under `go/` because external users import it (see the [workflow contract](repository-workflow-contract.md#public-go-packages)).

The hosted control plane `ownsand-api` serves the public API at `https://ownsand.api.delino.io` (the API host) and `https://ownsand-relay.api.delino.io` (the relay host). The relay host serves the relay fallback of the data path, the device-facing services and STUN on UDP port 3478. This repository holds its schemas and clients: one module in Delino Console and three distributed programs (the device agent, the guest helper and the CLI). The project has no `crates` paths.

## Domain Contract Documents

- [cmds-ownsand-agent-foundation.md](cmds-ownsand-agent-foundation.md): device agent, guest helper, isolation, networking and agent updates.
- [Local device management](cmds-ownsand-local-management.md)
- [Independent service installers](cmds-ownsand-packaging.md)
- [Signed Linux images](cmds-ownsand-linux-image.md)
- [Hyper-V disk snapshots](cmds-ownsand-hyperv-snapshots.md)
- [cmds-ownsand-cli-foundation.md](cmds-ownsand-cli-foundation.md): `delino ownsand` commands.
- [apps-ownsand-console-foundation.md](apps-ownsand-console-foundation.md): web console.
- [protos-ownsand-api-contract.md](protos-ownsand-api-contract.md): Connect RPC services, messages and the data path framing.
- [packages-ownsand-sdk-foundation.md](packages-ownsand-sdk-foundation.md): TypeScript and Go SDKs.

## Cross-Domain Invariants

### Components

| Component ID      | Path                             | Kind                 | Production origin or distribution                                         |
| ----------------- | -------------------------------- | -------------------- | ------------------------------------------------------------------------- |
| `ownsand-api`     | -                                | Hosted API           | `https://ownsand.api.delino.io` and `https://ownsand-relay.api.delino.io` |
| `ownsand-console` | `apps/console/products/ownsand/` | Console module       | `https://console.delino.io/orgs/{slug}/ownsand`                           |
| `ownsand-agent`   | `cmds/ownsand-agent/`            | Host service binary  | GitHub Release, signed manifest, self-updating                            |
| `ownsand-guest`   | `cmds/ownsand-guest/`            | Guest helper binary  | Installed into each guest image                                           |
| `ownsand-sdk-ts`  | `packages/ownsand-sdk/`          | TypeScript package   | Private workspace package (unpublished)                                   |
| `ownsand-sdk-go`  | `go/ownsand/`                    | Go package           | Root Go module import path                                                |
| `ownsand-protos`  | `protos/delino/ownsand/v1/`      | Schemas and bindings | Root Go module and generated TS code                                      |

### Protocol and API

- The public API is OwnSand's own Connect RPC API in the protobuf package `delino.ownsand.v1`. It is not compatible with the E2B API. The [protos contract](protos-ownsand-api-contract.md) owns every service, message and enum.
- Every business flow between components uses Connect RPC or the protobuf framing that the protos contract defines. Plain HTTP endpoints are limited to operational endpoints such as health checks.
- Two host names serve the API: the API host `ownsand.api.delino.io` for the unary RPCs of callers, and the relay host `ownsand-relay.api.delino.io` for the relay RPCs, the device-facing services and STUN.
- Public RPCs that callers reach through `https://ownsand.api.delino.io` or, for the relay RPCs, through the relay origin that `AuthorizeRelay` returns, must be unary or server-streaming, so that clients without client or bidirectional streams can use them. Client-streaming RPCs are not used, because browser clients cannot send them. Only the device-facing `RelayAgentService.Connect` and `AgentService.Channel` are bidirectional and need HTTP/2 from end to end. Relay server streams send keepalive events and normally rotate before 14 minutes. The control plane enforces a response-write deadline for stalled readers. See the [protos contract](protos-ownsand-api-contract.md#exec) for resumption.
- Exec streams and file transfers use a peer-to-peer WebRTC data channel between the caller (SDK or CLI) and the device agent when ICE succeeds. The control plane does the signaling. When the peer-to-peer connection fails, the caller gets a relay grant from the control plane and uses the relay RPCs of the control plane, which forward the same frames to the agent over the agent's relay connection. The relay does not store payloads.
- Traffic placement: traffic whose volume grows with sandbox content (exec output and file contents) uses the peer-to-peer path first. The relay carries it only as a fallback, on a separate relay connection, never on the agent channel, so that content does not delay commands, heartbeats and revocations. A new data flow whose volume grows with sandbox content must use the peer-to-peer path, the relay or R2 signed URLs, never the API RPCs or the agent channel.
- The control plane authorizes each relay use with a relay grant: it authorizes the caller with a Logto access token or an API key, and sends the grant to the agent on the agent channel. Each relay RPC carries the caller's own credential and the grant ID, and the agent's relay connection uses the device session credential, so the relay adds no credential. The agent admits new relay streams only for live grants and ends admitted streams under the [agent contract](cmds-ownsand-agent-foundation.md#data-path) rules, so revocation does not depend only on the control plane's relay check.

### Identity and access

- With the Accounts directory, Accounts supplies the organization and product grant. Personal API keys have the same limited operations as organization keys and require a current membership and grant. SandRun uses its own machine credential for managed sandboxes. SandCrew and SandFlow can act for a user on ordinary organization resources with live Accounts access checks.

- People authenticate with Logto access tokens according to the [authentication contract](repository-auth-contract.md). The Logto user ID (`sub`) is the user ID in every OwnSand table.
- Accounts manages invitations and roles.
- Roles use the enum identifiers `owner`, `admin` and `member`. `admin` includes every permission of `member`, and `owner` every permission of `admin`, except that the `owner` cannot leave the organization without first transferring ownership. The control plane owns the authorization matrix.
- **Authentication contract exception.** Programs (SDK, CI and AI agents) authenticate with organization API keys that admins issue and revoke. Device agents enroll with one-time enrollment tokens that admins issue: a token expires within 24 hours and creates exactly one device in one organization. An API key is a credential of the organization, not a user identity. It is scoped to exactly one organization and has a subset of the `member` permissions: it can use devices, sandboxes, warm pools, snapshots and templates, but it cannot read the organization or its members. The authorization matrix defines the exact operations. This is a project-level exception to the rule that backend services accept only Logto access tokens. It does not add an identity provider, a password store or a sign-in flow for people. The [authentication contract](repository-auth-contract.md#documented-exceptions) lists this exception.
- **Relay grants.** The relay accepts no credential of its own. A relay grant, which the control plane creates after it authorizes the caller, is scoped to one organization, device, sandbox and operation (one exec, exec attach, file read or file write; exec, read and write grants carry the digest of the command or guest path), expires at most 15 minutes after issue and is never persisted. Each relay RPC needs both the grant ID and the credential of the grant's principal, and the agent's relay connection needs the device session credential. The device agent admits a relay stream only while the matching relay grant, which the control plane sent on the agent channel, is live, and ends admitted streams on revocation, agent channel loss or the grant's stream deadline.
- Device agents authenticate with a device key pair that the agent generates locally during enrollment. Device credentials are not user credentials and grant access only to the agent channel and the relay connection of their own device.
- The server stores only hashes of enrollment tokens, invitation secrets, API keys and device session credentials. It shows each secret once, at issue time.
- A user, an API key or a device can never see or change the devices, sandboxes, warm pools, snapshots, templates, members or API keys of another organization.

### Identifiers and states

- New persisted entities use UUID v7 identifiers: organizations, memberships, invitations, devices, enrollment tokens, API keys, sandboxes, warm pools, snapshots, templates and audit events. Callers generate the `exec_id`, `read_id` and `write_id` values as UUID v7; the control plane does not persist them and does not trust them as server identifiers. The create `idempotency_key` is also caller-generated; the control plane stores it with the reservation for 24 hours.
- Sandbox, device, snapshot and agent-version-policy states use the enums in the [protos contract](protos-ownsand-api-contract.md#enums). Components must not compare free-form state strings.
- Members can inspect live host load and pause status before requesting a sandbox. Creation first looks for a matching running VM in an organization warm pool, then tries immediate placement. Members, API keys and delegated programs can provision up to 50 idle sandboxes per pool. Unclaimed inventory counts toward device limits and yields to caller requests. Callers can opt into a priority queue for up to 24 hours. A queued sandbox has no device or allocation.
- A sandbox stays on the device that created it for its whole life. OwnSand never moves a sandbox to another device. When a device goes offline, its non-terminal sandboxes change to `unreachable`; `deleted` and `failed` sandboxes keep their state. When the agent reconnects, the agent reports the actual state and the control plane reconciles the stored state with it.

### Long-lived sandboxes

OwnSand supports optional `max_ttl` and memory-state pause. VM runtimes disable memory-state pause by default. These general capabilities are needed by long-lived sandboxes, such as the agent sessions of [SandCrew](project-sandcrew.md) that run in SandRun dev sessions.

- Memory-state pause: a pause saves the VM memory state to the device disk and stops the VM, so a `PAUSED` sandbox holds only disk capacity (its disk and its memory state) and no vCPU or memory. A resume reserves vCPU and memory again on the same device, or fails with `unavailable`. A read error before the restore uses the saved state or changes the disk leaves the sandbox `PAUSED` for another attempt. An unrecoverable restore failure ends the sandbox with `RESTORE_FAILED`. The control plane and the [agent contract](cmds-ownsand-agent-foundation.md#memory-state-pause) own the rules.
- Paused sandboxes survive an agent restart, an agent update and a host reboot: the agent registers them again from their saved state.
- Optional `max_ttl` (implemented): a sandbox without `max_ttl` has no maximum lifetime.
- Windows guests support only `NONE`, so they cannot run sessions that require [outbound access](cmds-ownsand-agent-foundation.md#network-policy).

### Licensing and code sharing

- `cmds/ownsand-agent/` and `cmds/ownsand-guest/` use `FSL-1.1-ALv2` according to the [license contract](repository-license-contract.md). The device agent and the guest helper hold parts that a competing sandbox service would need. Every other OwnSand path uses Apache-2.0, including the CLI (`cmds/delino/`), the SDKs and the schemas, because external users import or install them.
- The CLI, the SDKs and the schemas must not import code from `cmds/ownsand-agent/` or `cmds/ownsand-guest/`. The agent and the guest helper can import each other. They share the Logs SDK bridge in `cmds/ownsand-agent/runtimelog/`. The signed release manifest reader in `cmds/ownsand-agent/releasemanifest/` uses FSL-1.1-ALv2. Other shared code lives in `protos/delino/ownsand/v1/`, `go/ownsand/`, `go/uuidv7/` or a root [shared internal Go package](repository-workflow-contract.md#shared-internal-go-packages).

### Billing

Status: recorded decisions. `ownsand-api` meters, reports and enforces usage and serves the `BillingService` RPCs; the console, the CLI and both SDKs implement the billing surfaces and the terminal billing errors. The control plane owns metering, reporting and enforcement, and the [protos contract](protos-ownsand-api-contract.md#billing) owns the RPC classification, the billing RPCs and the billing error reasons.

- Model: OwnSand organizations pay from prepaid credits that [Delino Accounts](project-accounts.md) keeps in shared billing accounts, according to the [billing contract](repository-billing-contract.md). Paddle is the payment provider and merchant of record. Each organization links to at most one billing account, and the billing account needs an active $10/month subscription for any billable use. OwnSand never calls Paddle and keeps no balance. The [SandRun project](project-sandrun.md), which uses the public API, pays as a normal OwnSand customer; billing changes nothing in SandRun.
- OwnSand charges for four meters only. It does not charge per device, per member or for sandbox runtime, and it has no free tier, starting credit or trial.

| Meter (stable ID)                          | Unit price                    | Measurement                                                                                                                                                                                                                                              |
| ------------------------------------------ | ----------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Relay egress (`ownsand.relay_egress`)      | 90 credits / GiB              | Wire bytes, framing included, that the relay sends out: toward the caller for exec output and file reads, and toward the agent for file writes.                                                                                                          |
| R2 snapshot storage (`ownsand.r2_storage`) | 30 credits / GiB-month        | Each new export includes a 24-hour minimum from its first 5-minute window. Sample the stored bytes every 5 minutes after that. Count byte-seconds. The price converts at 1 GiB-month = 730 GiB-hours.                                                    |
| Class A RPC (`ownsand.class_a_rpc`)        | 4,500 credits / million calls | Create, Delete, Update, Replace, Revoke, Remove, Pause, Resume, Export, Transfer and Enroll calls, `OpenSession`, `AuthorizeRelay` and every `Exec`, `AttachExec`, `ReadFile` and `WriteFile` call, also each `WriteFile` chunk and stream continuation. |
| Class B RPC (`ownsand.class_b_rpc`)        | 360 credits / million calls   | `Get*`, `List*` and `GetIceServers`.                                                                                                                                                                                                                     |

- A GiB is 2^30 bytes. The [protos contract](protos-ownsand-api-contract.md#billing) classifies every public RPC. Warm pool writes are Class A and reads are Class B. Internal inventory changes incur no RPC charge.
- Only authenticated public RPCs (a Logto access token or an API key; for `AgentService.Enroll`, its enrollment token) that end with an OK status are counted. Rejected calls are not billed. Not billed: the agent channel (`AgentService`, except `Enroll`), `RelayAgentService.Connect`, STUN, `GuestService`, the OwnSand `BillingService` and the RPCs that are not scoped to one organization (`CreateOrganization`, `ListOrganizations` and `AcceptInvitation`), which have no billing subject.
- Rounding (as the billing contract requires): calls, bytes and byte-seconds are counted exactly in each aligned 5-minute UTC window. The total of each (organization, meter, window) is rounded up (ceil) to a whole micro-USD once.
- Reporting: reported usage is never dropped, also for organizations that were unlinked or deleted.
- Non-payment: an organization is in non-payment when no billing account is linked, the linked billing account has no active subscription, or its balance is 0 or less.

| Phase     | Starts                                                     | Effect                                                                                                                                                                                                                                  |
| --------- | ---------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Blocked   | At once                                                    | Reject `CreateWarmPool`, increases in pool size, `CreateSandbox`, `ResumeSandbox`, `CreateSnapshot`, `ExportSnapshot`, `CreateTemplate`, `CreateEnrollmentToken` and `Enroll`. Exec, file operations, reads and deletions stay allowed. |
| Suspended | 3 days after the block starts, if non-payment continues    | Pause every `RUNNING` sandbox. Also reject `Exec`, `AttachExec`, `ReadFile`, `WriteFile`, `OpenSession` and `AuthorizeRelay`. Exported R2 snapshots are kept, and their storage keeps adding debt.                                      |
| Recovered | When the balance is above 0 and the subscription is active | Remove the block and the suspension. Automatically resume the sandboxes that billing paused, and only those.                                                                                                                            |

- Rejected RPCs fail with the Connect code `resource_exhausted` and an `ErrorDetail` billing reason: `BILLING_ACCOUNT_REQUIRED`, `BILLING_BLOCKED` or `BILLING_SUSPENDED`. The message includes the link `https://accounts.delino.io`. The SDKs and the CLI treat these reasons as terminal and never retry them.
- Billing RPCs and the billing link are never blocked or billed, so an organization can always recover.
- Billing-paused sandboxes resume only after Accounts confirms the recovery. Metering continues.
- Linking follows [shared product billing](repository-billing-contract.md#shared-product-billing). Use Delino Accounts to link and unlink. Unlink before transferring or deleting a team. After deletion, outstanding usage is reported, and the debt stays on the billing account.
- Surfaces: the console shows the billing account, balance and monthly usage to `owner` and `admin`, and the blocked or suspended banner to all members; the CLI has `delino ownsand billing status`. Payments, top-ups and billing account management stay on `https://accounts.delino.io`. The console shows its billing text in the selected language, as the [localization contract](repository-localization-contract.md) defines; the CLI output follows the [CLI contract](cmds-ownsand-cli-foundation.md). The console and CLI text show exact balances and costs in [credits](repository-billing-contract.md#credit-display).

### Repository rules that apply without change

- Account management links to `https://accounts.delino.io`. OwnSand builds no profile or account settings pages.
- Billing uses Delino Accounts according to the [billing contract](repository-billing-contract.md), as described in [Billing](#billing). OwnSand builds no payment or invoice pages.
- Logs use `log/slog` in Go. No log record or audit event contains secrets, tokens, API keys, exec commands, exec output or file contents.

### Deviations from repository defaults

- Program authentication with organization API keys, as described above.
- Sandbox disks, memory state, local snapshots and the locally built macOS and Windows base images stay on the device file system, not in Cloudflare R2. They are sandbox content that belongs to the device owner. Only an explicit snapshot export goes to R2, with signed URLs, according to the default.

### Platform and license constraints

- Linux hosts need KVM access for the microVM runtime. The Linux agent must run as root to launch Firecracker `v1.17.0` in a [per-VM jail](cmds-ownsand-agent-foundation.md#isolation). Reserve the documented numeric identities for the agent.
- macOS guests need an Apple silicon host. Virtualization.framework runs at most two macOS guests at the same time on one Mac. Linux guests do not count toward this limit.
- macOS and Windows guests use base images that the device builds with `ownsand-agent image build` ([agent contract](cmds-ownsand-agent-foundation.md#images)). Windows guests run only with network mode `NONE` in this version.
- Windows hosts need Hyper-V, which Windows 11 Pro, Enterprise and Education and Windows Server include. Windows 11 Home does not include Hyper-V.
- Delino does not distribute macOS or Windows images. Each device builds them locally from an Apple IPSW or from a Windows ISO that an admin supplies. The organization is responsible for the operating system license terms of its guests.

### Release and integration boundaries

The [agent contract](cmds-ownsand-agent-foundation.md#network-policy) defines guest networking. The [CLI contract](cmds-ownsand-cli-foundation.md#storage) delegates sign-in storage to `delino`.

- The release signing tool and the key custody process are recorded in the [agent contract](cmds-ownsand-agent-foundation.md#agent-updates), and the release of the agent and the CLI in the [workflow contract](repository-workflow-contract.md#binary-releases). The [signed Linux image](cmds-ownsand-linux-image.md) has its own release workflow. The workflow preserves existing revocations.
- The agent channel and relay connection require HTTP/2. Neither supports an HTTP/1.1-only proxy.
- The [TypeScript SDK](packages-ownsand-sdk-foundation.md#dependencies-and-integrations) and its bindings are private workspace packages outside the [npm release workflow](repository-workflow-contract.md#npm-packages).
- The protobuf code generation tool (buf with the Go and Connect plugins) and the Go protobuf and Connect runtimes are recorded in the [protos contract](protos-ownsand-api-contract.md#runtime-and-language). The device agent records `golang.org/x/sys`, its WebRTC library (`github.com/pion/webrtc/v4`), Firecracker, the hypervisor bindings for Virtualization.framework (`github.com/Code-Hex/vz/v3`) and Hyper-V sockets (`github.com/Microsoft/go-winio`; the Host Compute Service calls use `golang.org/x/sys/windows`) and its userspace network stack (`github.com/containers/gvisor-tap-vsock`) in the [agent contract](cmds-ownsand-agent-foundation.md#dependencies-and-integrations) and its data path section, and the Go SDK records the same WebRTC library in its [contract](packages-ownsand-sdk-foundation.md#dependencies-and-integrations). The TypeScript SDK bundles no WebRTC library ([SDK contract](packages-ownsand-sdk-foundation.md#runtime-and-language)). Each dependency needs owner approval and a [dependency security](repository-dependency-security-contract.md) review in the change that adds it.

## Change Policy

- Update this index and every affected domain contract together when component IDs, origins, ownership paths, the authentication exception, the data path or the licensing boundary change.
- Update the [protos contract](protos-ownsand-api-contract.md) before or with every RPC, message or enum change. Check the [SandRun project](project-sandrun.md), which consumes the public API, when a public RPC changes. Update the SDK, CLI and console contracts when a change affects their surface.
- Update [repository-auth-contract.md](repository-auth-contract.md) when the API key, enrollment token or device credential exception changes.
- Update [Billing](#billing) and the [protos contract](protos-ownsand-api-contract.md#billing) together when a price, a meter, the RPC classification or the enforcement changes. A price or meter change also updates the prices on the Prices and usage page in the [accounts-billing section of Delino Docs](apps-delino-docs-foundation.md#interfaces-and-contracts). A meter change also updates the [Delino Accounts protos contract](protos-accounts-api-contract.md#enums).
- Update the [documentation catalog](README.md) when contracts are added, renamed or removed.
- Update this index when the traffic placement changes.
- Update the root `AGENTS.md` only when development procedures, directory ownership or development rules change; follow the [instruction-update policy](README.md#instruction-update-policy).
- Record implementation status, validation results and unresolved limits in pull requests, Linear issues and CI logs/artifacts. Distinguish fixture, build and packaging checks from acceptance on real Linux, macOS and Windows devices.

## References

- [project-sandrun.md](project-sandrun.md): a consumer of the public API that runs GitHub Actions jobs and dev sessions on OwnSand devices.
- [project-sandcrew.md](project-sandcrew.md): a coding-agent session product on SandRun dev sessions that needs the long-lived sandbox capabilities.
- [repository-defaults.md](repository-defaults.md)
- [repository-auth-contract.md](repository-auth-contract.md)
- [repository-billing-contract.md](repository-billing-contract.md)
- [repository-dependency-security-contract.md](repository-dependency-security-contract.md)
- [repository-environment-contract.md](repository-environment-contract.md)
- [repository-license-contract.md](repository-license-contract.md)
- [repository-workflow-contract.md](repository-workflow-contract.md)
- [project-accounts.md](project-accounts.md)
- [protos-accounts-api-contract.md](protos-accounts-api-contract.md)
- [Cloudflare R2 pricing](https://developers.cloudflare.com/r2/pricing/)
- [project-template.md](project-template.md)
