# Base images

A base image is the disk that a new sandbox starts from. Each device has at most one Linux, one macOS and one Windows base image. You build them, and they stay on the device. Delino does not supply images, and OwnSand does not copy a base image from one device to another.

## Available images

| Image   | Devices               | How you get it                                                                   | Smallest sandbox disk |
| ------- | --------------------- | -------------------------------------------------------------------------------- | --------------------- |
| Linux   | Linux, macOS, Windows | A build script in the source repository, or your own disk image                  | Size of the image     |
| macOS   | macOS                 | [`ownsand-agent image build`](/guide/ownsand/macos-devices#macos-base-image)     | 64 GiB by default     |
| Windows | Windows (x64)         | [`ownsand-agent image build`](/guide/ownsand/windows-devices#windows-base-image) | 32 GiB by default     |

When you create a sandbox, OwnSand makes a copy of the image with the disk size that you request. The file system in the sandbox grows to this size. The disk of a sandbox cannot be smaller than the image.

## The Linux image {#linux-image}

The Linux image has two files:

- `vmlinux` is an uncompressed Linux kernel for the processor of the device.
- `rootfs.ext4` is a disk image with one ext4 file system and no partition table. Its `/sbin/init` is the OwnSand guest helper.

The agent reads them from these directories. The variables `OWNSAND_AGENT_LINUX_KERNEL` and `OWNSAND_AGENT_LINUX_ROOTFS` select other paths.

| Device  | Directory                                                  |
| ------- | ---------------------------------------------------------- |
| Linux   | `/var/lib/ownsand-agent/images/linux/`                     |
| macOS   | `/Library/Application Support/ownsand-agent/images/linux/` |
| Windows | `C:\ProgramData\ownsand-agent\images\linux\`               |

### Build the small image

The script `build-image.sh` builds both files with Docker. It runs on Linux, on macOS and in WSL.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh <amd64|arm64> <output-directory> [size-in-MiB]
```

- The root file system has 256 MiB by default. The third argument changes the size.
- Use the architecture of the device. A build for the other architecture works, but Docker needs emulation for it, and it is slower.
- The kernel source stays in `~/.cache/ownsand-kernel`. A later build uses it again. `OWNSAND_KERNEL_CACHE` selects another directory.

The small image contains only BusyBox. It has no Bash, no package manager, no shared libraries and no TLS certificates. Programs that need shared libraries do not start in it. For most work, use a [larger Linux image](/guide/ownsand/larger-linux-image).

### What Linux sandboxes have

These facts apply to the small image and to larger images:

- Commands run as `root`. The guest helper is the init process, so `systemd` and its services do not run. Start the services that you need with your own command.
- The host name is `sandbox`.
- `/tmp`, `/run` and `/dev/shm` are in memory. Files in them use the memory of the sandbox, and a snapshot of the disk does not contain them.
- The kernel version is 6.18. The images have no loadable kernel modules, so Docker and other container engines do not work in a sandbox.

## Replace an image {#replace-an-image}

A new image is for new sandboxes only. Current sandboxes, snapshots and templates keep their own disks.

To replace the Linux image on a Linux device, copy the new file next to the old one, and rename it. A sandbox that starts at the same moment then never reads a partial file.

```sh
cd /
sudo install -m 0600 "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

To replace a macOS or Windows image, run `ownsand-agent image build` again. The agent keeps the old image until the new one has started once and is complete. If the build fails, the old image stays in use.

After you add the first image of a type, the agent reports it to OwnSand without a restart. Until the report arrives, a create fails with `the device has not built the base image`.

## Use the same image on more devices

OwnSand selects a device that has the requested base image, but it does not compare the contents of the images. If devices have different Linux images, a sandbox can start with either one.

- Copy the same `vmlinux` and `rootfs.ext4` to all devices with the same architecture.
- Alternatively, make a [template](/guide/ownsand/snapshots-and-templates) from one prepared sandbox and export its snapshot. Other devices with the same operating system and architecture then download it when they need it.

## Next steps

- [Larger Linux images](/guide/ownsand/larger-linux-image): build an image from a Linux distribution.
- [Snapshots and templates](/guide/ownsand/snapshots-and-templates): install tools in a sandbox and keep the result.
