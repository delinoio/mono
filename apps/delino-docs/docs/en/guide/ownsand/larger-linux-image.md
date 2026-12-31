# Larger Linux images

The small Linux base image has no package manager and no shared libraries. This page shows how to build a root file system from a Linux distribution, with the packages that you choose, and install it on a device. [SandRun](/guide/sandrun) needs an image like this.

You build only the file `rootfs.ext4`. The kernel is still the `vmlinux` that the device already has.

## What the image needs

- One ext4 file system in a file, without a partition table.
- The OwnSand guest helper as `/sbin/init`. OwnSand uses it to run commands and copy files. It is a static Linux executable, so it works in any distribution.
- The same architecture as the device: `amd64` or `arm64`.
- `/etc/resolv.conf` as a regular file, not as a symbolic link. The guest helper writes the name server into it at each start.
- An entry for `localhost` in `/etc/hosts`.

The example on this page does all of this, and it does not need root access on your computer.

## Before you start

You need Git, Docker, and Go 1.26.1 or later. If the device has no Linux image yet, first [download or build one](/guide/ownsand/base-images#linux-image). You need its `vmlinux`.

The commands use `amd64`. For an `arm64` device, replace `amd64` with `arm64` in each command.

## 1. Build the guest helper {#build-the-guest-helper}

Use the source of the agent version that runs on the device. `ownsand-agent version` prints it.

```sh
git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
mkdir ownsand-rootfs
cd ownsand-source
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ../ownsand-rootfs/ownsand-guest ./cmds/ownsand-guest
cp cmds/ownsand-guest/LICENSE ../ownsand-rootfs/LICENSE
cd ../ownsand-rootfs
```

`CGO_ENABLED=0` makes the executable static. The guest helper uses the Functional Source License, and its license file must stay in the image.

## 2. Write the Dockerfile {#write-the-dockerfile}

Save this file as `Dockerfile` in the directory `ownsand-rootfs`. Change the list of packages to suit your work.

```dockerfile
FROM debian:trixie AS rootfs
RUN apt-get update \
  && apt-get install -y --no-install-recommends \
    bash build-essential ca-certificates curl git jq openssh-client \
    python3 tar unzip wget xz-utils zstd \
  && rm -rf /var/lib/apt/lists/*
COPY ownsand-guest /usr/sbin/ownsand-guest
COPY LICENSE /usr/share/licenses/ownsand-guest/LICENSE
RUN ln -sf ownsand-guest /usr/sbin/init && mkdir -p /var/lib/ownsand-guest

FROM debian:trixie AS image
ARG IMAGE_SIZE=4G
RUN apt-get update && apt-get install -y --no-install-recommends e2fsprogs
COPY --from=rootfs / /rootfs
RUN printf '127.0.0.1 localhost sandbox\n::1 localhost\n' > /rootfs/etc/hosts \
  && rm -f /rootfs/etc/resolv.conf && : > /rootfs/etc/resolv.conf \
  && truncate -s "$IMAGE_SIZE" /rootfs.ext4 \
  && mkfs.ext4 -q -F -L ownsand-root -d /rootfs /rootfs.ext4

FROM scratch
COPY --from=image /rootfs.ext4 /
```

The first stage is the content of the image. The second stage puts it into an ext4 file system. The last stage contains only the result.

To use another distribution, change the first stage. In Debian, Ubuntu and Fedora, `/sbin` is a link to `/usr/sbin`, so `/usr/sbin/init` is also `/sbin/init`. In a distribution where `/sbin` is a separate directory, create the link `/sbin/init` instead.

## 3. Build the image {#build-the-image}

```sh
docker build --platform linux/amd64 --output type=local,dest=out .
```

The result is `out/rootfs.ext4`. If `mkfs.ext4` reports `Could not allocate block`, the content does not fit. Set a larger size:

```sh
docker build --platform linux/amd64 --build-arg IMAGE_SIZE=8G --output type=local,dest=out .
```

`IMAGE_SIZE` is also the smallest disk that a sandbox from this image can have, so keep it small. The file system in each sandbox grows to the disk size that you request.

## 4. Install the image on the device {#install-the-image}

Copy `out/rootfs.ext4` to the device, and install it. The paths for macOS and Windows are in [Base images](/guide/ownsand/base-images#linux-image).

On a Linux device:

```sh
sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
sudo install -m 0600 rootfs.ext4 /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

You do not need to restart the agent. New sandboxes use the new image.

## 5. Test the image {#test-the-image}

Create a sandbox with a disk at least as large as the image. The value of `--disk` is in GiB.

```sh
delino ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 2h
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'head -2 /etc/os-release; df -h /; git --version'
```

The output shows the distribution's name, a root file system of about 10 GiB and the Git version. To check the network and the package manager:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y --no-install-recommends file'
```

If the sandbox ends in the state `failed`, see [Troubleshooting](/guide/ownsand/troubleshooting#create-failed).

## Differences from an installed system

- `systemd` does not run. Commands such as `systemctl` fail, and packages do not start their services. Start a service with its own command.
- `HOME` is `/root`. A guest helper from agent version 0.4.3 or earlier sets it to `/`. With such a helper, use `--env HOME=/root` if a program needs the home directory of root.
- Commands run as `root`. To run a program as another user, create the user in the Dockerfile and use a command such as `runuser`.
- The kernel stays the same as before and has no modules. Docker, FUSE file systems and VPN programs that need a kernel module do not work.
- `/tmp` is in memory and can use at most half of the sandbox's memory. For large temporary files, set `TMPDIR` to a directory on the disk, such as `/var/tmp`.

## Add tools later

There are two ways to add tools:

- **Change the Dockerfile** and install the new image. Use this for tools that all sandboxes need. You can repeat the build.
- **Make a template.** Create a sandbox, install the tools with `delino ownsand sandbox exec`, take a snapshot, and make a [template](/guide/ownsand/snapshots-and-templates). You do not need access to the device for this.

## Next steps

- [Snapshots and templates](/guide/ownsand/snapshots-and-templates): start sandboxes with your tools already installed.
- [SandRun](/guide/sandrun): use the image or a template for GitHub Actions jobs and dev sessions.
