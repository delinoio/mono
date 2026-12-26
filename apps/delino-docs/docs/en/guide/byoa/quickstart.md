# Quickstart

Build a small Tauri application that lists the coding agents on your machine, logs in to them and runs a prompt. You do not need a Delino account.

## Before you start

- Install [Rust](https://rustup.rs) 1.95 or later, Node.js 24 or later, and the [system packages that Tauri needs](https://v2.tauri.app/start/prerequisites/).
- Install and log in to one [supported agent](/guide/byoa/agents), for example Codex or Claude Code.

The shell commands on this page are for macOS and Linux. On Windows, the packages, versions and file contents are the same.

The plugin supports only Tauri `3.0.0-alpha.6`. Use the exact versions on this page. With another version, Cargo cannot resolve the dependencies.

## 1. Create the application

1. Create a React project:

   ```sh
   npm create vite@latest my-app -- --template react-ts --no-interactive
   cd my-app
   npm install
   ```

2. Add Tauri:

   ```sh
   npm install --save-dev --save-exact @tauri-apps/cli@3.0.0-alpha.6
   npx tauri init --ci --app-name my-app --window-title "My app" \
     --frontend-dist ../dist --dev-url http://localhost:5173 \
     --before-dev-command "npm run dev" --before-build-command "npm run build"
   ```

   The Rust part of the application is now in the `src-tauri` directory.

## 2. Add the packages

1. Install the npm packages:

   ```sh
   npm install --save-exact @tauri-apps/api@3.0.0-alpha.3 @tauri-apps/plugin-opener@3.0.0-alpha.3
   npm install @delino/byoa-react @delino/byoa-tauri
   ```

2. In `src-tauri/Cargo.toml`, replace the `[build-dependencies]` and `[dependencies]` sections:

   ```toml
   [build-dependencies]
   tauri-build = "=3.0.0-alpha.4"

   [dependencies]
   serde = { version = "1", features = ["derive"] }
   serde_json = "1"
   tauri = "=3.0.0-alpha.6"
   tauri-runtime-wry = "=3.0.0-alpha.6"
   tauri-plugin-opener = "=3.0.0-alpha.3"
   tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.1.0" }
   ```

   The plugin is not on crates.io, so Cargo gets it from Git.

## 3. Add the byoa command

The application contains its own `byoa` executable, so your users do not need to install it. Tauri calls such a program a sidecar. Its file name must end with the Rust target.

1. Find your Rust target:

   ```sh
   rustc --print host-tuple
   ```

2. Download the file for your platform. This example is for a Mac with Apple silicon:

   ```sh
   mkdir -p src-tauri/binaries
   curl -fL -o src-tauri/binaries/my-app-byoa-aarch64-apple-darwin \
     https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-darwin-arm64
   chmod +x src-tauri/binaries/my-app-byoa-aarch64-apple-darwin
   ```

   For another platform, use [the file and target for your platform](/guide/byoa/distribution#files).

3. In `src-tauri/tauri.conf.json`, set your own `identifier`, and add `externalBin` to the `bundle` object:

   ```json
   {
     "identifier": "com.example.my-app",
     "bundle": {
       "externalBin": ["binaries/my-app-byoa"]
     }
   }
   ```

   Keep the other keys in the file.

## 4. Register the plugin

Replace `src-tauri/src/lib.rs`. The policy allows runs only in the `byoa-demo` directory in your home directory:

```rust
use std::path::PathBuf;

use tauri::{AppHandle, Manager, Runtime, utils::platform::current_exe};
use tauri_plugin_byoa::Policy;

#[cfg(windows)]
const BYOA: &str = "my-app-byoa.exe";
#[cfg(not(windows))]
const BYOA: &str = "my-app-byoa";

fn project_directory<R: Runtime>(app: &AppHandle<R>) -> PathBuf {
    app.path()
        .home_dir()
        .expect("the user has no home directory")
        .join("byoa-demo")
}

#[tauri::command]
fn working_directory(app: AppHandle) -> PathBuf {
    project_directory(&app)
}

pub fn run() {
    tauri::Builder::default()
        .runtime(tauri_runtime_wry::Wry::default())
        .plugin(tauri_plugin_opener::init())
        .plugin(tauri_plugin_byoa::init(|app| {
            // The sidecar is next to the executable of the application.
            let byoa = current_exe()
                .map(|path| path.with_file_name(BYOA))
                .unwrap_or_default();
            Policy::new()
                .command_path(byoa)
                .allow_directory(project_directory(app))
        }))
        .invoke_handler(tauri::generate_handler![working_directory])
        .run(tauri::generate_context!())
        .expect("error while running the application");
}
```

Then allow the window to use the two plugins. In `src-tauri/capabilities/default.json`, change `permissions`:

```json
{
  "permissions": ["core:default", "opener:default", "byoa:default"]
}
```

Keep the other keys in the file.

## 5. Add the interface

Delete the contents of `src/index.css`, because the project template's styles also affect the BYOA components.

Then replace `src/App.tsx`:

```tsx
import {
  type AgentId,
  AgentSetup,
  ByoaProvider,
  RunView,
  useRun,
} from "@delino/byoa-react";
import "@delino/byoa-react/styles.css";
import { createTauriTransport } from "@delino/byoa-tauri";
import { invoke } from "@tauri-apps/api/core";
import { openUrl } from "@tauri-apps/plugin-opener";
import { type FormEvent, useState } from "react";

const transport = createTauriTransport();
const client = { name: "my-app", version: "0.1.0" };
const openPage = (url: string) => void openUrl(url);

export default function App() {
  const [agent, setAgent] = useState<AgentId>();
  return (
    <ByoaProvider transport={transport} client={client} openUrl={openPage}>
      <AgentSetup value={agent} onValueChange={setAgent} />
      {agent !== undefined && <Prompt agent={agent} />}
    </ByoaProvider>
  );
}

function Prompt({ agent }: { agent: AgentId }) {
  const run = useRun();
  const [prompt, setPrompt] = useState("");

  async function submit(event: FormEvent) {
    event.preventDefault();
    const workingDirectory = await invoke<string>("working_directory");
    run.start({ agent, prompt, workingDirectory });
  }

  return (
    <>
      <form onSubmit={submit}>
        <input
          aria-label="Prompt"
          value={prompt}
          onChange={(event) => setPrompt(event.target.value)}
        />
        <button type="submit">Run</button>
      </form>
      <RunView run={run} />
    </>
  );
}
```

## 6. Run it

1. Create the directory for the agent. The directory must exist before the application starts:

   ```sh
   mkdir -p ~/byoa-demo
   ```

2. Start the application. The first build takes a few minutes, because Cargo downloads and compiles all dependencies.

   ```sh
   npx tauri dev
   ```

3. The window shows **Choose an agent** and the five agents. An agent that is ready shows its plan or account. The others show their next step, for example **Set up** or **Log in**.
4. Select a ready agent. The prompt field appears.
5. Enter `Create the file hello.txt with a short greeting` and select **Run**. The status shows that the agent is starting, and then that it is working.
6. When the agent wants to change the file, a permission request shows the path and the change. Select **Allow once**. The exact options come from the agent.
7. The status changes to **Finished**. The file is in `~/byoa-demo`.

**Warning:** The run uses the plan or API key of the agent that you selected. The directory is not a sandbox: the agent works with your permissions.

If the window shows **BYOA is not installed** or **BYOA stopped**, see [Troubleshooting](/guide/byoa/troubleshooting).

## Next steps

- [Tauri integration](/guide/byoa/tauri) explains how to let the user select the directory.
- [Runs and permissions](/guide/byoa/runs) describes sessions, cancellation and permission requests.
- [Ship your application](/guide/byoa/distribution) explains how to prepare the installers.
