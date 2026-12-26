# クイックスタート

マシン上のコーディングエージェントを一覧表示し、エージェントにログインしてプロンプトを実行する小さな Tauri アプリケーションを作成します。Delino アカウントは不要です。

## 始める前に

- [Rust](https://rustup.rs) 1.95 以降、Node.js 24 以降、および [Tauri に必要なシステムパッケージ](https://v2.tauri.app/start/prerequisites/)をインストールしてください。
- Codex や Claude Code など、[サポート対象のエージェント](/ja/guide/byoa/agents)を 1 つインストールし、ログインしてください。

このページのシェルコマンドは macOS と Linux 向けです。Windows でもパッケージ、バージョン、ファイルの内容は同じです。

このプラグインがサポートするのは Tauri `3.0.0-alpha.6` のみです。このページに記載されているバージョンをそのまま使用してください。他のバージョンでは、Cargo が依存関係を解決できません。

## 1. アプリケーションを作成する

1. React プロジェクトを作成します。

   ```sh
   npm create vite@latest my-app -- --template react-ts --no-interactive
   cd my-app
   npm install
   ```

2. Tauri を追加します。

   ```sh
   npm install --save-dev --save-exact @tauri-apps/cli@3.0.0-alpha.6
   npx tauri init --ci --app-name my-app --window-title "My app" \
     --frontend-dist ../dist --dev-url http://localhost:5173 \
     --before-dev-command "npm run dev" --before-build-command "npm run build"
   ```

   アプリケーションの Rust 部分を含む `src-tauri` ディレクトリが作成されます。

## 2. パッケージを追加する

1. npm パッケージをインストールします。

   ```sh
   npm install --save-exact @tauri-apps/api@3.0.0-alpha.3 @tauri-apps/plugin-opener@3.0.0-alpha.3
   npm install @delino/byoa-react @delino/byoa-tauri
   ```

2. `src-tauri/Cargo.toml` の `[build-dependencies]` セクションと `[dependencies]` セクションを置き換えます。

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

   このプラグインは crates.io に公開されていないため、Cargo は Git から取得します。

## 3. byoa コマンドを追加する

アプリケーションには専用の `byoa` 実行ファイルが含まれるため、ユーザーが別途インストールする必要はありません。Tauri では、このようなプログラムをサイドカーと呼びます。ファイル名の末尾には Rust のターゲットを付ける必要があります。

1. Rust のターゲットを確認します。

   ```sh
   rustc --print host-tuple
   ```

2. お使いのプラットフォームに対応するファイルをダウンロードします。以下は Apple シリコン搭載 Mac の例です。

   ```sh
   mkdir -p src-tauri/binaries
   curl -fL -o src-tauri/binaries/my-app-byoa-aarch64-apple-darwin \
     https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-darwin-arm64
   chmod +x src-tauri/binaries/my-app-byoa-aarch64-apple-darwin
   ```

   他のプラットフォームでは、[お使いのプラットフォームに対応するファイルとターゲット](/ja/guide/byoa/distribution#files)を使用してください。

3. `src-tauri/tauri.conf.json` で独自の `identifier` を設定し、`bundle` オブジェクトに `externalBin` を追加します。

   ```json
   {
     "identifier": "com.example.my-app",
     "bundle": {
       "externalBin": ["binaries/my-app-byoa"]
     }
   }
   ```

   ファイル内の他のキーはそのまま残してください。

## 4. プラグインを登録する

`src-tauri/src/lib.rs` を置き換えます。このポリシーでは、ホームディレクトリ内の `byoa-demo` ディレクトリでのみ実行を許可します。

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

次に、ウィンドウに 2 つのプラグインの使用を許可します。`src-tauri/capabilities/default.json` の `permissions` を変更します。

```json
{
  "permissions": ["core:default", "opener:default", "byoa:default"]
}
```

ファイル内の他のキーはそのまま残してください。

## 5. インターフェースを追加する

`src/index.css` の内容を削除します。プロジェクトテンプレートのスタイルは BYOA コンポーネントの見た目にも影響するためです。

次に、`src/App.tsx` を置き換えます。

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

## 6. 実行する

1. エージェント用のディレクトリを作成します。アプリケーションを起動する前に、このディレクトリが存在している必要があります。

   ```sh
   mkdir -p ~/byoa-demo
   ```

2. アプリケーションを起動します。初回のビルドでは、Cargo がすべての依存関係をダウンロードしてコンパイルするため、数分かかります。

   ```sh
   npx tauri dev
   ```

3. ウィンドウに **Choose an agent** と 5 つのエージェントが表示されます。利用可能なエージェントには、プランまたはアカウントが表示されます。それ以外のエージェントには、**Set up** や **Log in** など、次に行う操作が表示されます。
4. 利用可能なエージェントを選択します。プロンプト入力欄が表示されます。
5. `Create the file hello.txt with a short greeting` と入力し、**Run** を選択します。ステータスには、まずエージェントが起動中であることが表示され、次に作業中であることが表示されます。
6. エージェントがファイルを変更しようとすると、パスと変更内容を示す権限リクエストが表示されます。**Allow once** を選択します。実際の選択肢はエージェントによって異なります。
7. ステータスが **Finished** に変わります。ファイルは `~/byoa-demo` にあります。

**警告:** 実行には、選択したエージェントのプランまたは API キーが使用されます。このディレクトリはサンドボックスではありません。エージェントは、アプリケーションを実行しているユーザーの権限で動作します。

ウィンドウに **BYOA is not installed** または **BYOA stopped** と表示された場合は、[トラブルシューティング](/ja/guide/byoa/troubleshooting)を参照してください。

## 次のステップ

- [Tauri との統合](/ja/guide/byoa/tauri)では、ユーザーがディレクトリを選択できるようにする方法を説明します。
- [実行と権限](/ja/guide/byoa/runs)では、セッション、キャンセル、権限リクエストについて説明します。
- [アプリケーションの配布](/ja/guide/byoa/distribution)では、インストーラーを準備する方法を説明します。
