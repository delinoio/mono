# Linux devices

A Linux device runs each sandbox as a Firecracker microVM on KVM. This page gives the requirements, and explains what the agent changes on the machine. The [quickstart](/guide/ownsand/quickstart#install-the-agent) has the installation steps.

## Requirements

| Item            | Requirement                                                                          |
| --------------- | ------------------------------------------------------------------------------------ |
| Processor       | `amd64` or `arm64` with hardware virtualization                                      |
| KVM             | Read and write access to `/dev/kvm`                                                  |
| Firecracker     | `v1.17.0`, on the `PATH` of the service                                              |
| Network tools   | `ip` and `nft`, for sandboxes with outbound network access                           |
| Permissions     | The service runs as root. It needs KVM, network devices and firewall rules           |
| Service manager | `systemd`, for the supplied service definition                                       |
| Disk            | Space for the base image and for the full disk size of each sandbox at the same time |

The agent also starts with another Firecracker version, but it tells you in its status that it is tested with `v1.17.0`.

The disk of each sandbox is a copy of the base image. A file system with copy-on-write files, such as XFS with reflinks or Btrfs, makes this copy fast. On other file systems, the agent copies the data.

## Prepare the installation

Before you follow the quickstart, make sure that:

1. The device can open connections to the hosts in the [firewall table](/guide/ownsand/networking#firewall). It needs no open inbound port.
2. No network interface of the device uses an address in `172.30.0.0/16`. The agent reserves this range for the links to its sandboxes. If an address is in use, sandboxes with outbound access fail to start. Sandboxes without a network are not affected.
3. The clock of the device is correct. OwnSand rejects commands when the clock of the device and the clock of the caller differ by some minutes.

## Service {#service}

`sudo ownsand-agent service install` writes `/etc/systemd/system/ownsand-agent.service`. It uses the path of the executable that you started, so install the agent in its final location first. To read the definition without a change, run `ownsand-agent service print`.

| Task                 | Command                                     |
| -------------------- | ------------------------------------------- |
| Start and enable     | `sudo systemctl enable --now ownsand-agent` |
| Stop                 | `sudo systemctl stop ownsand-agent`         |
| Restart              | `sudo systemctl restart ownsand-agent`      |
| Read the log         | `sudo journalctl -u ownsand-agent`          |
| Read the agent state | `sudo ownsand-agent status`                 |

`systemd` starts the agent again 5 seconds after it stops. It does not start the agent again when the device is not enrolled.

**Warning:** A stop or restart of the service ends every sandbox on the device. Before planned work, [drain the device](/guide/ownsand/manage-devices#drain).

## Use other paths

The agent reads its settings from environment variables. Set them for the command `service install`, which copies them into the service definition. This example keeps all agent data on another disk:

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Use the same value for each later agent command, such as `status`. The [agent reference](/guide/ownsand/agent#environment-variables) lists all variables, for example `OWNSAND_AGENT_FIRECRACKER_BINARY` for a Firecracker file that is not on the `PATH`.

## Changes to the network of the device

For sandboxes with outbound access, the agent:

- creates one network device for each sandbox. Its name starts with `osb-`.
- enables IPv4 forwarding.
- owns one `nftables` table with the name `inet ownsand`. The table gives sandboxes internet access and blocks the device and private networks. The agent does not change other tables.
- forwards DNS questions of sandboxes to the first name server in `/etc/resolv.conf` of the device.

The agent checks each 30 seconds that its table exists, and creates it again if another program removed it. If your own firewall rules drop forwarded traffic, allow traffic from the `osb-*` devices.

## Next steps

- [Base images](/guide/ownsand/base-images): the files that Linux sandboxes start from.
- [Manage devices](/guide/ownsand/manage-devices): limits, updates and removal.
