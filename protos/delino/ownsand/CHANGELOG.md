# @delino/ownsand-protos

## 0.5.3

### Patch Changes

- 1bc50ae: Fail unfinished snapshot exports after seven days and clean up their uploaded parts. Bind upload URL requests to the attempt ID so a retry can use the same agent channel without interrupting other exports.

## 0.5.2

### Patch Changes

- 1d94d29: Let organization administrators approve remote device enrollment with a short-lived link and a terminal code.

## 0.5.1

### Patch Changes

- c2b47f0: Link OwnSand, SandRun, SandFlow and Gateway Cloud together in Delino Accounts. Existing links keep their payer. To add a missing service, link the organization again. If different accounts pay for the services, unlink the other account first. Directory organizations can no longer change billing through the OwnSand link RPCs. OwnSand checks active approvals in batches so a slow scan of individual organizations does not interrupt paid work.

## 0.5.0

### Minor Changes

- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.

### Patch Changes

- 5046ae2: Correct the schema comment about the billing phase of a stale billing status.

## 0.4.4

### Patch Changes

- c6f6154: Reset the limits revision to zero on new and existing removed-device tombstones.

  If your client discards responses with a lower `Device.limits_revision`, update it before upgrading the server. Treat a `REMOVED` response as newer than any active revision for the same device, even when the cached revision is greater than zero. Compare revisions only between active responses for the same device.

## 0.4.3

### Patch Changes

- ac26e4d: When no device can run a new sandbox now, `CreateSandbox` marks its `unavailable` error with the placement failure reason `NO_DEVICE_AVAILABLE`, so a caller can tell that the request created no sandbox. The code, the message and the retry behavior do not change.
- 921956e: OwnSand suspends an organization immediately when it removes another billing link less than 30 days after the last removal. The first unlink still gives a paying organization 72 hours to link a paying account, and an ownership transfer follows the same rule.

## 0.4.2

### Patch Changes

- db3ea64: Reword unclear doc comments and an error message of the OwnSand and SandRun SDKs and schemas.

## 0.4.1

### Patch Changes

- acbbff1: Place new sandboxes using available host memory, CPU usage and local admission settings. Bind device enrollment to the selected organization.

## 0.4.0

### Minor Changes

- c594c56: Add `AgentVersionPolicy.revision`, an ordering token that the control plane increments when it changes the agent version policy, so the console keeps a newer policy with the same update time when a delayed save response arrives.

## 0.3.0

### Minor Changes

- ae8ea91: Pause a sandbox to the device disk. On a device that offers it, `PauseSandbox` saves the memory of the sandbox and stops its VM. The paused sandbox then uses no vCPU and no memory of the device, does not block an agent update, and is still `PAUSED` after the agent restarts. Its disk allocation includes the saved memory. `ResumeSandbox` reserves the vCPUs and memory again and fails with `unavailable` when the device has no room; the sandbox then stays paused. A saved state that cannot be restored ends the sandbox with the new end reason `RESTORE_FAILED`. The billing suspension uses the same pause. The agent offers the pause with `OWNSAND_AGENT_MEMORY_STATE_PAUSE=true`; it is off by default.

## 0.2.0

### Minor Changes

- 2a3f37f: Accept a sandbox create without `max_ttl`. The sandbox then has no maximum lifetime and ends only by a delete, its `idle_ttl`, a device removal, an organization deletion or a failure. `idle_ttl` stays required and is at most 7 days without `max_ttl`. The control plane places such a sandbox only on a device whose agent supports it. A sandbox without `max_ttl` can hold a pending agent update until it ends.

## 0.1.0

### Minor Changes

- ea7382b: Add `Device.limits_revision`, an ordering token that the control plane increments when it changes the device limits, so the console keeps newer limits that a read observed when a delayed save response arrives.

## 0.0.1

### Patch Changes

- 44d03d9: Show the exact allocated vCPUs of a device, including totals above 2147483647, from the new 64-bit allocation field, and fall back to the 32-bit count when the server does not send it.
- 75c3fbb: The OwnSand API adds the strict `ReplaceDeviceLimits` RPC. It replaces all four limits together, requires all four fields, and preserves an explicit zero for vCPU, memory, or disk.

  The `ownsand device set-limits` command and the console's device settings use this RPC to save limits. The console reports missing limits before sending a request. The generated TypeScript bindings expose `ReplaceDeviceLimits` on `DeviceService`.

- 07abef3: Keep an OwnSand billing unlink confirmation tied to the linked account selected when the dialog opens. The OwnSand protocol bindings add the optional expected billing account ID on the unlink request and the billing account ID on the owner view.
- 142a930: Serve the relay host `ownsand-relay.api.delino.io` next to `ownsand.api.delino.io` from the same deployment. `AuthorizeRelay` returns the new `relay_origin` field from the `RELAY_ORIGIN` setting, so that callers send their relay streams to the relay host, which has no HTTP proxy. The default STUN URL is now `stun:ownsand-relay.api.delino.io:3478`.
- c42fe18: Keep the billing pause mark while an automatic resume may still finish. Return a retryable error for a caller pause until the control plane receives and reconciles completion from the device.
- 52008fa: Add the additive `int64` fields `DeviceAllocation.vcpu_total_count` (tag 5, with explicit presence) and `Device.effective_vcpu_limit_count` (tag 16) to the generated TypeScript bindings. They carry the exact allocated vCPUs and the exact effective vCPU limit; the `int32` fields `vcpu_count` and `effective_vcpu_limit` stay, capped at 2147483647.
- 24b35f9: `ownsand device set-limits` preserves the vCPU overcommit percentage in effect when the API writes the new limits if you omit `--vcpu-overcommit`. Deploy the API before publishing the CLI so both support preservation.
- 5f7de2d: Add an organization-scoped OwnSand lookup for a committed sandbox. SandRun uses it to clean up a sandbox whose create response was lost before billing became restricted.
