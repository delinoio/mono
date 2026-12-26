# 发布应用

用户无需了解 `byoa`。只需将可执行文件作为 Tauri 边车程序（sidecar）打包到应用中，添加许可证文件，并决定用户如何获取智能体。

## 各平台所需的文件 {#files}

从 [`byoa@0.2.3` 发布页](https://github.com/delinoio/mono/releases/tag/byoa%400.2.3)下载文件。对于您构建的每个 Rust 目标平台，Tauri 都需要一个可执行文件。文件名由边车程序名称、连字符和目标平台标识符组成。

| 发布文件                 | Rust 目标平台               | 在 `src-tauri/binaries/` 中的文件名       |
| ------------------------ | --------------------------- | ----------------------------------------- |
| `byoa-darwin-arm64`      | `aarch64-apple-darwin`      | `my-app-byoa-aarch64-apple-darwin`        |
| `byoa-darwin-amd64`      | `x86_64-apple-darwin`       | `my-app-byoa-x86_64-apple-darwin`         |
| `byoa-linux-amd64`       | `x86_64-unknown-linux-gnu`  | `my-app-byoa-x86_64-unknown-linux-gnu`    |
| `byoa-linux-arm64`       | `aarch64-unknown-linux-gnu` | `my-app-byoa-aarch64-unknown-linux-gnu`   |
| `byoa-windows-amd64.exe` | `x86_64-pc-windows-msvc`    | `my-app-byoa-x86_64-pc-windows-msvc.exe`  |
| `byoa-windows-arm64.exe` | `aarch64-pc-windows-msvc`   | `my-app-byoa-aarch64-pc-windows-msvc.exe` |

请使用自定义名称，例如 `my-app-byoa`，而不要使用 `byoa`。Linux 软件包会将边车程序安装到 `/usr/bin`，如果使用 `byoa` 这个名称，可能会覆盖单独安装的同名命令。

## 在构建过程中下载文件

以下脚本会下载一个平台的可执行文件，校验文件并将其放到正确的位置。它还会下载许可证文件。将其保存为 `scripts/get-byoa.sh`：

```bash
#!/usr/bin/env bash
set -euo pipefail

version=0.2.3
name=my-app-byoa
target=${1:-$(rustc --print host-tuple)}

case "$target" in
  aarch64-apple-darwin) file=byoa-darwin-arm64 ;;
  x86_64-apple-darwin) file=byoa-darwin-amd64 ;;
  x86_64-unknown-linux-gnu) file=byoa-linux-amd64 ;;
  aarch64-unknown-linux-gnu) file=byoa-linux-arm64 ;;
  x86_64-pc-windows-msvc) file=byoa-windows-amd64.exe ;;
  aarch64-pc-windows-msvc) file=byoa-windows-arm64.exe ;;
  *) echo "no byoa for $target" >&2; exit 1 ;;
esac
extension=
[[ "$file" == *.exe ]] && extension=.exe

url="https://github.com/delinoio/mono/releases/download/byoa%40$version"
licenses="LICENSE NOTICE GO-LICENSE THIRD-PARTY-LICENSES.txt"
download=$(mktemp -d)
trap 'rm -rf "$download"' EXIT
for name_in_release in "$file" SHA256SUMS $licenses; do
  curl -fsSL -o "$download/$name_in_release" "$url/$name_in_release"
done
if command -v sha256sum >/dev/null; then
  (cd "$download" && sha256sum --check --ignore-missing SHA256SUMS)
else
  (cd "$download" && shasum -a 256 --check --ignore-missing SHA256SUMS)
fi

mkdir -p src-tauri/binaries src-tauri/byoa-licenses
install -m 0755 "$download/$file" "src-tauri/binaries/$name-$target$extension"
for license in $licenses; do
  install -m 0644 "$download/$license" "src-tauri/byoa-licenses/$license"
done
```

在执行 `tauri dev` 和 `tauri build` 之前运行该脚本：

```sh
bash scripts/get-byoa.sh
bash scripts/get-byoa.sh x86_64-apple-darwin
```

第一条命令使用当前机器的目标平台。请将 `src-tauri/binaries` 和 `src-tauri/byoa-licenses` 添加到 `.gitignore` 中。

### 通用 macOS 应用

对于 `universal-apple-darwin` 目标平台，Tauri 需要三个文件：每种架构各一个文件，以及一个同时包含两种架构的文件。使用脚本获取前两个文件，然后将它们合并：

```sh
cd src-tauri/binaries
lipo -create -output my-app-byoa-universal-apple-darwin \
  my-app-byoa-aarch64-apple-darwin my-app-byoa-x86_64-apple-darwin
```

## 配置应用包 {#configure-the-bundle}

在 `src-tauri/tauri.conf.json` 中，将可执行文件和许可证文件添加到 `bundle` 对象：

```json
{
  "bundle": {
    "externalBin": ["binaries/my-app-byoa"],
    "resources": { "byoa-licenses/": "licenses/byoa/" }
  }
}
```

许可证文件是必需的。包含 `byoa` 的应用还必须包含 `LICENSE`、`NOTICE`、`GO-LICENSE` 和 `THIRD-PARTY-LICENSES.txt`。

如果缺少目标平台的可执行文件，`tauri build` 和 `cargo build` 都会失败。

## 在运行时查找可执行文件

Tauri 会将边车程序放在应用可执行文件所在的目录中，并从文件名中移除目标平台标识符。`tauri dev` 和打包后的应用均遵循这一规则：

| 环境         | 边车程序路径                            |
| ------------ | --------------------------------------- |
| `tauri dev`  | `src-tauri/target/debug/my-app-byoa`    |
| macOS 应用   | `My App.app/Contents/MacOS/my-app-byoa` |
| Linux 软件包 | `/usr/bin/my-app-byoa`                  |
| Windows      | 安装目录中的 `my-app-byoa.exe`          |

根据应用自身的可执行文件路径构造边车程序路径，并将其传给 `command_path`，具体请参阅 [Tauri 示例](/zh-Hans/guide/byoa/tauri#set-the-policy)。

如果使用 `tauri-runtime-cef` 运行时，Debian 或 RPM 软件包会将应用的可执行文件放在 `/usr/share/<product-name>` 中，而将边车程序放在 `/usr/bin` 中。因此在这种情况下，在 Linux 上还要到 `/usr/bin` 中查找边车程序。

在干净的机器上安装每个应用包，并检查智能体列表是否显示。如果路径不正确，应用会显示 **BYOA is not installed**。

## 为应用签名

- 发布版本中的 macOS 可执行文件已由 Delino 签名并完成公证。请照常对完整的应用进行签名和公证。
- Windows 可执行文件未签名。请将它们与应用一起签名。

## 为用户提供智能体

BYOA 不包含智能体，也不会安装智能体。您可以选择以下方式：

- **由用户安装智能体。** React 组件 `AgentSetup` 会显示官方安装命令，并提供复制按钮和 **Check again** 按钮。您无需编写代码。
- **由应用安装智能体。** 在自己的设置界面中运行供应商的官方安装程序，然后重新获取智能体列表。
- **已知智能体路径。** 在策略中将绝对路径传给 `agent_path`。这样，BYOA 就不会使用该智能体的其他安装副本。

请始终使用供应商未经修改的原版程序，并事先阅读[供应商条款](/zh-Hans/guide/byoa/agents#vendor-terms)。

## 更新 byoa

1. 将下载脚本中的版本号和 `Cargo.toml` 中的 `tag` 改为新发布版本对应的值。
2. 同时更新三个 npm 包。它们的版本号始终相同。
3. 构建应用，并测试智能体列表、登录、包含权限请求的运行以及取消运行。

命令行程序、插件和 npm 包的版本号可以不同。只要它们使用的协议主版本号相同，就能协同工作。如果协议主版本号不同，应用会显示 **BYOA needs an update**。

## 后续步骤

- [安全与数据](/zh-Hans/guide/byoa/security)提供了发布检查清单。
- [故障排查](/zh-Hans/guide/byoa/troubleshooting)列出了用户可能看到的错误。
