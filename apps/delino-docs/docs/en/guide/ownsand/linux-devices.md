# Linux devices

A Linux device runs each sandbox as a Firecracker microVM on KVM. This page lists the requirements and explains what the agent changes on the machine. The [quickstart](/guide/ownsand/quickstart#install-the-agent) has the installation steps.

## Requirements

| Item            | Requirement                                                                         |
| --------------- | ----------------------------------------------------------------------------------- |
| Processor       | `amd64` or `arm64` with hardware virtualization                                     |
| KVM             | Read and write access to `/dev/kvm`                                                 |
| Firecracker     | `v1.17.0`, on the `PATH` of the service. A static executable, like the release file |
| Network tools   | `ip` and `nft`, for sandboxes with outbound network access                          |
| Permissions     | The service runs as root. A user with only Linux capabilities is not enough         |
| User IDs        | User and group IDs `2000000000` to `2000016383` are free, for sandboxes only        |
| State directory | A file system that allows programs, hard links and device files                     |
| Service manager | `systemd`, for the supplied service definition                                      |
| Disk            | Space for the base image and for the full disks of all sandboxes at the same time   |

The agent also starts with other Firecracker versions, but its status then tells you that it is tested with `v1.17.0`.

The disk of each sandbox is a copy of the base image. A file system with copy-on-write files, such as XFS with reflinks or Btrfs, makes this copy fast. On other file systems, the agent copies the data. There, restoring a snapshot with [memory state](/guide/ownsand/snapshots-and-templates#contents) also needs free space for a copy of the memory.

## Prepare the installation

Before you follow the quickstart, make sure that:

1. The device can open connections to the hosts in the [firewall table](/guide/ownsand/networking#firewall). It needs no open inbound port.
2. No network interface on the device uses an address in `172.30.0.0/16`. The agent reserves this range for the links to its sandboxes. If an address is in use, sandboxes with outbound access fail to start. Sandboxes without a network are not affected.
3. The device's clock is correct. OwnSand rejects commands when the device's clock and the caller's clock differ by several minutes.

## Firecracker jail {#jail}

The agent runs the Firecracker process of each sandbox in its own jail:

- The process runs as a separate user and group from the reserved IDs, not as root.
- A `chroot` limits it to a private directory with the files of its sandbox.
- For a sandbox with the network mode `none`, the process also has no network.

The agent sets up the jail itself, so you do not need the `jailer` program of Firecracker. If the agent cannot set up the jail, the sandbox does not start.

Agent version 0.4.0 or later uses jails. If you changed the service to run as another user with Linux capabilities, change it back to root before the update.

## Service {#service}

`sudo ownsand-agent service install` writes `/etc/systemd/system/ownsand-agent.service`. It uses the path of the executable that you started, so install the agent in its final location first. To see the definition without changing anything, run `ownsand-agent service print`.

| Task                 | Command                                     |
| -------------------- | ------------------------------------------- |
| Start and enable     | `sudo systemctl enable --now ownsand-agent` |
| Stop                 | `sudo systemctl stop ownsand-agent`         |
| Restart              | `sudo systemctl restart ownsand-agent`      |
| Read the log         | `sudo journalctl -u ownsand-agent`          |
| Read the agent state | `sudo ownsand-agent status`                 |

`systemd` restarts the agent 5 seconds after it stops, unless the device is not enrolled.

**Warning:** By default, stopping or restarting the service ends every sandbox on the device, including [paused sandboxes](/guide/ownsand/sandboxes#pause). Before planned work, [drain the device](/guide/ownsand/manage-devices#drain).

## Use other paths

The agent reads its settings from environment variables. Set them when you run `service install`, which copies them into the service definition. This example keeps all agent data on another disk. Do not mount that disk with `noexec` or `nodev`.

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Use the same value for every later agent command, such as `status`. The [agent reference](/guide/ownsand/agent#environment-variables) lists all variables, for example `OWNSAND_AGENT_FIRECRACKER_BINARY` for a Firecracker file that is not on the `PATH`.

## Changes to the network of the device

For sandboxes with outbound access, the agent:

- creates one network device for each sandbox. Its name starts with `osb-`.
- enables IPv4 forwarding, if it is off, while sandboxes with outbound access run, and then restores the previous setting. While the agent has it on, the agent blocks new routing between the device's other network interfaces. If the device must route traffic, for example for a VPN or a container runtime, set `net.ipv4.ip_forward=1` permanently before you create sandboxes.
- owns one `nftables` table named `inet ownsand`. The table gives sandboxes internet access and blocks access to the device and to private networks. The agent does not change other tables.
- forwards DNS queries from sandboxes to the first name server in the device's `/etc/resolv.conf`.

The agent checks every 30 seconds that its table exists, and recreates it if another program removed it. If your own firewall rules drop forwarded traffic, allow traffic from the `osb-*` devices.

## Next steps

- [Base images](/guide/ownsand/base-images): the files that Linux sandboxes start from.
- [Manage devices](/guide/ownsand/manage-devices): limits, updates and removal.
