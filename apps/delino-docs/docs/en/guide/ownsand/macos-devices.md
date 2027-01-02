# macOS devices

A Mac runs Linux sandboxes and macOS sandboxes with Apple's Virtualization framework.

## Requirements

| Item        | Requirement                                                                                   |
| ----------- | --------------------------------------------------------------------------------------------- |
| Mac         | Apple silicon. There is no agent for Intel Macs                                               |
| Host system | macOS 15 or later                                                                             |
| Permissions | An administrator account. The service runs as root                                            |
| Disk        | Space for the base images and for the disks of all sandboxes                                  |
| Network     | Outbound connections to the hosts in the [firewall table](/guide/ownsand/networking#firewall) |

You do not need Firecracker or another hypervisor.

## Install the agent

You can install the signed macOS package (`ownsand-agent-darwin-arm64.pkg`) or the standalone binary (`ownsand-agent-darwin-arm64`) from the newest [device agent release](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).

### Install with the macOS package

1. Do [step 1](/guide/ownsand/quickstart#create-an-organization) and [step 2](/guide/ownsand/quickstart#link-billing) of the quickstart to select your organization and link a billing account.
2. Download `ownsand-agent-darwin-arm64.pkg` and open it on the startup volume while logged in to an administrator account. The installer places the agent at `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` and configures the `launchd` service (`/Library/LaunchDaemons/io.delino.ownsand-agent.plist`). It does not add `ownsand-agent` to `PATH` and does not enroll the Mac; existing registration, sandboxes, images and snapshots stay in place when you reinstall or repair with the same or a newer release.
3. Enroll the Mac with `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent enroll`.
4. Install at least one base image from the next sections. Because the package does not add `ownsand-agent` to `PATH`, use `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` instead of `ownsand-agent` when running the `image install`, `version`, `image build` and `status` commands below.
5. Check the device with `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status`, then open **Devices** in the console, select the Mac, and set its limits.

To remove a package installation later, run `/Library/PrivilegedHelperTools/io.delino.ownsand-uninstall` as an administrator (`sudo /Library/PrivilegedHelperTools/io.delino.ownsand-uninstall`).

### Install the standalone binary

1. Do [step 1](/guide/ownsand/quickstart#create-an-organization) and [step 2](/guide/ownsand/quickstart#link-billing) of the quickstart to select your organization and link a billing account.
2. Download `ownsand-agent-darwin-arm64` and `SHA256SUMS` from the newest [device agent release](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Check the file and install it:

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   The first command prints `ownsand-agent-darwin-arm64: OK`. The file has a Developer ID signature and is notarized. Do not sign it again, because the signature carries the permission to start virtual machines.

4. Run this command and keep the terminal open. Open the link on your phone or computer within 10 minutes. Sign in, select the organization, check the Mac name and enter the code from the terminal to approve enrollment:

   ```sh
   sudo ownsand-agent enroll
   ```

5. Install at least one base image from the next sections.
6. Install and start the service:

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. Check the device with `sudo ownsand-agent status`. The connection is `connected`.
8. In the console, open **Devices**, select the Mac, and set its limits.

## Add the Linux base image

To use the [image that Delino provides](/guide/ownsand/base-images#download-the-linux-image), run `sudo ownsand-agent image install` (or `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent image install` for the macOS package), and skip the two steps below. To build a small image instead:

1. On this Mac or on another computer, build an `arm64` image. The build needs Git, Go 1.26.1 or later, and Docker.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. Copy the image into the state directory:

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

To use a full Linux distribution, make a [larger Linux image](/guide/ownsand/larger-linux-image).

## Add the macOS base image {#macos-base-image}

The agent installs macOS into a new disk image. Unless you provide a restore image, it downloads from Apple the latest macOS version that this Mac supports. Your organization is responsible for the license terms of macOS.

If you installed the macOS package, use `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` instead of `ownsand-agent` for the `version` and `image build` commands below.

1. Build the guest helper from the source of your agent version. The agent installs it in the image. This step needs Git and Go 1.26.1 or later.

   ```sh
   git clone --depth 1 --branch "ownsand-agent@$(ownsand-agent version)" https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   go build -o ../ownsand-guest ./cmds/ownsand-guest
   cd ..
   ```

2. Build the image:

   ```sh
   sudo ownsand-agent image build --guest-binary ./ownsand-guest
   ```

The build prints its progress as JSON lines. At the end, it prints `Built the macOS base image`. The running agent reports the new image to OwnSand. You do not need to restart it.

| Flag             | Default                                           | Meaning                                     |
| ---------------- | ------------------------------------------------- | ------------------------------------------- |
| `--os`           | `macos` on a Mac                                  | Guest operating system                      |
| `--ipsw`         | Download the latest supported version from Apple  | Restore image file                          |
| `--guest-binary` | `ownsand-guest` next to the agent, then on `PATH` | Guest helper for `arm64` macOS              |
| `--disk-gib`     | `64`                                              | Size of the image disk                      |
| `--cpus`         | `4`                                               | vCPUs of the virtual machine for the build  |
| `--memory-mib`   | `8192`, but at most half of the host memory       | Memory of the virtual machine for the build |

A macOS sandbox needs a disk at least as large as the image's disk. With the default, create macOS sandboxes with at least 64 GiB of disk. The restore image can also require a minimum number of vCPUs and a minimum memory size.

A macOS sandbox runs commands as root and has no user account to log in to. The build turns off sleep, Spotlight indexing and automatic checks for macOS updates. You cannot update macOS in the guest. To get a new version, build the image again.

## Service {#service}

| Task                 | Command                                                                                                                     |
| -------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| Start                | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist`                                      |
| Stop                 | `sudo launchctl bootout system/io.delino.ownsand-agent`                                                                     |
| Restart              | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                                                                |
| Read the log         | `sudo tail -f /Library/Logs/ownsand-agent.log`                                                                              |
| Read the agent state | `sudo ownsand-agent status` (or `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status` for the macOS package) |

The service starts when the Mac starts, before a user logs in. Configure the Mac so that it does not sleep. A sleeping Mac is offline.

**Warning:** By default, stopping or restarting the service ends every sandbox on the Mac, including [paused sandboxes](/guide/ownsand/sandboxes#pause). Before planned work, [drain the device](/guide/ownsand/manage-devices#drain).

## Limits

- One Mac can have at most two macOS sandboxes at the same time. Paused sandboxes count, but Linux sandboxes do not.
- The agent connects sandboxes to the network with its own network program. It does not create interfaces or firewall rules on the Mac.
- A macOS snapshot runs only on a Mac that supports the snapshot's hardware model.

## Next steps

- [Manage devices](/guide/ownsand/manage-devices): limits, updates and removal.
- [Snapshots and templates](/guide/ownsand/snapshots-and-templates): keep a prepared macOS disk.
