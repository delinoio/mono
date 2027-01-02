# Manage devices

The owner and OwnSand [admins](/guide/ownsand/organizations#roles) can set a device's limits, control its updates and remove it. Everyone with access to OwnSand can see the devices.

## Device states

The device list in the console and `delino ownsand device list` show these states:

| State   | Meaning                                                                                         |
| ------- | ----------------------------------------------------------------------------------------------- |
| Online  | The agent is connected. The device can receive sandboxes if its limits allow it                 |
| Offline | The agent is not connected. Its sandboxes show as **Unreachable**, and it gets no new sandboxes |
| Removed | The device was removed from the organization                                                    |

OwnSand marks a device as offline when its connection closes, or 45 seconds after the last message from the agent. The device page also shows the capacity of the host, its supported guest operating systems and the time of the last contact. `delino ownsand device list` and `delino ownsand device get` also show live host load (`CPU_BUSY`, `AVAILABLE_MEMORY`) and whether new work is paused locally (`NEW_WORK_PAUSED`).

When a device is offline, its sandboxes can continue to run. The agent enforces their time limits even without a connection. When the device reconnects, OwnSand shows the actual state of each sandbox.

## Set limits {#limits}

The limits are the total resources that all sandboxes on the device can use together. A new device's limits are 0, so it runs no sandboxes.

1. In the console, open **Devices** and select the device.
2. In **Limits**, change the values.
3. Select **Save limits**.

| Limit                  | Meaning                                                                              |
| ---------------------- | ------------------------------------------------------------------------------------ |
| **vCPU limit**         | Total vCPUs. One sandbox can never have more vCPUs than this value                   |
| **Memory limit (MiB)** | Total memory                                                                         |
| **Disk limit (GiB)**   | Total disk size of the sandboxes                                                     |
| **vCPU overcommit**    | 100% to 400% in steps of 25%. OwnSand can allocate this percentage of the vCPU limit |

- Choose limits that leave memory and disk for the operating system of the device. OwnSand does not compare your limits with the host's capacity.
- Snapshots and base images do not count toward the disk limit, but they take up disk space. In addition to the limit, OwnSand checks the free disk space that the device reports.
- Use overcommit when sandboxes are idle most of the time, for example for coding agents that wait for a model. You cannot overcommit memory or disk.
- You can set a limit below the current usage. Existing sandboxes continue, and the device gets no new sandboxes until enough capacity is free.
- Sandboxes use capacity while they are creating, running, paused or deleting. A paused sandbox keeps its vCPUs and memory unless the agent [saves its memory to disk](/guide/ownsand/sandboxes#pause). Unclaimed warm pool sandboxes also count toward device limits and yield to ordinary workloads.

## Drain a device {#drain}

The console and CLI have no remote switch to disable a device (local desktop apps, such as Lino, can pause new work locally on the device). To stop new sandboxes remotely, set the limits to 0:

1. Write down the current limits.
2. Set the vCPU, memory and disk limits to `0`, and save them. New sandboxes go to other devices.
3. Wait until the sandboxes end, or delete them. Filter the sandbox list by device to see them. The list does not show the sandboxes that SandRun creates. Wait for them to end, or cancel their work in SandRun.
4. Do the maintenance work.
5. Set the limits back to the old values.

**Warning:** Stopping or restarting the agent, or restarting the computer, ends all sandboxes except paused ones with a [complete saved memory state](/guide/ownsand/sandboxes#pause). Lost sandboxes show as **Failed** with the reason **Lost on the device**. Snapshots are kept.

## Update the agent {#updates}

The agent can update itself. It downloads a signed release, checks the signature and the hash, and installs the release when the device is idle. A sandbox blocks the update unless it is paused with a complete saved memory state. Snapshot transfers and restores also block installation. Then the service starts the new version.

The organization's policy decides which version the devices get. An owner or admin can change it in **Settings** → **General & Policy** → **Agent version policy**:

| Update mode                    | Effect                                                                                                            |
| ------------------------------ | ----------------------------------------------------------------------------------------------------------------- |
| **Follow the default version** | Devices install the default version that OwnSand selects. This is the default. It never installs an older version |
| **Pin a version**              | Devices install the version that you enter, even if it is older                                                   |
| **Hold updates**               | Devices keep their version                                                                                        |

The default version can be older than the newest release on GitHub. If a version is revoked for security reasons, devices with this version get the default version in every mode.

The device list shows the update state next to the agent version:

| State                                 | Meaning                                                                                |
| ------------------------------------- | -------------------------------------------------------------------------------------- |
| **Up to date**                        | No update is needed                                                                    |
| **Downloading**                       | The agent is downloading and checking the release                                      |
| **Waiting for idle**                  | The update is ready. The agent installs it when the device is idle                     |
| **Installing**                        | The agent is installing the update. The device gets no sandboxes during this time      |
| **Update failed**                     | The download, the check or the installation failed. The agent log has the cause        |
| **Revoked version, waiting for idle** | The version is revoked. The device gets no new sandboxes until the update is installed |

If a device has been waiting for idle for more than 24 hours, OwnSand sends it no new sandboxes until the update is installed. Sandboxes with a maximum TTL end in at most 7 days. A sandbox [without a maximum TTL](/guide/ownsand/sandboxes#no-maximum-ttl) can delay the update for longer. Delete it to let the agent install the update.

### Install a version yourself

On Linux and macOS, you can replace the executable. First, [drain the device](#drain). Then download the release, check its hash as you did for the first installation, and run:

```sh
sudo install -m 0755 <downloaded-file> /usr/local/bin/ownsand-agent
```

Restart the service with the command for [Linux](/guide/ownsand/linux-devices#service) or [macOS](/guide/ownsand/macos-devices#service). The device stays enrolled and keeps its images and snapshots.

On Windows, the service runs its own copy of the agent. Install the service again with the new file. In PowerShell as administrator:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
.\ownsand-agent.exe service install
sc.exe start ownsand-agent
```

If you use the agent's [environment variables](/guide/ownsand/agent#environment-variables), set them again before `service install`.

## Remove a device {#remove}

1. In the console, open **Devices** and select the device.
2. In **Remove device**, select **Remove device**, and confirm.

Removing a device:

- revokes its credentials,
- ends its sandboxes with the reason **Device removed**,
- deletes its snapshots, and the templates that use them. Exported snapshots and snapshots copied to another device are kept,
- tells the agent to delete all its local data, including the base images. If the device is offline, the agent deletes the data when it reconnects within 1 year.

Then uninstall the agent on the device. On Linux:

```sh
sudo systemctl disable --now ownsand-agent
sudo rm /etc/systemd/system/ownsand-agent.service /usr/local/bin/ownsand-agent
sudo systemctl daemon-reload
```

On macOS:

```sh
sudo launchctl bootout system/io.delino.ownsand-agent
sudo rm /Library/LaunchDaemons/io.delino.ownsand-agent.plist /usr/local/bin/ownsand-agent
```

On Windows, in PowerShell as administrator:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
Remove-Item -Recurse "$env:ProgramFiles\OwnSand Agent"
```

## Reset a device {#reset}

`ownsand-agent reset --yes` deletes all sandboxes, snapshots, base images and the device key on the machine. It does not notify OwnSand. Use it in these cases:

- The device was removed from the organization more than 1 year ago, or it can no longer connect.
- You want to enroll the machine in another organization. First, remove it from its current organization.

Stop the service before the reset:

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

To use the machine again, [enroll it](/guide/ownsand/quickstart#enroll-the-device), install the base images, and start the service. OwnSand treats it as a new device, so its limits are 0.

## Next steps

- [Device agent](/guide/ownsand/agent): commands, variables and files.
- [Troubleshooting](/guide/ownsand/troubleshooting): offline devices and failed checks.
