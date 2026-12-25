# OwnSand

OwnSand turns the devices that your team owns into a private sandbox cloud. People and programs create, use and delete isolated sandboxes on those devices.

## How OwnSand works

- A **device** is a machine that runs the OwnSand device agent. It belongs to one organization.
- A **sandbox** is a virtual machine on one device. It stays on that device until it ends.
- Each sandbox has an idle limit and a maximum lifetime of up to 7 days. OwnSand deletes the sandbox when it reaches one of them.
- A **snapshot** saves the state of a sandbox. A **template** gives a snapshot a name, so that you can create sandboxes from it.

## Supported devices

| Device  | Sandboxes      | Requirements                                                                    |
| ------- | -------------- | ------------------------------------------------------------------------------- |
| Linux   | Linux          | `amd64` or `arm64` with access to `/dev/kvm`                                    |
| macOS   | Linux, macOS   | Apple silicon                                                                   |
| Windows | Linux, Windows | Windows Server or Windows 11 Pro, Enterprise or Education, with Hyper-V enabled |

- A sandbox has the same processor architecture as its device.
- One Mac runs at most two macOS sandboxes at the same time.
- Windows sandboxes have no network access in this version.

## Set up an organization

1. Sign in to the [OwnSand console](https://ownsand.delino.io) and create an organization.
2. Prepare a [billing account](/guide/accounts-billing) with an active subscription and credit.
3. In the console, open **Settings**, and then **Billing & Usage**. Link the billing account. Only the organization owner can link it.

## Add a Linux device

1. Install [Firecracker](https://github.com/firecracker-microvm/firecracker/releases) `v1.17.0`, and make sure that `firecracker`, `ip` and `nft` are on the system `PATH`.
2. Download the [device agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) for your architecture, and install it:

   ```sh
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

3. Build the Linux base image. The build needs Git, Go and Docker. For an `arm64` device, use `arm64` in the build command.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
   ```

4. In the console, open **Enrollment tokens** and select **Create token**. A token adds one device and expires within 24 hours.
5. Enroll the device. Paste the token when the command waits for input, and then press Enter.

   ```sh
   sudo ownsand-agent enroll
   ```

6. Install the base image, and start the service:

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

7. In the console, open **Devices**, select the device and set its limits. A new device runs no sandboxes until an admin sets the limits.

To check the device, run `sudo ownsand-agent status`.

The Linux base image from step 3 contains only a shell and the basic commands of BusyBox. It has no Bash, package manager or shared libraries. To run other software, replace `rootfs.ext4` with an ext4 image of a Linux distribution that has the `ownsand-guest` helper as `/sbin/init`. Delino does not supply such an image.

On macOS and Windows, you also build the macOS or Windows base image on the device, with `ownsand-agent image build`. Your organization is responsible for the license terms of these operating systems.

## Create a sandbox

You can create a sandbox in the console. To use the [OwnSand CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true), first create a key in **API keys** in the console. Then give the key to the CLI:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
```

Create a sandbox. The memory is in MiB, and the disk is in GiB.

```sh
ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 8h
```

Use the sandbox ID from the output to copy a file, run a command and delete the sandbox:

```sh
ownsand file write <sandbox-id> /tmp/notes.txt --from notes.txt
ownsand sandbox exec <sandbox-id> -- cat /tmp/notes.txt
ownsand sandbox delete <sandbox-id>
```

A sandbox can connect to the internet by default, but not to the device or its local network. To remove all network access, add `--network none`.

## Next steps

- [Accounts and billing](/guide/accounts-billing) lists the OwnSand prices.
- [SandRun](/guide/sandrun) runs CI jobs and coding agents on the same devices.
