# Device agent

This page lists the commands, settings, files and exit codes of `ownsand-agent`. Run the commands as root on Linux and macOS, and in an elevated prompt on Windows.

## Commands

| Command                         | Purpose                                                                      |
| ------------------------------- | ---------------------------------------------------------------------------- |
| `ownsand-agent enroll`          | Add the device to an organization with a one-time enrollment token           |
| `ownsand-agent run`             | Run the agent. The service uses this command                                 |
| `ownsand-agent status`          | Show the enrollment, connection, checks, sandboxes, snapshots and update     |
| `ownsand-agent image build`     | Build the macOS or Windows base image                                        |
| `ownsand-agent reset --yes`     | Delete all local data and the device key                                     |
| `ownsand-agent service print`   | Print the service definition and change nothing                              |
| `ownsand-agent service install` | Install the service definition                                               |
| `ownsand-agent service migrate` | Windows only: change a service from an old agent version to the current form |
| `ownsand-agent version`         | Print the version                                                            |

All commands accept `--state-dir <directory>` and `--no-color`. The variable `NO_COLOR` also turns off color.

### enroll

| Flag           | Default                               | Meaning                       |
| -------------- | ------------------------------------- | ----------------------------- |
| `--token-file` | Read one line from standard input     | File that contains the token  |
| `--name`       | Host name of the machine              | Name of the device in OwnSand |
| `--api-url`    | `https://ownsand-relay.api.delino.io` | Address of the control plane  |

You cannot give the token as an argument, because other local users can read the arguments of a process. If the network fails during the enrollment, run the command again with the same token. A token adds one device.

You cannot change the name of a device after the enrollment.

### image build

The flags are in [macOS devices](/guide/ownsand/macos-devices#macos-base-image) and [Windows devices](/guide/ownsand/windows-devices#windows-base-image).

### status

`status` reads local files, so it also works when the service does not run. The line `Connection` shows the time of its data. The output on a Linux device looks like this:

```text
Enrollment: enrolled (device <device-id>, organization <organization-id>)
Control plane: https://ownsand-relay.api.delino.io
Connection: connected (status of 2026-01-15 09:30:12)
Agent: 0.1.3, runtime firecracker
Update: AGENT_UPDATE_STATE_UP_TO_DATE
Capabilities: guest OSes GUEST_OS_LINUX; base images BASE_IMAGE_LINUX (report of 2026-01-15 09:30:10)
  kvm-access: passed (/dev/kvm is readable and writable)
  firecracker-binary: passed (Firecracker v1.17.0)
  linux-base-image: passed (kernel and root file system are present)
  outbound-network: passed (CAP_NET_ADMIN, ip and nft for tap devices and nftables)
Sandboxes: 2 records
Snapshots: 1
```

[Troubleshooting](/guide/ownsand/troubleshooting#device-checks) explains each check.

## Environment variables {#environment-variables}

Set a variable when you run `service install`. The command copies the variables with a value into the service definition. After a later change, run `service install` again and restart the service. On Windows, an installed service blocks a second `service install`, so remove the service first.

| Variable                             | Default                                                                | Meaning                                                 |
| ------------------------------------ | ---------------------------------------------------------------------- | ------------------------------------------------------- |
| `OWNSAND_AGENT_STATE_DIR`            | See [Files](#files)                                                    | Directory for all agent data                            |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                 | `debug`, `info`, `warn` or `error`                      |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `firecracker` on the `PATH`                                            | Firecracker executable (Linux)                          |
| `OWNSAND_AGENT_LINUX_KERNEL`         | `images/linux/vmlinux` in the state directory                          | Kernel of the Linux image                               |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | `images/linux/rootfs.ext4` in the state directory                      | Root file system of the Linux image                     |
| `OWNSAND_AGENT_API_URL`              | The address from the enrollment                                        | Address of the control plane                            |
| `OWNSAND_AGENT_RUNTIME`              | `firecracker` on Linux, `virtualization` on macOS, `hyperv` on Windows | Program that runs the virtual machines                  |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`               | List of releases for updates                            |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | none                                                                   | Additional public keys for updates, separated by commas |

You do not need to change the last four variables. The value `process` for `OWNSAND_AGENT_RUNTIME` is for tests of OwnSand itself.

**Warning:** Never use the runtime `process` on a real device. It runs commands directly on the host, without isolation.

## Files {#files}

| Content    | Linux                                       | macOS                                                  | Windows                        |
| ---------- | ------------------------------------------- | ------------------------------------------------------ | ------------------------------ |
| Agent data | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent` |
| Agent log  | systemd journal                             | `/Library/Logs/ownsand-agent.log`                      | `agent.log` in the agent data  |
| Service    | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | Service `ownsand-agent`        |

The agent data contains the device key, sandbox disks, snapshots and base images. Only root, or `SYSTEM` and administrators on Windows, can read it. Do not make a backup of `identity.json` and restore it on another machine: two machines cannot use one device identity.

The log is JSON. It does not contain commands, command output, file contents or credentials.

## Exit codes

| Code | Meaning                                                                    |
| ---- | -------------------------------------------------------------------------- |
| `0`  | Success                                                                    |
| `1`  | Error                                                                      |
| `2`  | Incorrect command, flag or setting                                         |
| `3`  | The device is not enrolled. The service does not start again for this code |
