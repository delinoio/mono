# Sandboxes

A sandbox is a virtual machine on one of your devices. Everyone with [access to OwnSand](/guide/ownsand/organizations#roles), and every API key of the organization, can create sandboxes, and can use and delete the organization's sandboxes. The sandboxes that [SandRun](/guide/sandrun) creates are not visible to them, but they use capacity on the same devices.

## Create a sandbox {#create}

You need a device that is online, has its limits set, and has the base image, snapshot or template that you want to use.

### In the console

1. Open **Sandboxes** and select **Create sandbox**.
2. Choose the **Source**: a base image, a template or a snapshot.
3. Change the resources, time limits, network and device as needed. The form starts with 2 vCPUs, 4096 MiB of memory, 20 GiB of disk, an idle TTL of 60 minutes, a maximum TTL of 24 hours and outbound network access.
4. Select **Create**. The new sandbox shows **Creating**, and then **Running**.

### With the CLI

```sh
delino ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

The command waits until the sandbox is running. If the sandbox fails, the command ends with status 1. To return without waiting, use `--wait=false`.

In a script, use the JSON output:

```bash
sandbox_id="$(delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --output json | jq -r .sandbox_id)"
```

## Create options {#options}

| Option         | CLI flags                               | Required | Rules                                                                                                             |
| -------------- | --------------------------------------- | -------- | ----------------------------------------------------------------------------------------------------------------- |
| Source         | `--image`, `--template` or `--snapshot` | yes      | Exactly one. `--image` is `linux`, `macos` or `windows`                                                           |
| vCPUs          | `--vcpu`                                | yes      | At least 1, and at most the device's vCPU limit                                                                   |
| Memory         | `--memory`                              | yes      | In MiB                                                                                                            |
| Disk           | `--disk`                                | yes      | In GiB. At least the size of the base image or the snapshot disk                                                  |
| Idle TTL       | `--idle-ttl`                            | yes      | Not longer than the maximum TTL. Without a maximum TTL, at most 7 days                                            |
| Maximum TTL    | `--max-ttl`                             | no       | At most 7 days (`7d` or `168h`). Without it, the sandbox has [no maximum lifetime](#no-maximum-ttl)               |
| Priority       | `--priority`                            | no       | `high`, `normal` (default) or `low`. Queued requests with a higher priority start first. CLI and SDK only         |
| Queue wait     | `--max-queue-wait`                      | no       | How long to wait for capacity, at most `24h`. Without it, only immediate placement is attempted. CLI and SDK only |
| Network        | `--network`                             | no       | `outbound` (default) or `none`. Windows sandboxes need `none`                                                     |
| Device         | `--device`                              | no       | ID of the device to use                                                                                           |
| Device filters | `--os`, `--arch`                        | no       | `linux`, `macos` or `windows`, and `amd64` or `arm64`                                                             |
| Labels         | `--label <key>=<value>`                 | no       | At most 32. A key has 1 to 63 bytes, a value has at most 255 bytes                                                |

The CLI accepts durations such as `90s`, `30m`, `8h` and `7d`. Priority (`--priority`) and queue wait (`--max-queue-wait`) are CLI and SDK options and are not shown in the console **Create a sandbox** dialog.

**Warning:** Do not put secrets in labels. All members and API keys can read them.

After you create a sandbox, you cannot change its resources, time limits, network or labels. The CLI cannot filter by label. In the console, the search on the **Sandboxes** page also covers labels.

## How OwnSand selects a device {#placement}

Before cold placement, `CreateSandbox` first checks for a matching running VM in an organization warm pool. If none matches, OwnSand selects a device for cold placement.

Without `--device`, OwnSand considers every device that:

- is online, and matches the filters,
- can run the operating system of the sandbox, and has the source,
- supports outbound access, if the sandbox needs it,
- has enough free vCPUs, memory and disk within its limits, and enough free disk space and available memory on the computer.

From these devices, OwnSand selects the least busy one. For each device, it takes the highest of these values: the share of each limit in use, and the CPU and memory use of the computer. It selects the device where this value is lowest. For a snapshot with memory state, the device that can restore the memory comes first. With `--device`, OwnSand applies the same rules to that device only.

If no device fits now but one could later, an immediate placement returns `unavailable`. If no device can ever fit, the code is `failed_precondition`. The message gives the reason, and [Troubleshooting](/guide/ownsand/troubleshooting#placement-errors) lists all reasons.

With a maximum queue wait, a transient capacity shortage puts the sandbox in the **Queued** state instead of returning `unavailable`. A queued sandbox holds no device capacity. OwnSand starts queued sandboxes in priority order (`high`, `normal` or `low`; the default is `normal`) and oldest first within the same priority. It ends the sandbox with **Queue wait expired** (`queue-expired`) when the maximum queue wait ends. If the maximum TTL ends first, it ends the sandbox with **Maximum TTL ended** (`max-ttl-expired`). Deleting a queued sandbox ends it with **Canceled** (`canceled`).

## States {#states}

| Console         | CLI                         | Meaning                                                                                          |
| --------------- | --------------------------- | ------------------------------------------------------------------------------------------------ |
| **Queued**      | `SANDBOX_STATE_QUEUED`      | The sandbox waits for a device. It holds no device capacity                                      |
| **Creating**    | `SANDBOX_STATE_CREATING`    | The device is preparing the disk and starting the virtual machine                                |
| **Running**     | `SANDBOX_STATE_RUNNING`     | The sandbox accepts commands and file operations                                                 |
| **Paused**      | `SANDBOX_STATE_PAUSED`      | The virtual machine is stopped, and its memory is kept                                           |
| **Deleting**    | `SANDBOX_STATE_DELETING`    | The device is deleting the sandbox                                                               |
| **Deleted**     | `SANDBOX_STATE_DELETED`     | The sandbox ended. Its disk is gone                                                              |
| **Failed**      | `SANDBOX_STATE_FAILED`      | The sandbox did not start, or the device lost it. Its disk is gone                               |
| **Unreachable** | `SANDBOX_STATE_UNREACHABLE` | The device is offline. OwnSand also shows the last known state. The sandbox may still be running |

The console and `delino ownsand sandbox list` hide deleted and failed sandboxes. To see them, select **Show ended sandboxes** or use `--include-ended`. OwnSand keeps the record of an ended sandbox for 30 days.

A deleted or failed sandbox has one of these reasons:

| Console                  | CLI                    | Cause                                                               |
| ------------------------ | ---------------------- | ------------------------------------------------------------------- |
| **Deleted by a caller**  | `deleted-by-caller`    | A person or a program deleted it                                    |
| **Idle TTL ended**       | `idle-ttl-expired`     | There was no activity for the length of the idle TTL                |
| **Maximum TTL ended**    | `max-ttl-expired`      | It reached its maximum age                                          |
| **Device removed**       | `device-removed`       | The device was removed from the organization                        |
| **Organization deleted** | `organization-deleted` | The organization was deleted                                        |
| **Create failed**        | `create-failed`        | The device could not start it                                       |
| **Lost on the device**   | `lost-on-device`       | The agent or the computer restarted, or the virtual machine stopped |
| **Restore failed**       | `restore-failed`       | The saved memory state could not be restored on resume              |
| **Queue wait expired**   | `queue-expired`        | The request waited longer than its maximum queue wait               |
| **Canceled**             | `canceled`             | A person or a program deleted the queued sandbox before it started  |

`sandbox list` shows the short names from the table. `sandbox get` and the JSON output show the full names, such as `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`.

## Time limits {#time-limits}

The **maximum TTL** starts when the sandbox is created and keeps running while the sandbox is paused.

The **idle TTL** restarts each time:

- a command starts or ends,
- a file is read or written,
- the sandbox is resumed.

While a command runs, the sandbox is not idle, even if the command prints nothing. A process left in the background does not count once its command has ended. The idle TTL does not run while the sandbox is paused.

### Sandboxes without a maximum TTL {#no-maximum-ttl}

To create a sandbox without a maximum lifetime, omit `--max-ttl` in the CLI, or select **No maximum TTL** in the console. The sandbox ends when you delete it, when its idle TTL ends, when its device or its organization is removed, or when it fails. The console shows **No limit** for its maximum TTL.

- An idle TTL is required, and it can be at most 7 days.
- The CLI rejects an empty or zero `--max-ttl`, so a missing shell variable does not remove the limit.
- Such a sandbox can delay an [agent update](/guide/ownsand/manage-devices#updates), because the agent installs an update only when no sandbox exists.

The device enforces all time limits, even when it has no connection to OwnSand. You cannot extend them. To keep your work longer, copy the files out or take a [snapshot](/guide/ownsand/snapshots-and-templates) before the sandbox ends.

## Pause and resume {#pause}

Pausing stops the virtual machine's processors. The memory and all processes are kept, and the processes continue when you resume the sandbox.

```sh
delino ownsand sandbox pause <sandbox-id>
delino ownsand sandbox resume <sandbox-id>
```

In the console, open the sandbox and select **Pause** or **Resume**.

- By default, a paused sandbox keeps its vCPUs, memory and disk. It does not survive an agent or device restart.
- File operations fail while the sandbox is paused. A command that you start with [`sandbox exec`](/guide/ownsand/commands-and-files#run-a-command) waits until the sandbox resumes.
- Pausing or resuming waits up to 60 seconds for the device. After an `unavailable` error, check the sandbox's state before you try again, because the device may still finish the operation.

### Save memory to disk (experimental)

This option has not passed full verification on any native runtime. To try it, set [`OWNSAND_AGENT_MEMORY_STATE_PAUSE=true`](/guide/ownsand/agent#environment-variables) and check that the device passes `memory-state-pause` for the runtime. The setting alone does not guarantee a saved state.

When the agent saves the state and stops the VM, the sandbox releases its vCPUs and memory. It reserves extra disk equal to its memory rounded up to whole GiB. If there is not enough disk, the pause fails with `resource_exhausted` and the sandbox keeps running.

A complete saved state survives an agent restart, agent update or device reboot. It is not a backup. The maximum TTL still applies. After a restart, processes can continue on resume, but you cannot reattach to the old commands and they no longer prevent idle expiry.

Resume needs the original device and enough free vCPUs and memory. If the device is offline, busy or installing an update, wait and retry. If the VM cannot restore the saved state, the sandbox ends with `RESTORE_FAILED` instead of starting with an empty memory state.

## Delete a sandbox {#delete}

```sh
delino ownsand sandbox delete <sandbox-id>
```

In the console, open the sandbox, select **Delete**, and then **Delete sandbox**. The device deletes the disk. Snapshots of the sandbox are kept.

If the device is offline, OwnSand keeps the request and deletes the sandbox when the device reconnects. Delete sandboxes that you do not need, because an idle sandbox uses capacity until its idle TTL ends.

## Next steps

- [Commands and files](/guide/ownsand/commands-and-files): work in the sandbox.
- [Snapshots and templates](/guide/ownsand/snapshots-and-templates): start from a prepared disk.
