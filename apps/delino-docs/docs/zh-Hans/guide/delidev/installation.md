# 安装和更新 DeliDev

打开 [DeliDev 发布页面](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)。选择标签为 `@apps/delidev@<version>` 的已发布版本。下载该版本的安装程序和 `SHA256SUMS`。打开安装程序前，请使用安装程序的文件名[核对校验和](/zh-Hans/guide/getting-started/downloads#check)。

## 选择桌面版安装程序

- **macOS：**如果您的 Mac 搭载 Apple 芯片，请选择 `arm64` 磁盘映像；如果搭载 Intel 处理器，请选择 `x64` 磁盘映像。打开 `.dmg`，将 DeliDev 复制到“应用程序”文件夹，然后打开复制后的应用。`.app.tar.gz` 压缩包用于更新。DeliDev 需要 macOS 13 或更高版本。
- **Windows x64：**运行文件名以 `setup.exe` 结尾的安装程序。该程序会为您的用户账户安装应用，无需管理员权限。
- **Linux x64：**使用软件包管理器打开 `.deb` 或 `.rpm` 文件。如果您需要独立运行的版本，请下载 AppImage，在文件属性中将其标记为可执行文件，然后打开它。

移动版仅供内部测试。这些桌面版文件无法在手机上安装。

## 更新应用

macOS 版、Windows 版和 AppImage 启动时会检查更新、下载更新并验证签名。退出应用即可安装已通过验证的更新，重新打开应用即可运行新版本。在 macOS 上，您需要对应用及其所在文件夹都具有写入权限。否则，请使用新的磁盘映像手动安装。

如果您使用 Debian 或 RPM 软件包安装了应用，请下载并校验新软件包，然后使用软件包管理器安装。重启应用后，在**设置**中查看版本号。
