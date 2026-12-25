# 下载

命令行工具和 OwnSand 设备代理均以单个可执行文件的形式发布在 GitHub Releases 上。本页介绍如何选择、校验、安装、更新和卸载这些文件。

## 选择文件

本页不涵盖 `byoa` 命令。有关其安装方法，请参阅 [BYOA 指南](/zh-Hans/guide/byoa/command-line)。

每个工具都单独发布版本。发布名称由工具名称、`@` 字符和版本号组成，例如 `ownsand-cli@<version>`。GitHub 上的 **Latest** 标签仅标记所有工具中最新发布的版本，因此请选择你所需工具的发布版本。

| 工具             | 发布版本                                                                                   | 许可证                             |
| ---------------- | ------------------------------------------------------------------------------------------ | ---------------------------------- |
| OwnSand CLI      | [ownsand-cli](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)       | Apache 许可证 2.0                  |
| OwnSand 设备代理 | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | 功能源代码许可证（`FSL-1.1-ALv2`） |
| SandRun CLI      | [sandrun-cli](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)       | Apache 许可证 2.0                  |
| Delino Gateway   | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Apache 许可证 2.0                  |

Intel 和 AMD 处理器请选择 `amd64`。Apple 芯片和其他 64 位 ARM 处理器请选择 `arm64`。

| 系统             | OwnSand CLI                 | SandRun CLI                 | OwnSand 设备代理                  |
| ---------------- | --------------------------- | --------------------------- | --------------------------------- |
| Linux，`amd64`   | `ownsand-linux-amd64`       | `sandrun-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux，`arm64`   | `ownsand-linux-arm64`       | `sandrun-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS，`amd64`   | `ownsand-darwin-amd64`      | `sandrun-darwin-amd64`      | 不提供                            |
| macOS，`arm64`   | `ownsand-darwin-arm64`      | `sandrun-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows，`amd64` | `ownsand-windows-amd64.exe` | `sandrun-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows，`arm64` | `ownsand-windows-arm64.exe` | `sandrun-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway 仅适用于 Linux：

- **压缩包：** `delino-gateway-v<version>-linux-amd64.tar.gz` 或 `delino-gateway-v<version>-linux-arm64.tar.gz`。压缩包包含可执行文件 `delino-gateway` 和许可证文件。
- **容器镜像：** `ghcr.io/delinoio/mono/delino-gateway:v<version>`。Docker 会自动选择架构。

每个发布版本还包含许可证文件和校验和列表 `SHA256SUMS`。这些工具均不通过 Homebrew、WinGet 或 Linux 软件包仓库提供。

## 下载文件和校验和列表

从同一个发布版本下载适用于你系统的文件和 `SHA256SUMS`，并将两者保存到同一目录。你可以使用浏览器或命令下载。以下示例下载适用于搭载 Apple 芯片的 Mac 的 OwnSand CLI。请将 `<version>` 替换为发布页面上的版本号：

```sh
release="https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
curl -fLO "$release/ownsand-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

在 Windows 上使用 PowerShell：

```powershell
$release = "https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
Invoke-WebRequest "$release/ownsand-windows-amd64.exe" -OutFile ownsand-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## 校验下载的文件 {#check}

通过校验和可以确认文件完整且与发布版本中列出的文件一致。

在 Linux 上：

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

在 macOS 上：

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

命令必须输出你的文件名和 `OK`，例如 `ownsand-darwin-arm64: OK`。如果输出 `FAILED`，请删除该文件并重新下载。

在 Windows 上，请在第一行设置你的文件名：

```powershell
$file = "ownsand-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

最后一条命令必须输出 `True`。

## 在 Linux 和 macOS 上安装

将文件以简短的名称安装到 `PATH` 中的某个目录。完成此步骤后，下载文件的原始名称就不再重要。

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 ownsand-darwin-arm64 /usr/local/bin/ownsand
```

其他文件也使用相同的命令安装：

| 下载的文件               | 安装路径                       |
| ------------------------ | ------------------------------ |
| `ownsand-<system>`       | `/usr/local/bin/ownsand`       |
| `sandrun-<system>`       | `/usr/local/bin/sandrun`       |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

安装 Delino Gateway 时，请先解压压缩包：

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

要检查安装是否成功，请打开一个新终端并运行以下命令之一：

```sh
ownsand help
sandrun version
ownsand-agent version
```

`ownsand help` 会输出命令列表。OwnSand CLI 没有用于输出版本号的命令。

### macOS 和 Gatekeeper {#gatekeeper}

macOS 版文件均已使用 Apple 开发者 ID 签名并通过 Apple 公证。通过浏览器下载文件时，macOS 会将其标记为下载的文件，Gatekeeper 会在你首次运行时对其进行检查。这些文件可以通过检查，因此无需移除该标记或更改安全设置。首次运行时可能需要连接互联网，因为 macOS 会向 Apple 查询公证记录。

如果 macOS 提示无法检查该文件，请勿选择**仍要打开**。请再次核对校验和，并确保文件来自发布页面。

如果终端显示 `permission denied`，则表示文件没有执行权限。请使用上面的 `install` 命令，或对该文件运行 `chmod +x`。

## 在 Windows 上安装

以下命令会为当前用户安装 OwnSand CLI，并将其所在目录添加到用户的 `Path` 环境变量中：

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force ownsand-windows-amd64.exe "$dir\ownsand.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

打开一个新终端并运行 `ownsand help`。对于 SandRun CLI，请将文件移动到 `$dir\sandrun.exe`。不要将该目录重复添加到 `Path`。

Windows 版文件没有代码签名，因此在打开通过浏览器下载的文件时，Windows 可能会显示警告。请先核对校验和。要移除下载标记，请对该文件运行 `Unblock-File`。

设备代理以 Windows 服务的形式运行。有关其安装方法，请参阅 [OwnSand 指南](/zh-Hans/guide/ownsand)。

## 授予工具访问权限 {#access}

命令行工具使用 API 密钥：

- **OwnSand CLI：** 在 [OwnSand 控制台](https://ownsand.delino.io)的 **API 密钥**页面创建组织密钥，并将其设为 `OWNSAND_API_KEY` 的值。
- **SandRun CLI：** 在 [SandRun 控制台](https://sandrun.delino.io)的 **API 密钥**页面创建个人密钥，并将其设为 `SANDRUN_API_KEY` 的值。此密钥仅适用于开发会话和 MCP 服务器。

在 Bash 中，以下命令会读取密钥而不显示输入内容：

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

这些工具还提供 `ownsand login` 和 `sandrun login` 命令。目前，这些命令在已发布的文件中尚不可用：运行时会停止并显示以 `logto: the tenant endpoint and the application ID are required` 开头的错误消息。请使用 API 密钥，或在控制台中完成操作。

## 更新 {#update}

命令行工具不会自动更新，也不会提示有新版本可用。要更新工具，请下载新文件，校验后覆盖安装到旧文件的位置。

要在 Linux 上更新设备代理，请安装新文件并重启服务：

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**警告：** 重启代理会终止设备上所有正在运行的沙箱。请等到设备上没有正在运行的沙箱后再重启。OwnSand 组织设置中的**代理版本策略**决定了该组织的设备安装哪个版本。有关代理的介绍，请参阅 [OwnSand 指南](/zh-Hans/guide/ownsand)。

更新 Delino Gateway 前，请先阅读 [Delino Gateway 指南](/zh-Hans/guide/gateway)。

## 卸载 {#uninstall}

1. 删除可执行文件。在 Linux 和 macOS 上：

   ```sh
   sudo rm /usr/local/bin/ownsand
   sudo rm /usr/local/bin/sandrun
   ```

   在 Windows 上，从 `%LOCALAPPDATA%\Programs\Delino` 中删除 `ownsand.exe` 或 `sandrun.exe`。

2. 如果工具的设置目录存在，请将其删除：

   | 系统    | OwnSand CLI                             | SandRun CLI                             |
   | ------- | --------------------------------------- | --------------------------------------- |
   | Linux   | `~/.config/ownsand`                     | `~/.config/sandrun`                     |
   | macOS   | `~/Library/Application Support/ownsand` | `~/Library/Application Support/sandrun` |
   | Windows | `%AppData%\ownsand`                     | `%AppData%\sandrun`                     |

3. 在控制台中打开 **API 密钥**页面，吊销该工具使用的密钥。

卸载设备代理前，请先在 OwnSand 控制台中移除设备。有关设备的介绍，请参阅 [OwnSand 指南](/zh-Hans/guide/ownsand)。

## 后续步骤

- [设置 OwnSand](/zh-Hans/guide/ownsand)。
- [设置 SandRun](/zh-Hans/guide/sandrun)。
- [启动 Delino Gateway](/zh-Hans/guide/gateway)。
