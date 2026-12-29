# Tauri との統合

Rust プラグイン `tauri-plugin-byoa` は、ウィンドウごとに `byoa` コマンドを起動し、コマンドと Web コンテンツの間でメッセージを中継します。ポリシーはアプリケーションの Rust コードで設定します。Web コンテンツからは変更できません。

初めてのアプリケーションを作成する手順の全体については、[クイックスタート](/ja/guide/byoa/quickstart)をご覧ください。

## バージョン

| パッケージ                                | バージョン           |
| ----------------------------------------- | -------------------- |
| `tauri`                                   | `3.0.0-alpha.7` 固定 |
| `tauri-build`                             | `3.0.0-alpha.5`      |
| `tauri-runtime-wry`（システムの WebView） | `3.0.0-alpha.7`      |
| `tauri-runtime-cef`（Chromium）           | `3.0.0-alpha.8`      |
| `@tauri-apps/api`                         | `3.0.0-alpha.4` 固定 |
| `@tauri-apps/cli`                         | `3.0.0-alpha.7`      |
| Rust                                      | 1.95 以降            |

このプラグインは Tauri 2 をサポートしていません。Tauri 3 のアルファ版ではインターフェースが変更される可能性があるため、バージョンは固定されています。Tauri を更新する前に、新しいバージョンをサポートする BYOA リリースがあるか確認してください。

## 依存関係の追加

このクレートは crates.io では公開されていません。`src-tauri/Cargo.toml` でリリースタグを指定した Git 依存関係を使用してください。

```toml
[dependencies]
tauri = "=3.0.0-alpha.7"

[target.'cfg(not(any(target_os = "android", target_os = "ios")))'.dependencies]
tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.2.6" }
```

- 初回ビルド時には `delinoio/mono` リポジトリ全体がダウンロードされますが、Cargo がコンパイルするのはプラグインとその依存関係だけです。
- `Cargo.lock` には正確なコミットが記録されます。このファイルをコミットしてください。
- タグの代わりにコミットを使用するには、`tag` を `rev = "768da4eb3ddd978bdd4bb7fbdc9cc5e330fa6ddd"` に置き換えます。これは `byoa@0.2.6` のコミットです。
- クレートのバージョンは `0.0.0` です。使用しているリリースはタグで確認できます。

Web コンテンツ用の npm パッケージをインストールします。

```sh
npm install --save-exact @tauri-apps/api@3.0.0-alpha.4
npm install @delino/byoa-tauri @delino/byoa-react
```

## ポリシーの設定 {#set-the-policy}

`tauri_plugin_byoa::init` は、`Policy` を返す関数を受け取ります。プラグインは接続を新たに確立するたびにこの関数を呼び出すため、アプリケーションの現在の状態を利用できます。

| メソッド                         | 効果                                                                                                                                                        | 指定しない場合                                                                         |
| -------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------- |
| `allow_directory(path)`          | このディレクトリとそのサブディレクトリでの実行を許可します。パスは絶対パスで、ディレクトリは存在している必要があります。複数回呼び出せます。                | 実行を開始できません。ユーザーは引き続きエージェントの一覧を表示し、ログインできます。 |
| `allow_auto_approve()`           | エージェントが確認を求めずに操作する実行を許可します。                                                                                                      | このような実行は `AUTO_APPROVE_NOT_ALLOWED` エラーで失敗します。                       |
| `allow_codex_persistent_rules()` | ユーザーは、すべての Codex セッションとプロジェクトに適用されるコマンドプレフィックスを永続的に承認できます。追加の引数があるコマンドも対象です。           | 一時的な Codex の承認オプションだけが表示されます。                                    |
| `command_path(path)`             | 指定した `byoa` 実行ファイルを使用します。パスは絶対パスである必要があります。他の場所は検索しません。                                                      | プラグインが [`byoa` を検索](#search)します。                                          |
| `agent_path(agent, path)`        | 特定のエージェントに指定した実行ファイルを使用します。`agent` には `Agent::Codex`、`ClaudeCode`、`Grok`、`Antigravity`、`OpenCode` のいずれかを指定します。 | `byoa` が[エージェントを検索](/ja/guide/byoa/agents#search)します。                    |

**警告:** 許可されたディレクトリはサンドボックスではありません。制限されるのは実行を開始できる場所だけです。エージェントは、ユーザーがアクセスできるすべてのファイルにアクセスできます。

すべての Tauri 接続で、Codex の永続ルールのポリシーに対応する `byoa` のリリースを同梱してください。プラグインは既定で `--deny-codex-persistent-rules` を渡します。`allow_codex_persistent_rules()` を呼び出すと `--allow-codex-persistent-rules` を渡します。古い実行ファイルはリクエストを処理する前に終了します。

### ユーザーにディレクトリを選択させる

ディレクトリの選択は Rust コードで行います。Web コンテンツから独自のコマンドにパスを送信できるようにすると、Web コンテンツが任意のディレクトリを許可できてしまいます。

この例ではダイアログプラグイン（`tauri-plugin-dialog = { version = "=3.0.0-alpha.4", default-features = false, features = ["xdg-portal"] }`）を使用します。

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

新しいポリシーは既存の接続には適用されません。ディレクトリが変わったら、新しい接続を開いてください。React では、ディレクトリをプロバイダーの `key` として使用します。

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

すると React が古いプロバイダーを削除し、そのプロバイダーの実行と接続が停止します。新しいプロバイダーは新しいポリシーで接続します。

## 権限

Web コンテンツには `byoa:default` 権限が必要です。`src-tauri/capabilities/` 内のケイパビリティ（例: `desktop.json`）に追加してください。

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

`byoa:default` には `byoa:allow-connect`、`byoa:allow-send`、`byoa:allow-close` が含まれます。BYOA にはこの 3 つすべてが必要です。`opener:default` は、opener プラグインでログインページを開くための権限です。

**警告:** `byoa:default` は、自分のアプリケーションのコンテンツを読み込むウィンドウにのみ付与してください。リモートコンテンツを読み込むウィンドウは、許可されたディレクトリで実行を開始し、権限リクエストに自ら応答できてしまいます。

アプリケーションにコンテンツセキュリティポリシーが設定されている場合は、Rust コードへの接続を許可してください。

```json
{
  "app": {
    "security": {
      "csp": "default-src 'self'; connect-src 'self' ipc: http://ipc.localhost"
    }
  }
}
```

## byoa の検索 {#search}

`command_path` を指定しない場合、プラグインは次の順序で検索し、最初に見つかった `byoa` を使用します。

1. `PATH` に含まれる絶対パスのディレクトリ。
2. `~/.local/bin` と `~/go/bin`。
3. macOS と Linux では `/opt/homebrew/bin`、`/usr/local/bin`、`/home/linuxbrew/.linuxbrew/bin`。Windows では `%LOCALAPPDATA%\Microsoft\WinGet\Links`。

リリース時には、[`byoa` をアプリケーションに同梱](/ja/guide/byoa/distribution)し、`command_path` を設定してください。これにより、アプリケーションは常にテスト済みのバージョンを使用します。

## 接続のライフサイクル

- 接続ごとに専用の `byoa` プロセスがあります。接続は、それを開いた WebView に属し、他の WebView からは使用できません。
- `ByoaProvider` は接続を 1 つ開き、React がプロバイダーを削除するとその接続を閉じます。
- WebView が別のページを読み込んだとき、ウィンドウが閉じられたとき、アプリケーションが終了したときにも接続は閉じられます。
- 接続が閉じられると、`byoa` は実行とログインをキャンセルし、エージェントを停止して終了します。30 秒以内に終了しない場合は、プラグインがプロセスを強制終了します。アプリケーションの終了後、`byoa` は 25 秒以内に自動的に停止します。
- `byoa` が予期せず終了すると、進行中の実行は失敗し、React コンポーネントに **BYOA stopped** と表示されます。**Check again** を選択すると新しい接続が開きます。BYOA が自動的に再実行することはありません。

## ログ {#logs}

プラグインは `tracing` クレートを使用してログを記録します。ログを表示するには、`run` の冒頭でサブスクライバーを設定してください。

```rust
tracing_subscriber::fmt().init();
```

依存関係に `tracing-subscriber = "0.3"` を追加してください。イベントには `byoa_command_not_found`、`byoa_start_failed`、`byoa_started`、`byoa_ended`、`byoa_killed` があります。プラグインは `byoa` のログも 1 行ずつ記録します。ログにプロンプト、回答、コマンド、パス、認証情報が含まれることはありません。

## React を使用せずにプラグインを利用する

`createTauriTransport()` は、`@delino/byoa-protocol` パッケージの `Transport` を返します。独自のクライアントで使用できます。[プロトコルとトランスポート](/ja/guide/byoa/protocol)をご覧ください。

## 次のステップ

- [アプリケーションの配布](/ja/guide/byoa/distribution)では、インストーラーに `byoa` を追加する方法を説明します。
- [React コンポーネント](/ja/guide/byoa/react-components)では、インターフェースについて説明します。
