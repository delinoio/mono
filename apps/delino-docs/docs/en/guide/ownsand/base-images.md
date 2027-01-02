# Base images

A base image is the disk that a new sandbox starts from. Each device has at most one Linux, one macOS and one Windows base image. Delino provides a signed Linux image that `ownsand-agent image install` downloads. You build the macOS and Windows images. Images stay on the device, and OwnSand does not copy a base image from one device to another.

## Available images

| Image   | Devices               | Source                                                                                         | Smallest sandbox disk |
| ------- | --------------------- | ---------------------------------------------------------------------------------------------- | --------------------- |
| Linux   | Linux, macOS, Windows | `ownsand-agent image install`, a build script in the source repository, or your own disk image | Size of the image     |
| macOS   | macOS                 | [`ownsand-agent image build`](/guide/ownsand/macos-devices#macos-base-image)                   | 64 GiB by default     |
| Windows | Windows (x64)         | [`ownsand-agent image build`](/guide/ownsand/windows-devices#windows-base-image)               | 32 GiB by default     |

When you create a sandbox, OwnSand copies the image to a disk of the size you request, and the file system in the sandbox grows to that size. A sandbox's disk cannot be smaller than the image.

## The Linux image {#linux-image}

The Linux image has two files:

- `vmlinux` is an uncompressed Linux kernel for the device's processor.
- `rootfs.ext4` is a disk image with one ext4 file system and no partition table. Its `/sbin/init` is the OwnSand guest helper.

The agent reads them from these directories. To use other paths, set the variables `OWNSAND_AGENT_LINUX_KERNEL` and `OWNSAND_AGENT_LINUX_ROOTFS`.

| Device  | Directory                                                  |
| ------- | ---------------------------------------------------------- |
| Linux   | `/var/lib/ownsand-agent/images/linux/`                     |
| macOS   | `/Library/Application Support/ownsand-agent/images/linux/` |
| Windows | `C:\ProgramData\ownsand-agent\images\linux\`               |

### Download the image {#download-the-linux-image}

On the device, run this command. On Windows, run `.\ownsand-agent.exe image install` in PowerShell as administrator.

```sh
sudo ownsand-agent image install
```

The agent downloads the image for the device's processor, verifies it, and prints `Linux base image ready`. If the device already has a Linux image, `ownsand-agent image install` keeps it and does not upgrade it in place. To refresh an older image (for example, to get guest filesystem freeze support for Firecracker disk-only snapshots), replace or remove the old files first.

The image is a Debian system with Bash, `apt-get`, Git, `curl` and TLS certificates. A sandbox from it needs at least 1 GiB of disk.

### Build the small image

The script `build-image.sh` builds both files with Docker. It runs on Linux, on macOS and in WSL.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh <amd64|arm64> <output-directory> [size-in-MiB]
```

- The root file system is 256 MiB by default. The third argument changes the size.
- Use the device's architecture. You can also build for the other architecture, but Docker then needs emulation and the build is slower.
- The kernel source stays in `~/.cache/ownsand-kernel`, and later builds reuse it. To use another directory, set `OWNSAND_KERNEL_CACHE`.

The small image contains only BusyBox. It has no Bash, no package manager, no shared libraries and no TLS certificates. Programs that need shared libraries do not start in it. For most work, use a [larger Linux image](/guide/ownsand/larger-linux-image).

### What Linux sandboxes have

The following applies to all Linux images:

- Commands run as `root`. The guest helper is the init process, so `systemd` and its services do not run. Start the services that you need with your own command.
- The host name is `sandbox`.
- `/tmp`, `/run` and `/dev/shm` are in memory. Files in them use the sandbox's memory, and a disk snapshot does not contain them.
- The kernel version is 6.18. The images have no loadable kernel modules, so Docker and other container engines do not work in a sandbox.

## Replace an image {#replace-an-image}

A new image affects only new sandboxes. Existing sandboxes, snapshots and templates keep their own disks.

To replace the Linux image on a Linux device, copy the new file next to the old one, then rename it. That way, a sandbox that starts at the same moment never reads a partial file.

```sh
sudo install -m 0600 "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

To replace a macOS or Windows image, run `ownsand-agent image build` again. The agent keeps the old image until the new one has started once and is complete. If the build fails, the old image stays in use.

After you add the first image of a type, the agent reports it to OwnSand without a restart. Until the report arrives, creating a sandbox fails with `the device has not built the base image`.

## Use the same image on more devices

OwnSand selects a device that has the requested base image, but it does not compare the contents of the images. If your devices have different Linux images, a sandbox can start with any of them.

- Copy the same `vmlinux` and `rootfs.ext4` to all devices with the same architecture.
- Alternatively, make a [template](/guide/ownsand/snapshots-and-templates) from one prepared sandbox and export its snapshot. Other devices with the same operating system and architecture then download it when they need it.

## Next steps

- [Larger Linux images](/guide/ownsand/larger-linux-image): build an image from a Linux distribution.
- [Snapshots and templates](/guide/ownsand/snapshots-and-templates): install tools in a sandbox and keep the result.
