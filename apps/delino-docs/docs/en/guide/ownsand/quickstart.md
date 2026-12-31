# Quickstart

This guide adds one Linux device, creates a sandbox on it and runs a command. For another operating system, do steps 1 and 2 here, then follow the page for [macOS devices](/guide/ownsand/macos-devices) or [Windows devices](/guide/ownsand/windows-devices).

## Before you start

You need:

- A Linux machine with an `amd64` or `arm64` processor, `systemd`, root access and hardware virtualization. A cloud virtual machine works only if it supports nested virtualization.
- Git, Docker, and Go 1.26.1 or later, to build the base image. You can build the image on another computer and copy it. You do not need these tools if you [download the image](/guide/ownsand/base-images#download-the-linux-image) that Delino provides.
- A Delino account. You can create one when you sign in.

Check that the machine has access to KVM:

```sh
test -r /dev/kvm && test -w /dev/kvm && echo "KVM is available"
```

Run the check as root. If it prints nothing, enable virtualization in the machine's firmware or in its hypervisor's settings.

## 1. Select your organization {#create-an-organization}

1. Sign in to [Delino Console](https://console.delino.io). Delino creates your personal organization automatically.
2. To work with a team, select **Create organization**, and enter a name and URL. You become the owner.
3. In your organization, open **OwnSand**.
4. Open **Settings**, and copy the **Organization ID**. You need it later.

## 2. Link a billing account {#link-billing}

A new organization is blocked until it has a billing account. While it is blocked, you cannot add devices or create sandboxes.

1. Prepare a [billing account](/guide/accounts-billing) with an active subscription and credit.
2. In Delino Accounts, open **Organizations** in the billing account. Enter the organization slug and select **Link services**.

The blocked message at the top of the console disappears.

## 3. Install the device agent {#install-the-agent}

Do these steps on the Linux machine. In the console, **Add a device** on the **Devices** page also shows the download link and the commands that install and enroll the agent.

1. Install `ip` and `nft`. Most distributions have them in the packages `iproute2` (or `iproute`) and `nftables`.
2. Install [Firecracker](https://github.com/firecracker-microvm/firecracker/releases/tag/v1.17.0) `v1.17.0`. For an `arm64` machine, replace `x86_64` with `aarch64`.

   ```sh
   curl -fLO https://github.com/firecracker-microvm/firecracker/releases/download/v1.17.0/firecracker-v1.17.0-x86_64.tgz
   tar -xzf firecracker-v1.17.0-x86_64.tgz
   sudo install -m 0755 release-v1.17.0-x86_64/firecracker-v1.17.0-x86_64 /usr/local/bin/firecracker
   ```

3. Download `ownsand-agent-linux-amd64` or `ownsand-agent-linux-arm64`, and `SHA256SUMS`, from the newest [device agent release](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
4. Check the file, and install it:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

   The first command prints `ownsand-agent-linux-amd64: OK`.

## 4. Build the base image {#build-the-base-image}

Delino also provides a signed Linux image with Debian, `apt-get`, Git and `curl`. To use it, skip this step. In step 5, run `sudo ownsand-agent image install` instead of the two commands that create the image directory and copy the files.

The build downloads and compiles a Linux kernel, so it can take a long time on a small machine.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

For an `arm64` device, use `arm64` as the first argument. The last line of the output starts with `wrote` and names `vmlinux`, `vmlinux.config` and `rootfs.ext4`.

This small image has a shell and the basic BusyBox commands, but no package manager. It is enough for this guide. For real work, build a [larger Linux image](/guide/ownsand/larger-linux-image).

## 5. Enroll the device {#enroll-the-device}

1. Open a terminal on the device. You can use SSH.
2. Start enrollment and keep the terminal open:

   ```sh
   sudo ownsand-agent enroll
   ```

3. Open the link on your phone or computer within 10 minutes. Sign in, select the organization and check the device name. Enter the code from the terminal and approve the device. Only approve requests you started. The command prints `Enrolled device <device-id> in organization <organization-id>`.
4. Install the base image and the service:

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

5. Check the device:

   ```sh
   sudo ownsand-agent status
   ```

   The connection is `connected`, `base images` lists `linux`, and each check is `passed`. If a check fails, see [Troubleshooting](/guide/ownsand/troubleshooting#device-checks).

## 6. Set the device limits {#set-the-limits}

The device list shows **Needs limits** for a new device, which cannot run sandboxes yet.

1. In the console, open **Devices**, and select the device.
2. In **Limits**, enter the total vCPUs, memory in MiB and disk in GiB that all sandboxes together can use. Keep some capacity for the device's operating system.
3. Select **Save limits**.

## 7. Run a command in a sandbox {#run-a-command}

Do these steps on your own computer. The commands use `bash`.

1. Download the [Delino CLI](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true) for your system, and put it on your `PATH` as `delino`. The [command-line tool](/guide/ownsand/cli#install) page has the steps.
2. In the console, open **API keys**, select **Create API key**, enter a name, and select **Create key**. Copy the key. The console shows it only once.
3. Pass the key and the organization ID to the CLI:

   ```bash
   read -rs -p 'API key: ' OWNSAND_API_KEY
   export OWNSAND_API_KEY
   export OWNSAND_ORG=<organization-id>
   ```

4. Create a sandbox. The memory is in MiB, and the disk is in GiB.

   ```sh
   delino ownsand sandbox create --image linux --vcpu 1 --memory 512 --disk 2 --idle-ttl 30m --max-ttl 2h
   ```

   The command waits until the sandbox is ready. The output includes the `sandbox_id` and the line `state: SANDBOX_STATE_RUNNING`.

5. Run a command:

   ```sh
   delino ownsand sandbox exec <sandbox-id> -- uname -a
   ```

6. Copy a file into the sandbox, and read it back:

   ```sh
   echo 'hello from my computer' | delino ownsand file write <sandbox-id> /root/hello.txt
   delino ownsand file read <sandbox-id> /root/hello.txt
   ```

7. Delete the sandbox:

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

   The state is `SANDBOX_STATE_DELETED`.

## Next steps

- [Larger Linux images](/guide/ownsand/larger-linux-image): sandboxes with a package manager and your tools.
- [Sandboxes](/guide/ownsand/sandboxes): all create options and time limits.
- [Organizations and access](/guide/ownsand/organizations): invite your team.
