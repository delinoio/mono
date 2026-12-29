# Tauri 集成

Rust 插件 `tauri-plugin-byoa` 为窗口启动 `byoa` 命令，并在该命令与 Web 内容之间传递消息。策略由应用的 Rust 代码设置，Web 内容无法更改。

如需了解如何创建完整的首个应用，请参阅[快速入门](/zh-Hans/guide/byoa/quickstart)。

## 版本

| 软件包                              | 版本                   |
| ----------------------------------- | ---------------------- |
| `tauri`                             | 必须为 `3.0.0-alpha.7` |
| `tauri-build`                       | `3.0.0-alpha.5`        |
| `tauri-runtime-wry`（系统 WebView） | `3.0.0-alpha.7`        |
| `tauri-runtime-cef`（Chromium）     | `3.0.0-alpha.8`        |
| `@tauri-apps/api`                   | 必须为 `3.0.0-alpha.4` |
| `@tauri-apps/cli`                   | `3.0.0-alpha.7`        |
| Rust                                | 1.95 或更高版本        |

该插件不支持 Tauri 2。由于 Tauri 3 的 Alpha 版本可能会更改接口，因此必须使用指定的确切版本。更新 Tauri 之前，请先查看是否有支持新版本的 BYOA 发行版。

## 添加依赖项

该 crate 尚未发布到 crates.io。请在 `src-tauri/Cargo.toml` 中使用指定发行标签的 Git 依赖项：

```toml
[dependencies]
tauri = "=3.0.0-alpha.7"

[target.'cfg(not(any(target_os = "android", target_os = "ios")))'.dependencies]
tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.2.6" }
```

- 首次构建会下载完整的 `delinoio/mono` 仓库，但 Cargo 只编译该插件及其依赖项。
- `Cargo.lock` 会记录确切的提交。请将此文件提交到版本库。
- 如需使用提交而非标签，请将 `tag` 替换为 `rev = "768da4eb3ddd978bdd4bb7fbdc9cc5e330fa6ddd"`。这是 `byoa@0.2.6` 对应的提交。
- 该 crate 的版本为 `0.0.0`。您使用的发行版由标签标明。

为 Web 内容安装 npm 包：

```sh
npm install --save-exact @tauri-apps/api@3.0.0-alpha.4
npm install @delino/byoa-tauri @delino/byoa-react
```

## 设置策略 {#set-the-policy}

`tauri_plugin_byoa::init` 接受一个返回 `Policy` 的函数。插件会为每个新连接调用此函数，因此该函数可以使用应用的当前状态。

| 方法                             | 作用                                                                                                           | 未调用时                                                   |
| -------------------------------- | -------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------- |
| `allow_directory(path)`          | 允许在此目录及其子目录中启动运行。路径必须是绝对路径，且目录必须存在。可以多次调用此方法。                     | 无法启动任何运行。用户仍可查看智能体并登录。               |
| `allow_auto_approve()`           | 允许智能体在运行过程中无需询问即可执行操作。                                                                   | 此类运行会失败，并返回 `AUTO_APPROVE_NOT_ALLOWED`。        |
| `allow_codex_persistent_rules()` | 允许用户永久批准命令前缀，适用于所有 Codex 会话和项目，包括带有额外参数的命令。                                | 仅提供临时 Codex 批准选项。                                |
| `command_path(path)`             | 使用指定的 `byoa` 可执行文件。路径必须是绝对路径。不会再搜索其他位置。                                         | 插件会[搜索 `byoa`](#search)。                             |
| `agent_path(agent, path)`        | 为某个智能体指定可执行文件。`agent` 可以是 `Agent::Codex`、`ClaudeCode`、`Grok`、`Antigravity` 或 `OpenCode`。 | `byoa` 会[搜索智能体](/zh-Hans/guide/byoa/agents#search)。 |

**警告：** 允许使用的目录并不是沙箱。它仅限制可以在哪些位置启动运行。智能体可以访问用户有权访问的所有文件。

请为所有 Tauri 连接随应用发布支持 Codex 永久规则策略的 `byoa` 版本。插件默认传递 `--deny-codex-persistent-rules`。调用 `allow_codex_persistent_rules()` 后，插件会传递 `--allow-codex-persistent-rules`。旧版可执行文件会在处理请求前退出。

### 让用户选择目录

请在 Rust 代码中处理目录选择。如果 Web 内容可以将路径发送给您自定义的命令，它就能把任意目录设为允许。

此示例使用对话框插件（`tauri-plugin-dialog = { version = "=3.0.0-alpha.4", default-features = false, features = ["xdg-portal"] }`）：

```rust
use std::{
    path::PathBuf,
    sync::{Mutex, PoisonError},
};

use tauri::{AppHandle, Manager, State, utils::platform::current_exe};
use tauri_plugin_byoa::Policy;
use tauri_plugin_dialog::DialogExt;

#[cfg(windows)]
const BYOA: &str = "my-app-byoa.exe";
#[cfg(not(windows))]
const BYOA: &str = "my-app-byoa";

/// The directory that the user opened last.
#[derive(Default)]
struct Project(Mutex<Option<PathBuf>>);

#[tauri::command]
async fn open_project(
    app: AppHandle,
    project: State<'_, Project>,
) -> Result<Option<PathBuf>, String> {
    let Some(folder) = app.dialog().file().blocking_pick_folder() else {
        return Ok(None);
    };
    let path = folder.into_path().map_err(|error| error.to_string())?;
    *project.0.lock().unwrap_or_else(PoisonError::into_inner) = Some(path.clone());
    Ok(Some(path))
}

pub fn run() {
    tauri::Builder::default()
        .runtime(tauri_runtime_wry::Wry::default())
        .manage(Project::default())
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_opener::init())
        .plugin(tauri_plugin_byoa::init(|app| {
            let byoa = current_exe()
                .map(|path| path.with_file_name(BYOA))
                .unwrap_or_default();
            let policy = Policy::new().command_path(byoa);
            let project = app.state::<Project>();
            let directory = project.0.lock().unwrap_or_else(PoisonError::into_inner);
            match directory.as_ref() {
                Some(directory) => policy.allow_directory(directory),
                None => policy,
            }
        }))
        .invoke_handler(tauri::generate_handler![open_project])
        .run(tauri::generate_context!())
        .expect("error while running the application");
}
```

新策略不会影响已建立的连接。目录更改时，请建立新连接。在 React 中，将目录用作 Provider 的 `key`：

```tsx
import { AgentSetup, ByoaProvider } from "@delino/byoa-react";
import "@delino/byoa-react/styles.css";
import { createTauriTransport } from "@delino/byoa-tauri";
import { invoke } from "@tauri-apps/api/core";
import { openUrl } from "@tauri-apps/plugin-opener";
import { useState } from "react";

const transport = createTauriTransport();
const openPage = (url: string) => void openUrl(url);

export default function App() {
  const [directory, setDirectory] = useState<string | null>(null);

  async function openProject() {
    const selected = await invoke<string | null>("open_project");
    if (selected) setDirectory(selected);
  }

  return (
    <>
      <button type="button" onClick={openProject}>
        Open project
      </button>
      <ByoaProvider key={directory} transport={transport} openUrl={openPage}>
        <AgentSetup />
      </ByoaProvider>
    </>
  );
}
```

随后，React 会移除旧的 Provider，从而停止其运行并关闭连接。新的 Provider 则会使用新策略建立连接。

## 权限

Web 内容需要 `byoa:default` 权限。请将其添加到 `src-tauri/capabilities/` 中的某个能力配置文件，例如 `desktop.json`：

```json
{
  "$schema": "../gen/schemas/desktop-schema.json",
  "identifier": "desktop",
  "description": "Permissions of the main window on desktop",
  "platforms": ["linux", "macOS", "windows"],
  "windows": ["main"],
  "permissions": ["byoa:default", "opener:default"]
}
```

`byoa:default` 包含 `byoa:allow-connect`、`byoa:allow-send` 和 `byoa:allow-close`。BYOA 需要全部三项权限。`opener:default` 用于通过 opener 插件打开登录页面。

**警告：** 请仅向加载应用自身内容的窗口授予 `byoa:default` 权限。加载远程内容的窗口可以在允许使用的目录中启动运行，并自行响应权限请求。

如果应用设置了内容安全策略，请允许连接到 Rust 代码：

```json
{
  "app": {
    "security": {
      "csp": "default-src 'self'; connect-src 'self' ipc: http://ipc.localhost"
    }
  }
}
```

## 搜索 byoa {#search}

如果未设置 `command_path`，插件会按以下顺序搜索，并使用找到的第一个 `byoa`：

1. `PATH` 中以绝对路径指定的目录。
2. `~/.local/bin` 和 `~/go/bin`。
3. 在 macOS 和 Linux 上：`/opt/homebrew/bin`、`/usr/local/bin` 和 `/home/linuxbrew/.linuxbrew/bin`。在 Windows 上：`%LOCALAPPDATA%\Microsoft\WinGet\Links`。

发布应用时，请[将 `byoa` 随应用一起分发](/zh-Hans/guide/byoa/distribution)，并设置 `command_path`。这样，应用就会始终使用您测试过的版本。

## 连接的生命周期

- 每个连接都有自己的 `byoa` 进程。连接归建立它的 WebView 所有，其他 WebView 无法使用该连接。
- `ByoaProvider` 会建立一个连接，并在 React 移除该 Provider 时关闭连接。
- 当 WebView 加载其他页面、其所在窗口关闭或应用退出时，连接也会关闭。
- 连接关闭时，`byoa` 会取消其运行和登录操作，停止智能体并退出。如果它在 30 秒内未退出，插件会强制终止该进程。应用退出后，`byoa` 会在 25 秒内自行停止。
- 如果 `byoa` 意外终止，正在进行的运行会失败，React 组件会显示 **BYOA stopped**。点击 **Check again** 可建立新连接。BYOA 绝不会自动重试运行。

## 日志 {#logs}

插件使用 `tracing` crate 记录日志。如需查看日志，请在 `run` 开头安装订阅器：

```rust
tracing_subscriber::fmt().init();
```

将 `tracing-subscriber = "0.3"` 添加到依赖项中。日志事件包括 `byoa_command_not_found`、`byoa_start_failed`、`byoa_started`、`byoa_ended` 和 `byoa_killed`。插件还会记录 `byoa` 的每一行日志。日志绝不会包含提示词、回答、命令、路径或凭据。

## 不使用 React 的情况下使用插件

`createTauriTransport()` 返回 `@delino/byoa-protocol` 包中的 `Transport`。您可以将其与自己的客户端搭配使用。请参阅[协议和传输](/zh-Hans/guide/byoa/protocol)。

## 后续步骤

- [发布应用](/zh-Hans/guide/byoa/distribution)介绍如何将 `byoa` 添加到安装程序中。
- [React 组件](/zh-Hans/guide/byoa/react-components)介绍了用户界面。
