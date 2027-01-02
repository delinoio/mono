# Device agent

This page lists the commands, settings, files and exit codes of `ownsand-agent`. Run the commands as root on Linux and macOS, and in an elevated prompt on Windows.

## Commands

| Command                         | Purpose                                                                       |
| ------------------------------- | ----------------------------------------------------------------------------- |
| `ownsand-agent enroll`          | Add the device with browser approval or a one-time token                      |
| `ownsand-agent run`             | Run the agent. The service uses this command                                  |
| `ownsand-agent status`          | Show the enrollment, connection, checks, sandboxes, snapshots and update      |
| `ownsand-agent impact`          | List the sandboxes and local data that a removal affects, as JSON             |
| `ownsand-agent image install`   | Download the signed Linux image, or keep a complete one that is already there |
| `ownsand-agent image build`     | Build the macOS or Windows base image                                         |
| `ownsand-agent reset --yes`     | Delete all local data and the device key                                      |
| `ownsand-agent service print`   | Print the service definition without changing anything                        |
| `ownsand-agent service install` | Install the service definition                                                |
| `ownsand-agent version`         | Print the version                                                             |

All commands accept `--state-dir <directory>` and `--no-color`. The variable `NO_COLOR` also turns off color.

### enroll

Run `ownsand-agent enroll` in a terminal. Without a token flag, a terminal session starts browser approval, while redirected input reads one line as an enrollment token. Open the link on a trusted device, sign in and choose the organization. Check the device name and platform. Enter the code from the terminal and approve within 10 minutes. Only approve requests you started. Only the owner and OwnSand [admins](/guide/ownsand/organizations#roles) can approve a device. If the link expires, run the command again.

For SSH without a terminal, use `--browser` to print the link. For automation, create a one-time token under **Enrollment tokens** and pipe it to the command, or use `--token-file`. To paste a token in a terminal, use `--token-stdin`.

| Flag            | Default                               | Meaning                                       |
| --------------- | ------------------------------------- | --------------------------------------------- |
| `--browser`     | off                                   | Force browser approval and print the link     |
| `--token-stdin` | off                                   | Read the enrollment token from standard input |
| `--token-file`  | none                                  | File that contains the token                  |
| `--name`        | Host name of the machine              | Name of the device in OwnSand                 |
| `--api-url`     | `https://ownsand-relay.api.delino.io` | Address of the control plane                  |

You cannot pass the token as an argument, because other local users can read a process's arguments. If the network fails during enrollment, run the command again with the same token. A token adds one device.

You cannot change a device's name after enrollment.

### image build

The flags are listed in [macOS devices](/guide/ownsand/macos-devices#macos-base-image) and [Windows devices](/guide/ownsand/windows-devices#windows-base-image).

### status

`status` reads local files, so it works even when the service is not running. The `Connection` line shows when its data was recorded. The output on a Linux device looks like this:

```text
Enrollment: enrolled (device <device-id>, organization <organization-id>)
Control plane: https://ownsand-relay.api.delino.io
Connection: connected (as of 2026-01-15 09:30:12)
Agent: 0.4.0, runtime firecracker
Update: up to date
Capabilities: guest OSes linux; base images linux (reported 2026-01-15 09:30:10)
  kvm-access: passed (/dev/kvm is readable and writable)
  firecracker-binary: passed (Firecracker v1.17.0)
  firecracker-jail: passed (Linux capabilities for per-VM chroot, namespaces and identity are present)
  linux-base-image: passed (kernel and root file system are present)
  outbound-network: passed (CAP_NET_ADMIN, ip and nft for tap devices and nftables)
Sandboxes: 2 records
Snapshots: 1
```

[Troubleshooting](/guide/ownsand/troubleshooting#device-checks) explains each check.

## Environment variables {#environment-variables}

Set the variables when you run `service install`. The command copies every variable that has a value into the service definition. If you change a variable later, run `service install` again and restart the service. On Windows, an installed service blocks a second `service install`, so remove the service first.

| Variable                             | Default                                                                | Meaning                                                                             |
| ------------------------------------ | ---------------------------------------------------------------------- | ----------------------------------------------------------------------------------- |
| `OWNSAND_AGENT_STATE_DIR`            | See [Files](#files)                                                    | Directory for all agent data                                                        |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                 | `debug`, `info`, `warn` or `error`                                                  |
| `OWNSAND_AGENT_MEMORY_STATE_PAUSE`   | `false`                                                                | Try [saving memory to disk on pause](/guide/ownsand/sandboxes#pause) (experimental) |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `firecracker` on the `PATH`                                            | Firecracker executable (Linux)                                                      |
| `OWNSAND_AGENT_LINUX_KERNEL`         | `images/linux/vmlinux` in the state directory                          | Kernel of the Linux image                                                           |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | `images/linux/rootfs.ext4` in the state directory                      | Root file system of the Linux image                                                 |
| `OWNSAND_AGENT_API_URL`              | The address from the enrollment                                        | Address of the control plane                                                        |
| `OWNSAND_AGENT_RUNTIME`              | `firecracker` on Linux, `virtualization` on macOS, `hyperv` on Windows | Program that runs the virtual machines                                              |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`               | List of releases for updates                                                        |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | none                                                                   | Additional public keys for updates, separated by commas                             |

You do not need to change the last four variables. The value `process` for `OWNSAND_AGENT_RUNTIME` is for testing OwnSand itself. Only development builds of the agent accept it, because it runs commands directly on the host, without isolation. A released agent does not start with this value.

## Files {#files}

| Content    | Linux                                       | macOS                                                  | Windows                        |
| ---------- | ------------------------------------------- | ------------------------------------------------------ | ------------------------------ |
| Agent data | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent` |
| Agent log  | systemd journal                             | `/Library/Logs/ownsand-agent.log`                      | `agent.log` in the agent data  |
| Service    | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | Service `ownsand-agent`        |

The agent data contains the device key, sandbox disks, snapshots and base images. Only root, or `SYSTEM` and administrators on Windows, can read it. Do not back up `identity.json` and restore it on another machine, because two machines cannot share one device identity.

The log is JSON. It does not contain commands, command output, file contents or credentials.

## Exit codes

| Code | Meaning                                                                  |
| ---- | ------------------------------------------------------------------------ |
| `0`  | Success                                                                  |
| `1`  | Error                                                                    |
| `2`  | Invalid command, flag or setting                                         |
| `3`  | The device is not enrolled. The service does not restart after this code |
