# 下载

命令行工具和 OwnSand 设备代理程序均以单个可执行文件的形式在 GitHub Releases 上提供。本页介绍如何选择、校验、安装、更新和卸载这些工具。

## 选择文件

如需桌面应用，请参阅[安装 DeliDev](/zh-Hans/guide/delidev/installation)。如需使用 `byoa` 命令，请参阅 [BYOA 指南](/zh-Hans/guide/byoa/command-line)。您无需安装 CLI，即可在浏览器中使用 [SandCrew](/zh-Hans/guide/sandcrew) 和 [SandFlow](/zh-Hans/guide/sandflow)。

每个工具都单独发布版本。发布名称由工具名称、`@` 字符和版本号组成，例如 `delino-cli@<version>`。在 GitHub 上，**Latest** 标签仅标记所有工具中最近发布的版本，因此请务必选择您所需工具的发布版本。

| 工具                 | 发布版本                                                                                   | 许可证                             |
| -------------------- | ------------------------------------------------------------------------------------------ | ---------------------------------- |
| Delino CLI           | [delino-cli](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | Apache 许可证 2.0                  |
| OwnSand 设备代理程序 | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | 功能源代码许可证（`FSL-1.1-ALv2`） |
| Delino Gateway       | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Apache 许可证 2.0                  |

Delino CLI 对应的命令是 `delino`。它包含 OwnSand 的命令（`delino ownsand`）、SandCrew 的命令（`delino sandcrew`）、SandFlow 的命令（`delino sandflow`）、SandRun 的命令（`delino sandrun`）以及 Delino MCP 服务器（`delino mcp`）。它取代了原先独立的 `ownsand` 和 `sandrun` 工具，这两个工具不再发布新版本。

对于 Intel 和 AMD 处理器，请选择 `amd64`。对于 Apple 芯片和其他 64 位 ARM 处理器，请选择 `arm64`。

| 系统             | Delino CLI                 | OwnSand 设备代理程序              |
| ---------------- | -------------------------- | --------------------------------- |
| Linux，`amd64`   | `delino-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux，`arm64`   | `delino-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS，`amd64`   | `delino-darwin-amd64`      | 不提供                            |
| macOS，`arm64`   | `delino-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows，`amd64` | `delino-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows，`arm64` | `delino-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway 仅支持 Linux：

- **压缩包：**`delino-gateway-v<version>-linux-amd64.tar.gz` 或 `delino-gateway-v<version>-linux-arm64.tar.gz`。压缩包包含可执行文件 `delino-gateway` 和许可证文件。
- **容器镜像：**`ghcr.io/delinoio/mono/delino-gateway:v<version>`。Docker 会自动选择架构。

每个发布版本还包含许可证文件和校验和列表 `SHA256SUMS`。这些工具均无法通过 Homebrew、WinGet 或 Linux 软件包仓库获取。

## 下载文件和校验和列表

从同一发布版本下载适用于您系统的文件和 `SHA256SUMS`，并将它们保存到同一目录。您可以使用浏览器或命令下载。以下示例下载适用于搭载 Apple 芯片的 Mac 的 Delino CLI。请将 `<version>` 替换为发布页面上的版本号：

```sh
release="https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
curl -fLO "$release/delino-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

在 Windows 上使用 PowerShell：

```powershell
$release = "https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
Invoke-WebRequest "$release/delino-windows-amd64.exe" -OutFile delino-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## 校验下载的文件 {#check}

通过校验和可以确认文件是否完整，以及是否与发布版本中列出的文件一致。

在 Linux 上：

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

在 macOS 上：

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

命令必须输出您的文件名和 `OK`，例如 `delino-darwin-arm64: OK`。如果输出 `FAILED`，请删除该文件并重新下载。

在 Windows 上，请在第一行设置您的文件名：

```powershell
$file = "delino-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

最后一条命令必须输出 `True`。

## 在 Linux 和 macOS 上安装

使用简短的名称将文件安装到 `PATH` 中的某个目录。完成此步骤后，下载文件的原始名称就不再重要了。

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 delino-darwin-arm64 /usr/local/bin/delino
```

其他文件也使用相同的命令安装：

| 下载的文件               | 安装路径                       |
| ------------------------ | ------------------------------ |
| `delino-<system>`        | `/usr/local/bin/delino`        |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

对于 Delino Gateway，请先解压压缩包：

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

要检查安装是否成功，请打开一个新终端并运行以下命令之一：

```sh
delino version
ownsand-agent version
```

`delino help` 会输出命令和服务列表。

### macOS 与 Gatekeeper {#gatekeeper}

macOS 版文件均已使用 Apple 开发者 ID 签名，并通过了 Apple 的公证。通过浏览器下载文件时，macOS 会将其标记为下载的文件，Gatekeeper 会在您首次运行该文件时进行检查。这些文件能够通过检查，因此您无需移除该标记或更改安全设置。首次运行时可能需要连接互联网，因为 macOS 会向 Apple 请求公证记录。

如果 macOS 提示无法检查该文件，请勿选择**仍要打开**。请重新核对校验和，并确认文件来自发布页面。

如果终端显示 `permission denied`，则表示文件没有执行权限。请使用上面的 `install` 命令，或对该文件运行 `chmod +x`。

## 在 Windows 上安装

以下命令会为您的用户账户安装 Delino CLI，并将其所在目录添加到您的 `Path` 环境变量中：

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force delino-windows-amd64.exe "$dir\delino.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

打开一个新终端并运行 `delino help`。以后更新文件时，请勿将该目录重复添加到 `Path`。

Windows 版文件没有代码签名，因此在您打开通过浏览器下载的文件时，Windows 可能会显示警告。请先核对校验和。如需移除下载标记，请对该文件运行 `Unblock-File`。

设备代理程序以 Windows 服务的形式运行。安装方法请参阅 [OwnSand 指南](/zh-Hans/guide/ownsand)。

## 为工具授予访问权限 {#access}

Delino CLI 为每项服务分别使用一个 API 密钥：

- **OwnSand：**在 [OwnSand 控制台](https://console.delino.io/products/ownsand)中，打开 **API 密钥**。创建[个人或组织密钥](/zh-Hans/guide/ownsand/organizations#api-keys)，并将其设为 `OWNSAND_API_KEY` 环境变量的值。
- **SandRun：**在 [SandRun 控制台](https://console.delino.io/products/sandrun)的 **API 密钥**页面中创建个人密钥，并将其设为 `SANDRUN_API_KEY` 环境变量的值。此密钥仅适用于 SandRun 开发会话和 SandRun MCP 操作。
- **SandCrew 和 SandFlow：**Delino Console 不为这两项服务提供 **API 密钥**页面。请先为已注册的 Logto 租户和应用配置 `DELINO_LOGTO_ENDPOINT` 和 `DELINO_LOGTO_APP_ID`，通过 `delino login` 以 Logto 用户身份登录，再通过 CLI 创建个人密钥（现有 API 密钥无法管理密钥）。使用 `--org`、`SANDCREW_ORG` 或 `SANDFLOW_ORG` 选择组织，运行 `delino sandcrew api-key create --name <name>` 或 `delino sandflow api-key create --name <name>`，并将返回的密钥设为 `SANDCREW_API_KEY` 或 `SANDFLOW_API_KEY`。使用同一命令组中的 `api-key list` 和 `api-key revoke <api-key-id>` 管理密钥。由于 `SANDCREW_API_KEY` 和 `SANDFLOW_API_KEY` 优先于已保存的 Logto 登录凭据，运行 `api-key` 命令前请先临时取消设置 `SANDCREW_API_KEY` 或 `SANDFLOW_API_KEY`。如果没有已注册的 Logto CLI 应用，请在 [Delino Console](https://console.delino.io) 中使用 SandCrew 和 SandFlow。

在 Bash 中，以下命令可在不显示密钥的情况下读取密钥：

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

CLI 还提供 `delino login` 命令，可让您一次登录所有服务。已发布的二进制文件不含内置 Logto 设置，因此除非您为已注册的租户和应用程序设置了 `DELINO_LOGTO_ENDPOINT` 和 `DELINO_LOGTO_APP_ID`，否则 `delino login` 会因 `logto: the tenant endpoint and the application ID are required` 而停止运行。否则，请使用 API 密钥，或在控制台中完成操作。

## 更新 {#update}

命令行工具不会自动更新，也不会通知您有新版本可用。要更新工具，请下载新文件，校验后覆盖安装旧文件。

要更新 Linux 上的设备代理程序，请安装新文件并重启服务：

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**警告：**重启代理程序会终止设备上所有正在运行的沙箱。请等到设备上没有沙箱运行时再重启。OwnSand 组织设置中的**代理程序版本策略**决定了该组织的设备安装哪个版本。有关代理程序的更多信息，请参阅 [OwnSand 指南](/zh-Hans/guide/ownsand)。

要更新 Delino Gateway，请先阅读 [Delino Gateway 指南](/zh-Hans/guide/gateway)。

## 卸载 {#uninstall}

1. 撤销该工具使用的密钥。对于 OwnSand 和 SandRun，请在控制台中打开 **API 密钥**。对于 SandCrew 和 SandFlow，请在删除可执行文件和设置目录之前，在以 Logto 用户身份登录的状态下先临时取消设置 `SANDCREW_API_KEY` 或 `SANDFLOW_API_KEY`，再运行 `delino sandcrew api-key revoke <api-key-id>` 或 `delino sandflow api-key revoke <api-key-id>`。

2. 删除可执行文件。在 Linux 和 macOS 上：

   ```sh
   sudo rm /usr/local/bin/delino
   ```

   在 Windows 上，从 `%LOCALAPPDATA%\Programs\Delino` 中删除 `delino.exe`。

3. 如果存在设置目录，请将其删除：

   | 系统    | 目录                                   |
   | ------- | -------------------------------------- |
   | Linux   | `~/.config/delino`                     |
   | macOS   | `~/Library/Application Support/delino` |
   | Windows | `%AppData%\delino`                     |

卸载设备代理程序之前，请先在 OwnSand 控制台中移除该设备。有关设备的更多信息，请参阅 [OwnSand 指南](/zh-Hans/guide/ownsand)。

## 后续步骤

- [设置 OwnSand](/zh-Hans/guide/ownsand)。
- [设置 SandRun](/zh-Hans/guide/sandrun)。
- [启动 Delino Gateway](/zh-Hans/guide/gateway)。
