# Troubleshooting

Find your message or symptom and apply the fix. Start with these commands:

- On the device: `ownsand-agent status`, as root or administrator. Then read the [agent log](/guide/ownsand/agent#files).
- On your computer: run the CLI command again with `--verbose`.

## Enrollment {#enrollment}

| Message                                                             | Cause and fix                                                                                                                                                                  |
| ------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `invalid enrollment token`                                          | The token is incorrect, expired, revoked or already used. Create a new one                                                                                                     |
| `the enrollment token is empty`                                     | You pressed Enter without a token, or the token file is empty                                                                                                                  |
| `enrollment link expired or closed. Run ownsand-agent enroll again` | The link was not approved within 10 minutes, or it is no longer available. Run the command again and approve the new link                                                      |
| `this device is already enrolled; run ... reset first`              | The machine belongs to an organization. Remove it there, and [reset the device](/guide/ownsand/manage-devices#reset)                                                           |
| `billing account required` or `billing blocked`                     | The organization cannot add devices right now. See [Billing](#billing)                                                                                                         |
| `enrollment timed out`, `connection refused` or `no such host`      | The device cannot reach `ownsand-relay.api.delino.io` on TCP port 443. Check the [firewall](/guide/ownsand/networking#firewall), and run the command again with the same token |
| `permission denied` for the state directory                         | Run the command as root or administrator                                                                                                                                       |

## Device is offline {#offline}

1. Check that the service is running. Use the commands for [Linux](/guide/ownsand/linux-devices#service), [macOS](/guide/ownsand/macos-devices#service) or [Windows](/guide/ownsand/windows-devices#service).
2. Read the end of the log.

| Log message or symptom                         | Cause and fix                                                                                                                                               |
| ---------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is not enrolled`                   | The enrollment is missing, or the device was removed. The service stops with code 3. Enroll it, and start the service                                       |
| `open state directory failed`                  | The agent cannot use its data directory. Check that it is on an available disk, and that only root or administrators own it                                 |
| `sandbox runtime unavailable`                  | Read the `error` field of the message. If you set `OWNSAND_AGENT_RUNTIME`, remove it, and install the service again                                         |
| `invalid OWNSAND_AGENT_LOG_LEVEL`              | Use `debug`, `info`, `warn` or `error`, and install the service again                                                                                       |
| Connection errors that repeat                  | A firewall blocks TCP port 443, or a proxy does not support HTTP/2 from end to end                                                                          |
| The device connects and disconnects repeatedly | Two machines may have the same identity, for example after you copied a disk. [Reset](/guide/ownsand/manage-devices#reset) one of them, and enroll it again |
| The device is a laptop or a Mac that sleeps    | Turn off sleep                                                                                                                                              |

## Device checks {#device-checks}

`ownsand-agent status` lists the checks of the device. A `failed` check limits which sandboxes the device can run.

| Check                        | Device  | Fix                                                                                                                                                                        |
| ---------------------------- | ------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `kvm-access`                 | Linux   | `/dev/kvm` does not exist or is not accessible. Enable virtualization in the firmware, or nested virtualization in a cloud. Make sure that the KVM kernel module is loaded |
| `firecracker-binary`         | Linux   | Install Firecracker `v1.17.0` in a directory on the `PATH` of the service, such as `/usr/local/bin`                                                                        |
| `firecracker-jail`           | Linux   | The agent cannot isolate Firecracker. Run the service as root with all its capabilities, as the [supplied service definition](/guide/ownsand/linux-devices#service) does   |
| `outbound-network`           | Linux   | Install the programs named in the check's detail (`ip` or `nft`), and run the service as root. Sandboxes with the network mode `none` still work                           |
| `linux-base-image`           | All     | Run `ownsand-agent image install`, or copy your own `vmlinux` and `rootfs.ext4` into the [image directory](/guide/ownsand/base-images#linux-image)                         |
| `virtualization-framework`   | macOS   | The Mac cannot start virtual machines, for example because it is a virtual machine itself                                                                                  |
| `virtualization-entitlement` | macOS   | The signature of the agent is missing or changed. Install the original file from the release again                                                                         |
| `macos-base-image`           | macOS   | Needed only for macOS sandboxes. [Build the image](/guide/ownsand/macos-devices#macos-base-image)                                                                          |
| `hyper-v`                    | Windows | Enable Hyper-V and restart the computer. Run the agent as a service or in an elevated prompt                                                                               |
| `windows-base-image`         | Windows | Needed only for Windows sandboxes. [Build the image](/guide/ownsand/windows-devices#windows-base-image)                                                                    |

If the status shows `Capabilities: unknown`, the running agent has not connected yet.

## No device can run the sandbox {#placement-errors}

The message starts with `no device can run the sandbox:` and ends with a reason. If you have more than one device, the message still shows only one reason.

These reasons have the code `failed_precondition`. Change the request or the device:

| Reason                                                                                                                                                              | Fix                                                                                                       |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| `no enrolled device`                                                                                                                                                | Add a device                                                                                              |
| `the request has more vCPUs than the device vCPU limit`, `the request needs more memory than the device limit`, `the request needs more disk than the device limit` | Request less, or increase the [limits](/guide/ownsand/manage-devices#limits). A new device's limits are 0 |
| `the device has not built the base image`                                                                                                                           | Install the base image on the device                                                                      |
| `the device does not support the guest OS`, `the device does not support macOS guests`                                                                              | Use a device from the [list of supported devices](/guide/ownsand), or fix a failed check                  |
| `the request needs more disk than a Hyper-V Linux guest supports`, `the request needs more disk than a Hyper-V Windows guest supports`                              | Request a smaller disk. On a Windows device, a Linux sandbox's disk can be at most 2040 GiB               |
| `the device cannot provide outbound networking`                                                                                                                     | Fix the `outbound-network` check, or use `--network none`                                                 |
| `Windows guests require NONE networking`                                                                                                                            | Use `--network none`                                                                                      |
| `macOS guests need an Apple silicon Mac`                                                                                                                            | Use a Mac device                                                                                          |
| `host OS does not match`, `architecture does not match`                                                                                                             | Change `--os` or `--arch`                                                                                 |
| `the snapshot is not on this device and is not exported`                                                                                                            | Export the snapshot, or remove `--device`                                                                 |
| `the snapshot needs a device with the same OS and architecture`                                                                                                     | Use a device like the original one                                                                        |
| `the device does not support the snapshot's macOS hardware model`                                                                                                   | Use the original Mac, or make the snapshot on the other Mac                                               |
| `the device lacks the virtualization entitlement`                                                                                                                   | Install the original agent for macOS again                                                                |

These reasons have the code `unavailable`. Try again later:

| Reason                                                                                                                               | Fix                                                                                                                                                                |
| ------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `the device is offline`                                                                                                              | See [Device is offline](#offline)                                                                                                                                  |
| `the device paused new work`                                                                                                         | New work is paused locally on the device (for example, from a local desktop app such as Lino). Resume it on that device when it is ready to accept sandboxes again |
| `running sandboxes hold the vCPU capacity`, `running sandboxes hold the memory capacity`, `running sandboxes hold the disk capacity` | Wait, or delete sandboxes. Paused sandboxes also use capacity                                                                                                      |
| `the device does not have enough free disk space`                                                                                    | Delete snapshots, or free up space on the device's disk                                                                                                            |
| `the host has insufficient available memory`                                                                                         | The computer has less free memory than the sandbox needs. Close programs on the device, or request less memory                                                     |
| `the device already runs two macOS guests`                                                                                           | Wait, or delete a macOS sandbox                                                                                                                                    |
| `a running sandbox uses the macOS machine identifier of the snapshot`                                                                | Only one macOS sandbox from the same original can run at a time. Wait, or delete the other one                                                                     |
| `the device has not reported its capabilities`                                                                                       | The agent has only just connected. Try again in a minute                                                                                                           |
| `the device is draining for an agent update`, `the device is installing an agent update`, `the device runs a revoked agent version`  | Wait until the current sandboxes end and the [update](/guide/ownsand/manage-devices#updates) is installed                                                          |

The error `device not found` means that `--device` names a device that does not exist in this organization.

## Sandbox ends with "Create failed" {#create-failed}

OwnSand does not send the cause to the console or the CLI. Search the agent log for `sandbox create failed` and the sandbox ID. On a Linux device:

```sh
sudo journalctl -u ownsand-agent | grep 'sandbox create failed' | tail
```

Common causes:

- **The disk is too small.** The log contains `the Linux base image needs at least` or `the snapshot disk needs at least`, and the size. Request a larger disk. For a macOS or Windows sandbox, compare the disk size with the size of the image.
- **The guest does not answer.** The sandbox stays in the creating state for a while, then fails. In your own Linux image, check that `/sbin/init` is the guest helper, that the helper is a static executable for the device's architecture, and that the image has no partition table.
- **The jail cannot be set up.** On Linux, the state directory is on a file system mounted with `noexec` or `nodev`, or Firecracker is not a static executable. See [Firecracker jail](/guide/ownsand/linux-devices#jail).
- **The network cannot start.** On Linux, an interface on the device uses an address in `172.30.0.0/16`, or `nft` reported an error. Test with `--network none`.
- **The device has no free disk space or a limit changed.** Check free disk space and device limits.
- **The download of an exported snapshot failed.** Check that the device can reach `*.r2.cloudflarestorage.com`.

## Sandbox ends unexpectedly {#ended}

| Reason                 | Cause and fix                                                                                                                           |
| ---------------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| **Idle TTL ended**     | No command ran and no file was copied. A background process does not count. Use a longer idle TTL, or keep a command running            |
| **Maximum TTL ended**  | The sandbox reached its age limit. Paused time counts                                                                                   |
| **Lost on the device** | The agent or the device restarted, an operating system update restarted the computer, or the system in the sandbox crashed or shut down |
| **Device removed**     | An admin removed the device                                                                                                             |

## Commands and files {#operations}

| Message                                                                                                       | Cause and fix                                                                                                                                            |
| ------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the command could not start (program-not-found)`                                                             | The program does not exist in the sandbox or is not on the `PATH`. The small Linux image has only BusyBox                                                |
| `program interpreter is not available`                                                                        | The program needs shared libraries or an interpreter that the image does not have. Use a [larger image](/guide/ownsand/larger-linux-image)               |
| `the command could not start (permission-denied)`                                                             | The file is not executable. Set the mode with `file write --mode 0755`                                                                                   |
| `sandbox is not in a state that allows this request`                                                          | The sandbox is paused or ending. If it is paused, resume it                                                                                              |
| `Sandbox <id> is paused; waiting until it resumes. ...`                                                       | `sandbox exec` waits for a paused sandbox. Resume the sandbox, or press Ctrl+C                                                                           |
| `operation expired, or the caller's clock may be behind`, `operation ID is more than 5 minutes in the future` | Your computer's clock and the device's clock differ. Your computer's clock can be at most 15 minutes behind or 5 minutes ahead. Correct the time on both |
| `write: parent directory does not exist`                                                                      | Create the directory with a command first                                                                                                                |
| `write: target is a directory`                                                                                | Give the full path of the file, not of the directory                                                                                                     |
| `read: path is not a regular file`                                                                            | Pack a directory with `tar`, and read the archive                                                                                                        |
| `no space left on the guest disk`                                                                             | Delete files, or create a sandbox with a larger disk. A read also needs space for a copy                                                                 |
| `warning: output was lost`                                                                                    | The command wrote more output than the connection could transfer. Write it to a file                                                                     |
| `data path: ...` and exit status 255                                                                          | The connection failed. Before you run the command again, check in the sandbox whether it already ran                                                     |
| Each command starts after about 10 seconds                                                                    | The direct connection fails first, and only then is the relay used. Allow UDP, or set `OWNSAND_TRANSPORT=relay`                                          |

## Pause, resume, snapshots and templates {#snapshots}

| Message                                                                                                  | Cause and fix                                                                        |
| -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| `the agent did not confirm the sandbox command`, `the agent did not confirm the requested sandbox state` | The device did not answer within 60 seconds. Check the sandbox's state and try again |
| `the sandbox's device is offline`, `the sandbox's device has no live agent channel`                      | See [Device is offline](#offline)                                                    |
| `PauseSandbox is not allowed in state ...`, and similar messages                                         | The sandbox is not running or paused                                                 |
| `only a ready snapshot can be exported`, `only a ready snapshot can back a template`                     | Wait until the snapshot is ready. If it failed, take a new one                       |
| `a template references the snapshot`                                                                     | Delete the template first                                                            |
| `a template with this name already exists`                                                               | Use another name                                                                     |
| `no device that holds the snapshot has a live agent channel`                                             | The device with the snapshot is offline                                              |
| `invalid resources.disk_gib: must be at least the snapshot's disk size`                                  | Request a larger disk                                                                |

## Access {#access}

| Message                                                    | Cause and fix                                                                                                                             |
| ---------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'delino login' or set OWNSAND_API_KEY` | Set [`OWNSAND_API_KEY`](/guide/ownsand/cli#sign-in)                                                                                       |
| `this command needs an organization`                       | Set `OWNSAND_ORG`, or use `--org`                                                                                                         |
| `invalid organization_id: must be a canonical UUID v7`     | Copy the organization ID from **Settings**. The name of the organization does not work                                                    |
| `unauthenticated: invalid API key`                         | The key is incorrect or revoked. OwnSand revokes a personal key when its owner leaves the organization                                    |
| `not_found: organization not found`                        | The key belongs to a different organization than the one in `OWNSAND_ORG`, or the owner of a personal key no longer has access to OwnSand |
| `permission_denied: API keys cannot perform this action`   | The command needs a signed-in user. Use the console                                                                                       |
| `rate limit exceeded`                                      | Too many invalid requests, or requests sent too fast. Wait and check the key                                                              |

## Billing {#billing}

| Message                    | Cause                                                                                                             | Effect                                                                                                                                                            |
| -------------------------- | ----------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `billing account required` | No billing account is linked                                                                                      | You cannot create or resume sandboxes, create warm pools or increase their target counts, create snapshots, templates or tokens, export snapshots, or add devices |
| `billing blocked`          | The subscription is not active, or the balance is 0 or less                                                       | The same effect                                                                                                                                                   |
| `billing suspended`        | One of these causes lasted for 3 days, or a billing link was removed less than 30 days after the previous removal | OwnSand also pauses running sandboxes, and rejects commands and file operations                                                                                   |

In [Delino Accounts](https://accounts.delino.io), link the organization or renew the subscription and top up the credit. OwnSand picks up the change after about a minute. It then resumes the sandboxes that it paused, unless they have reached their maximum TTL. Reads and deletions always work. Do not retry a rejected request until billing is fixed.

`delino ownsand billing status` shows the current state.

## Get help

If you cannot solve the problem, open an issue in [the GitHub repository](https://github.com/delinoio/mono/issues). Include the agent and operating system versions, the message, and the ID of the sandbox or device. Do not include API keys or enrollment tokens.
