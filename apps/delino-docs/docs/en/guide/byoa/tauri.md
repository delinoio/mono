# Tauri integration

The Rust plugin `tauri-plugin-byoa` starts the `byoa` command for a window and passes the messages between the command and the web content. The Rust code of your application sets the policy. The web content cannot change it.

For a complete first application, see the [Quickstart](/guide/byoa/quickstart).

## Versions

| Package                              | Version                 |
| ------------------------------------ | ----------------------- |
| `tauri`                              | exactly `3.0.0-alpha.7` |
| `tauri-build`                        | `3.0.0-alpha.5`         |
| `tauri-runtime-wry` (system webview) | `3.0.0-alpha.7`         |
| `tauri-runtime-cef` (Chromium)       | `3.0.0-alpha.8`         |
| `@tauri-apps/api`                    | exactly `3.0.0-alpha.4` |
| `@tauri-apps/cli`                    | `3.0.0-alpha.7`         |
| Rust                                 | 1.95 or later           |

The plugin does not support Tauri 2. The versions are exact, because an alpha version of Tauri 3 can change its interface. Before you update Tauri, look for a BYOA release that supports the new version.

## Add the dependency

The crate is not on crates.io. Use a Git dependency with a release tag in `src-tauri/Cargo.toml`:

```toml
[dependencies]
tauri = "=3.0.0-alpha.7"

[target.'cfg(not(any(target_os = "android", target_os = "ios")))'.dependencies]
tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.2.6" }
```

- The first build downloads the complete `delinoio/mono` repository, but Cargo compiles only the plugin and its dependencies.
- `Cargo.lock` records the exact commit. Commit this file.
- To use a commit instead of a tag, replace `tag` with `rev = "768da4eb3ddd978bdd4bb7fbdc9cc5e330fa6ddd"`. This is the commit of `byoa@0.2.6`.
- The version of the crate is `0.0.0`. The tag tells you which release you use.

Install the npm package for the web content:

```sh
npm install --save-exact @tauri-apps/api@3.0.0-alpha.4
npm install @delino/byoa-tauri @delino/byoa-react
```

## Set the policy {#set-the-policy}

`tauri_plugin_byoa::init` takes a function that returns a `Policy`. The plugin calls this function for each new connection, so it can use the current state of your application.

| Method                           | Effect                                                                                                                                        | Without it                                                      |
| -------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------- |
| `allow_directory(path)`          | Allows runs in this directory and its subdirectories. The path must be absolute, and the directory must exist. You can call it several times. | No run can start. The user can still see the agents and log in. |
| `allow_auto_approve()`           | Allows runs in which the agent acts without asking.                                                                                           | Such a run fails with `AUTO_APPROVE_NOT_ALLOWED`.               |
| `allow_codex_persistent_rules()` | Lets users permanently approve command prefixes across all Codex sessions and projects, including commands with extra arguments.              | Only temporary Codex approvals are offered.                     |
| `command_path(path)`             | Uses this `byoa` executable. The path must be absolute. The plugin does not search anywhere else.                                             | The plugin [searches for `byoa`](#search).                      |
| `agent_path(agent, path)`        | Uses this executable for one agent. `agent` is `Agent::Codex`, `ClaudeCode`, `Grok`, `Antigravity` or `OpenCode`.                             | `byoa` [searches for the agent](/guide/byoa/agents#search).     |

**Warning:** A permitted directory is not a sandbox. It limits only where a run can start. The agent can access any file that the user can access.

Ship a `byoa` release that supports the persistent Codex rule policy for every Tauri connection. The plugin passes `--deny-codex-persistent-rules` by default and `--allow-codex-persistent-rules` after you call `allow_codex_persistent_rules()`. An older executable exits before it serves requests.

### Let the user select the directory

Select the directory in the Rust code. If the web content could send a path to your own command, it could allow any directory.

This example uses the dialog plugin (`tauri-plugin-dialog = { version = "=3.0.0-alpha.4", default-features = false, features = ["xdg-portal"] }`):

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

A new policy has no effect on an open connection. Open a new connection when the directory changes. In React, use the directory as the `key` of the provider:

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

React then removes the old provider, which stops its runs and its connection, and the new provider connects with the new policy.

## Permissions

The web content needs the permission `byoa:default`. Add it to a capability in `src-tauri/capabilities/`, for example `desktop.json`:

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

`byoa:default` contains `byoa:allow-connect`, `byoa:allow-send` and `byoa:allow-close`. BYOA needs all three. `opener:default` is for the login page, which you open with the opener plugin.

**Warning:** Give `byoa:default` only to windows that load your own application's content. A window with remote content could start runs in the permitted directories and answer the permission requests itself.

If your application has a content security policy, allow the connection to the Rust code:

```json
{
  "app": {
    "security": {
      "csp": "default-src 'self'; connect-src 'self' ipc: http://ipc.localhost"
    }
  }
}
```

## Search for byoa {#search}

Without `command_path`, the plugin uses the first `byoa` in this order:

1. The absolute directories in `PATH`.
2. `~/.local/bin` and `~/go/bin`.
3. On macOS and Linux: `/opt/homebrew/bin`, `/usr/local/bin` and `/home/linuxbrew/.linuxbrew/bin`. On Windows: `%LOCALAPPDATA%\Microsoft\WinGet\Links`.

For a release, [ship `byoa` with your application](/guide/byoa/distribution) and set `command_path`. Your application then always uses the version that you tested.

## Life of a connection

- Each connection has its own `byoa` process. It belongs to the webview that opened it, and another webview cannot use it.
- `ByoaProvider` opens one connection and closes it when React removes the provider.
- A connection also closes when the webview loads another page, when its window closes and when the application exits.
- When a connection closes, `byoa` cancels its runs and logins, stops the agents and exits. If it does not exit within 30 seconds, the plugin kills it. After the application exits, `byoa` stops itself within 25 seconds.
- When `byoa` ends unexpectedly, the active runs fail and the React components show **BYOA stopped**. **Check again** opens a new connection. BYOA never repeats a run on its own.

## Logs {#logs}

The plugin writes its log with the crate `tracing`. To see it, install a subscriber at the start of `run`:

```rust
tracing_subscriber::fmt().init();
```

Add `tracing-subscriber = "0.3"` to the dependencies. The events are `byoa_command_not_found`, `byoa_start_failed`, `byoa_started`, `byoa_ended` and `byoa_killed`. The plugin also writes each log line from `byoa`. The log never contains a prompt, an answer, a command, a path or a credential.

## Use the plugin without React

`createTauriTransport()` returns a `Transport` from the package `@delino/byoa-protocol`, which you can use with your own client. See [Protocol and transports](/guide/byoa/protocol).

## Next steps

- [Ship your application](/guide/byoa/distribution) explains how to add `byoa` to your installers.
- [React components](/guide/byoa/react-components) describes the interface.
