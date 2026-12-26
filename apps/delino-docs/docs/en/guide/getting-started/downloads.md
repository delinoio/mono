# Downloads

The command-line tools and the OwnSand device agent are single executable files on GitHub Releases. This page explains how to select, check, install, update and remove them.

## Select a file

This page does not cover the `byoa` command. See the [BYOA guide](/guide/byoa/command-line) to install it.

Each tool has its own releases. The name of a release is the name of the tool, an `@` character and the version, for example `ownsand-cli@<version>`. On GitHub, the **Latest** label marks only the newest release across all tools, so select the release of the tool that you need.

| Tool                 | Releases                                                                                   | License                                    |
| -------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| OwnSand CLI          | [ownsand-cli](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)       | Apache License 2.0                         |
| OwnSand device agent | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| SandRun CLI          | [sandrun-cli](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)       | Apache License 2.0                         |
| Delino Gateway       | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Apache License 2.0                         |

Use `amd64` for Intel and AMD processors. Use `arm64` for Apple silicon and other 64-bit ARM processors.

| System           | OwnSand CLI                 | SandRun CLI                 | OwnSand device agent              |
| ---------------- | --------------------------- | --------------------------- | --------------------------------- |
| Linux, `amd64`   | `ownsand-linux-amd64`       | `sandrun-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `ownsand-linux-arm64`       | `sandrun-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `ownsand-darwin-amd64`      | `sandrun-darwin-amd64`      | Not available                     |
| macOS, `arm64`   | `ownsand-darwin-arm64`      | `sandrun-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `ownsand-windows-amd64.exe` | `sandrun-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `ownsand-windows-arm64.exe` | `sandrun-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway is available only for Linux:

- **Archive:** `delino-gateway-v<version>-linux-amd64.tar.gz` or `delino-gateway-v<version>-linux-arm64.tar.gz`. The archive contains the executable `delino-gateway` and the license files.
- **Container image:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. Docker selects the architecture.

Each release also contains the license files and `SHA256SUMS`, the list of checksums. These tools are not available from Homebrew, WinGet or a Linux package repository.

## Download the file and the checksums

Download the file for your system and `SHA256SUMS` from the same release into the same directory. You can use a browser or a command. This example downloads the OwnSand CLI for a Mac with Apple silicon. Replace `<version>` with the version from the release page:

```sh
release="https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
curl -fLO "$release/ownsand-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

In PowerShell on Windows:

```powershell
$release = "https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
Invoke-WebRequest "$release/ownsand-windows-amd64.exe" -OutFile ownsand-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## Check the download {#check}

The checksum shows that the file is complete and matches the one listed in the release.

On Linux:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

On macOS:

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

The command must print the name of your file and `OK`, for example `ownsand-darwin-arm64: OK`. If it prints `FAILED`, delete the file and download it again.

On Windows, set the name of your file in the first line:

```powershell
$file = "ownsand-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

The last command must print `True`.

## Install on Linux and macOS

Install the file under a short name in a directory on your `PATH`. After this step, the name of the downloaded file no longer matters.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 ownsand-darwin-arm64 /usr/local/bin/ownsand
```

Use the same command for the other files:

| Downloaded file          | Install as                     |
| ------------------------ | ------------------------------ |
| `ownsand-<system>`       | `/usr/local/bin/ownsand`       |
| `sandrun-<system>`       | `/usr/local/bin/sandrun`       |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

For Delino Gateway, extract the archive first:

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

To check the installation, open a new terminal and run one of these commands:

```sh
ownsand help
sandrun version
ownsand-agent version
```

`ownsand help` prints the list of commands. The OwnSand CLI has no command that prints its version.

### macOS and Gatekeeper {#gatekeeper}

The macOS files are signed with an Apple Developer ID and notarized by Apple. When a browser downloads a file, macOS marks it as a download, and Gatekeeper checks it the first time you run it. The files pass this check, so you do not have to remove the mark or change a security setting. The first run may need an internet connection, because macOS asks Apple for the notarization record.

If macOS says that it cannot check the file, do not select **Open Anyway**. Compare the checksum again and make sure that the file comes from the release page.

If the terminal shows `permission denied`, the file is not executable. Use the `install` command above, or run `chmod +x` on the file.

## Install on Windows

These commands install the OwnSand CLI for your user account and add its directory to your `Path`:

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force ownsand-windows-amd64.exe "$dir\ownsand.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Open a new terminal and run `ownsand help`. For the SandRun CLI, move the file to `$dir\sandrun.exe`. Do not add the directory to `Path` again.

The Windows files have no code signature, so Windows may show a warning when you open a file that you downloaded with a browser. Check the checksum first. To remove the download mark, run `Unblock-File` on the file.

The device agent runs as a Windows service. See the [OwnSand guide](/guide/ownsand) to install it.

## Give the tools access {#access}

The command-line tools use an API key:

- **OwnSand CLI:** Create an organization key in **API keys** in the [OwnSand console](https://ownsand.delino.io), and set it as `OWNSAND_API_KEY`.
- **SandRun CLI:** Create a personal key in **API keys** in the [SandRun console](https://sandrun.delino.io), and set it as `SANDRUN_API_KEY`. This key works only for dev sessions and the MCP server.

In Bash, this command reads the key without showing it:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

The tools also have the commands `ownsand login` and `sandrun login`, but these do not work in the released files yet. They stop with an error that starts with `logto: the tenant endpoint and the application ID are required`. Use an API key, or do the task in the console.

## Update {#update}

The command-line tools do not update themselves and do not notify you about new versions. To update a tool, download the new file, check it and install it over the old file.

To update the device agent on Linux, install the new file and restart the service:

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Warning:** Restarting the agent ends every running sandbox on the device. Wait until no sandbox is running on the device. The **Agent version policy** in the OwnSand organization's settings decides which version its devices install. See the [OwnSand guide](/guide/ownsand) for more about the agent.

To update Delino Gateway, read the [Delino Gateway guide](/guide/gateway) first.

## Uninstall {#uninstall}

1. Delete the executable file. On Linux and macOS:

   ```sh
   sudo rm /usr/local/bin/ownsand
   sudo rm /usr/local/bin/sandrun
   ```

   On Windows, delete `ownsand.exe` or `sandrun.exe` from `%LOCALAPPDATA%\Programs\Delino`.

2. Delete the settings directory of the tool, if it exists:

   | System  | OwnSand CLI                             | SandRun CLI                             |
   | ------- | --------------------------------------- | --------------------------------------- |
   | Linux   | `~/.config/ownsand`                     | `~/.config/sandrun`                     |
   | macOS   | `~/Library/Application Support/ownsand` | `~/Library/Application Support/sandrun` |
   | Windows | `%AppData%\ownsand`                     | `%AppData%\sandrun`                     |

3. In the console, open **API keys** and revoke the key that the tool used.

Before you remove the device agent, remove the device in the OwnSand console. See the [OwnSand guide](/guide/ownsand) for more about devices.

## Next steps

- [Set up OwnSand](/guide/ownsand).
- [Set up SandRun](/guide/sandrun).
- [Start Delino Gateway](/guide/gateway).
