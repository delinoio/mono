# Windows devices

A Windows device runs Linux sandboxes and Windows sandboxes with Hyper-V.

## Requirements

| Item        | Requirement                                                                                   |
| ----------- | --------------------------------------------------------------------------------------------- |
| Windows     | Windows Server, or Windows 11 Pro, Enterprise or Education. Windows 11 Home has no Hyper-V    |
| Processor   | x64 or Arm64 (`amd64` or `arm64`). Windows sandboxes and the Windows image build need x64     |
| Hyper-V     | Enabled                                                                                       |
| Permissions | An elevated prompt for all agent commands. The service runs as `SYSTEM`                       |
| Network     | Outbound connections to the hosts in the [firewall table](/guide/ownsand/networking#firewall) |

To enable Hyper-V, open PowerShell as administrator, run the command for your edition, and restart the computer.

On Windows 11:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

On Windows Server:

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## Install the agent

Do all steps in PowerShell as administrator.

1. Do [step 1](/guide/ownsand/quickstart#create-an-organization) and [step 2](/guide/ownsand/quickstart#link-billing) of the quickstart to select your organization and link a billing account.
2. Download `ownsand-agent-windows-amd64.exe` (or `ownsand-agent-windows-arm64.exe` on Windows on Arm) and `SHA256SUMS` from the newest [device agent release](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Compare the hash with the entry in `SHA256SUMS`. On Windows on Arm, replace `ownsand-agent-windows-amd64.exe` with `ownsand-agent-windows-arm64.exe` in this step and the next:

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. Rename the file and move it to a folder that only administrators can change. The next steps use `ownsand-agent.exe` in the current folder.

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. Run this command and keep the terminal open. Open the link on your phone or computer within 10 minutes. Sign in, select the organization, check the device name and enter the code from the terminal to approve enrollment:

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. Install at least one base image from the next sections.
7. Install and start the service:

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. Check the device with `.\ownsand-agent.exe status`. The connection is `connected`, and the check `hyper-v` is `passed`.
9. In the console, open **Devices**, select the device, and set its limits.

`service install` installs the recovery launcher (`ownsand-service.exe`) and a versioned copy of the agent in `C:\Program Files\OwnSand Agent`. The service starts the launcher, and updates replace the agent payload.

## Add the Linux base image

To use the [image that Delino provides](/guide/ownsand/base-images#download-the-linux-image), run `.\ownsand-agent.exe image install`, and go to [the Windows base image](#windows-base-image) if you need it.

You can also build a small image with a shell script. Run it on Linux, on a Mac, or in WSL with Docker, and use the architecture `amd64` (or `arm64` on Windows on Arm):

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

Then copy `vmlinux` and `rootfs.ext4` to the device. In PowerShell as administrator, go to the folder with the two files and run:

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

Enroll the device before you create this folder, because enrollment creates the state directory with the correct access rights.

To use a full Linux distribution, make a [larger Linux image](/guide/ownsand/larger-linux-image).

## Add the Windows base image {#windows-base-image}

The agent builds the image from a Windows installation ISO for x64. You provide the ISO. Your organization is responsible for the license terms of Windows. Delino does not provide an ISO or a product key.

1. On a computer with Git and Go 1.26.1 or later, build the guest helper from the source of your agent version. In a `bash` shell:

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. Copy `ownsand-guest.exe` into the folder of the agent.
3. Build the image:

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

At the end, the command prints `Built the Windows base image`. The running agent reports the new image to OwnSand. You do not need to restart it.

| Flag             | Default                                               | Meaning                                         |
| ---------------- | ----------------------------------------------------- | ----------------------------------------------- |
| `--os`           | `windows` on a Windows device                         | Guest operating system                          |
| `--iso`          | none, required                                        | Installation ISO                                |
| `--edition`      | `1`                                                   | Index or name of the Windows edition in the ISO |
| `--guest-binary` | `ownsand-guest.exe` next to the agent, then on `PATH` | Guest helper for x64 Windows                    |
| `--disk-gib`     | `32`, at least `16`                                   | Size of the image disk                          |
| `--cpus`         | `2`                                                   | vCPUs of the virtual machine for the build      |
| `--memory-mib`   | `4096`                                                | Memory of the virtual machine for the build     |

One ISO can contain several editions, for example one with a desktop and one without. To list the indexes, mount the ISO and run this command with its drive letter:

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

A Windows sandbox runs commands as `LocalSystem`. A sandbox from an image of a Windows client edition needs at least 2 vCPUs and 4096 MiB of memory.

**Warning:** Windows sandboxes have no network access in this version. In the console, the **Create a sandbox** form selects **No network** for the Windows base image and Windows snapshots. For a template of a Windows sandbox, select **No network** yourself. In the CLI, use `--network none`. OwnSand rejects a Windows sandbox with outbound access.

## Service {#service}

| Task                 | Command                                                      |
| -------------------- | ------------------------------------------------------------ |
| Start                | `sc.exe start ownsand-agent`                                 |
| Stop                 | `sc.exe stop ownsand-agent`                                  |
| Read the log         | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| Read the agent state | `.\ownsand-agent.exe status`                                 |

The service starts with Windows and restarts 5 seconds after a failure. If it cannot open its log, it writes an error to the Windows Application event log with the source `ownsand-agent`.

**Warning:** By default, stopping or restarting the service ends every sandbox on the device, including [paused sandboxes](/guide/ownsand/sandboxes#pause). Before planned work, [drain the device](/guide/ownsand/manage-devices#drain).

## Limits

- A Linux sandbox's disk can be at most 2040 GiB.
- Hyper-V needs a memory size with an even number of MiB. If you request an odd memory size, OwnSand counts 1 MiB more against the device limit.
- Snapshots of sandboxes on Windows devices contain only the disk, not the memory.

## Next steps

- [Manage devices](/guide/ownsand/manage-devices): limits, updates and removal.
- [Snapshots and templates](/guide/ownsand/snapshots-and-templates): keep a prepared disk.
