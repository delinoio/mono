# 快速入门

构建一个小型 Tauri 应用，列出计算机上的编程智能体，登录智能体并运行提示词。无需 Delino 账号。

## 开始之前

- 安装 [Rust](https://rustup.rs) 1.95 或更高版本、Node.js 24 或更高版本，以及 [Tauri 所需的系统软件包](https://v2.tauri.app/start/prerequisites/)。
- 安装并登录一个[受支持的智能体](/zh-Hans/guide/byoa/agents)，例如 Codex 或 Claude Code。

本页的 shell 命令适用于 macOS 和 Linux。在 Windows 上，软件包、版本和文件内容均相同。

插件仅支持 Tauri `3.0.0-alpha.6`。请严格使用本页指定的版本。如果使用其他版本，Cargo 将无法解析依赖关系。

## 1. 创建应用

1. 创建 React 项目：

   ```sh
   npm create vite@latest my-app -- --template react-ts --no-interactive
   cd my-app
   npm install
   ```

2. 添加 Tauri：

   ```sh
   npm install --save-dev --save-exact @tauri-apps/cli@3.0.0-alpha.6
   npx tauri init --ci --app-name my-app --window-title "My app" \
     --frontend-dist ../dist --dev-url http://localhost:5173 \
     --before-dev-command "npm run dev" --before-build-command "npm run build"
   ```

   应用的 Rust 部分现在位于 `src-tauri` 目录中。

## 2. 添加软件包

1. 安装 npm 包：

   ```sh
   npm install --save-exact @tauri-apps/api@3.0.0-alpha.3 @tauri-apps/plugin-opener@3.0.0-alpha.3
   npm install @delino/byoa-react @delino/byoa-tauri
   ```

2. 在 `src-tauri/Cargo.toml` 中，替换 `[build-dependencies]` 和 `[dependencies]` 部分：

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

   该插件尚未发布到 crates.io，因此 Cargo 会从 Git 获取它。

## 3. 添加 byoa 命令

应用自带 `byoa` 可执行文件，因此用户无需自行安装。Tauri 将这类程序称为边车程序（sidecar）。其文件名必须以 Rust 编译目标名称结尾。

1. 查看你的 Rust 编译目标：

   ```sh
   rustc --print host-tuple
   ```

2. 下载适用于你所在平台的文件。以下示例适用于搭载 Apple 芯片的 Mac：

   ```sh
   mkdir -p src-tauri/binaries
   curl -fL -o src-tauri/binaries/my-app-byoa-aarch64-apple-darwin \
     https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-darwin-arm64
   chmod +x src-tauri/binaries/my-app-byoa-aarch64-apple-darwin
   ```

   如果使用其他平台，请使用[对应平台的文件和编译目标](/zh-Hans/guide/byoa/distribution#files)。

3. 在 `src-tauri/tauri.conf.json` 中，设置你自己的 `identifier`，并将 `externalBin` 添加到 `bundle` 对象中：

   ```json
   {
     "identifier": "com.example.my-app",
     "bundle": {
       "externalBin": ["binaries/my-app-byoa"]
     }
   }
   ```

   保留文件中的其他键。

## 4. 注册插件

替换 `src-tauri/src/lib.rs` 的内容。该策略仅允许在主目录下的 `byoa-demo` 目录中运行智能体：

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

然后，允许窗口使用这两个插件。在 `src-tauri/capabilities/default.json` 中，修改 `permissions`：

```json
{
  "permissions": ["core:default", "opener:default", "byoa:default"]
}
```

保留文件中的其他键。

## 5. 添加界面

清空 `src/index.css` 的内容。项目模板的样式也会影响 BYOA 组件。

然后替换 `src/App.tsx` 的内容：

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

## 6. 运行应用

1. 为智能体创建目录。该目录必须在应用启动前就已存在：

   ```sh
   mkdir -p ~/byoa-demo
   ```

2. 启动应用。首次构建需要几分钟，因为 Cargo 需要下载并编译所有依赖项。

   ```sh
   npx tauri dev
   ```

3. 窗口中会显示 **Choose an agent** 和五个智能体。已就绪的智能体会显示其套餐或账号。其他智能体会显示下一步操作，例如 **Set up** 或 **Log in**。
4. 选择一个已就绪的智能体。此时会出现提示词输入框。
5. 输入 `Create the file hello.txt with a short greeting`，然后选择 **Run**。状态会先显示智能体正在启动，随后显示智能体正在工作。
6. 当智能体要更改文件时，权限请求中会显示文件路径和更改内容。选择 **Allow once**。具体选项由智能体提供。
7. 状态变为 **Finished**。文件位于 `~/byoa-demo` 中。

**警告：** 本次运行会使用所选智能体的套餐或 API 密钥。该目录不是沙箱，智能体会以你的权限执行操作。

如果窗口中显示 **BYOA is not installed** 或 **BYOA stopped**，请参阅[故障排查](/zh-Hans/guide/byoa/troubleshooting)。

## 后续步骤

- [Tauri 集成](/zh-Hans/guide/byoa/tauri)介绍如何让用户选择目录。
- [运行与权限](/zh-Hans/guide/byoa/runs)介绍会话、取消操作和权限请求。
- [发布应用](/zh-Hans/guide/byoa/distribution)介绍如何准备安装程序。
