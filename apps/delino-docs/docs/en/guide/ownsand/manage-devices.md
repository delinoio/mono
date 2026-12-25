# Manage devices

An owner or admin of the organization sets the limits of a device, controls its updates and removes it. All members can see the devices.

## Device states

The device list in the console and `ownsand device list` show these states:

| State   | Meaning                                                                                         |
| ------- | ----------------------------------------------------------------------------------------------- |
| Online  | The agent is connected. The device can get sandboxes if its limits allow it                     |
| Offline | The agent is not connected. Its sandboxes show as **Unreachable**, and it gets no new sandboxes |
| Removed | The device was removed from the organization                                                    |

OwnSand marks a device as offline when its connection closes, or 45 seconds after the last message from the agent. The device page also shows the capacity of the host, its supported guest operating systems and the time of the last contact.

When a device is offline, its sandboxes can continue to run. The agent applies the time limits of the sandboxes without a connection. When the device connects again, OwnSand shows the actual state of each sandbox.

## Set limits {#limits}

The limits are the total resources that all sandboxes on the device can use together. A new device has the limits 0, so it runs no sandboxes.

1. In the console, open **Devices**, and select the device.
2. In **Limits**, change the values.
3. Select **Save limits**.

| Limit                  | Meaning                                                                              |
| ---------------------- | ------------------------------------------------------------------------------------ |
| **vCPU limit**         | Total vCPUs. One sandbox can never have more vCPUs than this value                   |
| **Memory limit (MiB)** | Total memory                                                                         |
| **Disk limit (GiB)**   | Total disk size of the sandboxes                                                     |
| **vCPU overcommit**    | 100% to 400% in steps of 25%. OwnSand can allocate this percentage of the vCPU limit |

- Choose limits that leave memory and disk for the operating system of the device. OwnSand does not compare your limits with the capacity of the host.
- Snapshots and base images do not count toward the disk limit, but they use the disk. In addition to the limit, OwnSand checks the free disk that the device reports.
- Use overcommit when sandboxes are idle most of the time, for example for coding agents that wait for a model. Memory and disk have no overcommit.
- You can set a limit below the current use. The current sandboxes continue, and the device gets no new sandbox until sufficient capacity is free.
- Sandboxes in the states creating, running, paused and deleting use the capacity. A paused sandbox keeps its vCPUs and memory.

## Drain a device {#drain}

OwnSand has no switch to disable a device. To stop new sandboxes, set the limits to 0:

1. Write down the current limits.
2. Set the vCPU, memory and disk limits to `0`, and save them. New sandboxes go to other devices.
3. Wait until the sandboxes end, or delete them. Filter the sandbox list by device to see them.
4. Do the maintenance work.
5. Set the limits to the old values.

**Warning:** A stop of the agent, a restart of the agent and a restart of the computer end all sandboxes on the device, also the paused ones. They show as **Failed** with the reason **Lost on the device**. Snapshots stay.

## Update the agent {#updates}

The agent can update itself. It downloads a signed release, checks the signature and the hash, and installs the release when the device has no sandboxes and no snapshot transfer runs. Then the service starts the new version.

The policy of the organization decides which version the devices get. An owner or admin changes it in **Settings**, **General & Policy**, **Agent version policy**:

| Update mode                    | Effect                                                                                                            |
| ------------------------------ | ----------------------------------------------------------------------------------------------------------------- |
| **Follow the default version** | Devices install the default version that OwnSand selects. This is the default. It never installs an older version |
| **Pin a version**              | Devices install the version that you enter, also if it is older                                                   |
| **Hold updates**               | Devices keep their version                                                                                        |

The default version can be older than the newest release on GitHub. If a version is revoked for security reasons, devices with this version get the default version in all modes.

The device list shows the update state next to the agent version:

| State                               | Meaning                                                                                |
| ----------------------------------- | -------------------------------------------------------------------------------------- |
| **Up to date**                      | No update is necessary                                                                 |
| **Downloading**                     | The agent downloads and checks the release                                             |
| **Waits for idle**                  | The update is ready. The agent installs it when no sandbox exists                      |
| **Installing**                      | The agent installs the update. The device gets no sandboxes at this time               |
| **Update failed**                   | The download, the check or the installation failed. The agent log has the cause        |
| **Revoked version, waits for idle** | The version is revoked. The device gets no new sandboxes until the update is installed |

If a device waits for idle for more than 24 hours, OwnSand sends it no new sandboxes until the update is installed. Sandboxes with a maximum TTL end in at most 7 days. A sandbox [without a maximum TTL](/guide/ownsand/sandboxes#no-maximum-ttl) can hold the update for a longer time. Delete it to let the agent install the update.

### Install a version yourself

On Linux and macOS, you can replace the executable. First, [drain the device](#drain). Then download the release and check its hash, as for the first installation, and:

```sh
sudo install -m 0755 <downloaded-file> /usr/local/bin/ownsand-agent
```

Restart the service with the command for [Linux](/guide/ownsand/linux-devices#service) or [macOS](/guide/ownsand/macos-devices#service). The device stays enrolled, and its images and snapshots stay.

On Windows, the service runs its own copy of the agent. Install the service again with the new file. In PowerShell as administrator:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
.\ownsand-agent.exe service install
sc.exe start ownsand-agent
```

If you use [environment variables](/guide/ownsand/agent#environment-variables) of the agent, set them again before `service install`.

## Remove a device {#remove}

1. In the console, open **Devices**, and select the device.
2. In **Remove device**, select **Remove device**, and confirm it.

The removal:

- revokes the credentials of the device,
- ends its sandboxes with the reason **Device removed**,
- deletes its snapshots, and the templates that use them. An exported snapshot stays, and so does a snapshot that another device has a copy of,
- tells the agent to delete all its local data, including the base images. If the device is offline, the agent does this when it connects again within 1 year.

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

`ownsand-agent reset --yes` deletes all sandboxes, snapshots, base images and the device key on the machine. It does not tell OwnSand about it. Use it in these cases:

- The device was removed from the organization more than 1 year ago, or it cannot connect any more.
- You want to enroll the machine in another organization. First, remove it from its current organization.

Stop the service before the reset:

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

To use the machine again, enroll it with a new token, install the base images, and start the service. It is a new device with the limits 0.

## Next steps

- [Device agent](/guide/ownsand/agent): commands, variables and files.
- [Troubleshooting](/guide/ownsand/troubleshooting): offline devices and failed checks.
