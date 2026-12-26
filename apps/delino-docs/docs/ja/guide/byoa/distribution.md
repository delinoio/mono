# アプリケーションを配布する

ユーザーが `byoa` の存在を知る必要はありません。実行ファイルを Tauri のサイドカーとしてアプリケーションに組み込み、ライセンスファイルを追加し、ユーザーがエージェントを入手する方法を決めます。

## プラットフォームごとのファイル {#files}

[リリース `byoa@0.2.2`](https://github.com/delinoio/mono/releases/tag/byoa%400.2.2) からファイルをダウンロードします。Tauri では、ビルドする Rust ターゲットごとに 1 つの実行ファイルが必要です。ファイル名は、サイドカー名、ハイフン、ターゲットの順に組み合わせます。

| リリースのファイル       | Rust ターゲット             | `src-tauri/binaries/` 内のファイル名      |
| ------------------------ | --------------------------- | ----------------------------------------- |
| `byoa-darwin-arm64`      | `aarch64-apple-darwin`      | `my-app-byoa-aarch64-apple-darwin`        |
| `byoa-darwin-amd64`      | `x86_64-apple-darwin`       | `my-app-byoa-x86_64-apple-darwin`         |
| `byoa-linux-amd64`       | `x86_64-unknown-linux-gnu`  | `my-app-byoa-x86_64-unknown-linux-gnu`    |
| `byoa-linux-arm64`       | `aarch64-unknown-linux-gnu` | `my-app-byoa-aarch64-unknown-linux-gnu`   |
| `byoa-windows-amd64.exe` | `x86_64-pc-windows-msvc`    | `my-app-byoa-x86_64-pc-windows-msvc.exe`  |
| `byoa-windows-arm64.exe` | `aarch64-pc-windows-msvc`   | `my-app-byoa-aarch64-pc-windows-msvc.exe` |

`my-app-byoa` などの独自の名前を使用し、`byoa` は使用しないでください。Linux パッケージではサイドカーが `/usr/bin` にインストールされるため、`byoa` という名前を使用すると、別途インストールされたコマンドを上書きするおそれがあります。

## ビルド時にファイルをダウンロードする

次のスクリプトは、1 つのプラットフォーム用の実行ファイルをダウンロードし、検証してから適切な場所に配置します。ライセンスファイルも取得します。`scripts/get-byoa.sh` として保存してください。

```bash
#!/usr/bin/env bash
set -euo pipefail

version=0.2.2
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

`tauri dev` と `tauri build` の前に実行します。

```sh
bash scripts/get-byoa.sh
bash scripts/get-byoa.sh x86_64-apple-darwin
```

最初のコマンドでは、使用しているマシンのターゲットが使われます。`src-tauri/binaries` と `src-tauri/byoa-licenses` を `.gitignore` に追加してください。

### macOS ユニバーサルアプリケーション

`universal-apple-darwin` ターゲットの場合、Tauri には各アーキテクチャ用のファイルが 1 つずつと、両方のアーキテクチャを含むファイルが 1 つの計 3 ファイルが必要です。スクリプトで 2 つのファイルを取得し、結合します。

```sh
cd src-tauri/binaries
lipo -create -output my-app-byoa-universal-apple-darwin \
  my-app-byoa-aarch64-apple-darwin my-app-byoa-x86_64-apple-darwin
```

## バンドルを設定する {#configure-the-bundle}

`src-tauri/tauri.conf.json` の `bundle` オブジェクトに、実行ファイルとライセンスを追加します。

```json
{
  "bundle": {
    "externalBin": ["binaries/my-app-byoa"],
    "resources": { "byoa-licenses/": "licenses/byoa/" }
  }
}
```

ライセンスファイルは必須です。`byoa` を含むアプリケーションには、`LICENSE`、`NOTICE`、`GO-LICENSE`、`THIRD-PARTY-LICENSES.txt` も含める必要があります。

ターゲット用の実行ファイルがない場合、`tauri build` と `cargo build` は失敗します。

## 実行時に実行ファイルを見つける

Tauri は、アプリケーションの実行ファイルと同じディレクトリにサイドカーを配置し、ファイル名からターゲットを取り除きます。これは `tauri dev` とバンドルの両方に当てはまります。

| 配置先                 | サイドカーのパス                               |
| ---------------------- | ---------------------------------------------- |
| `tauri dev`            | `src-tauri/target/debug/my-app-byoa`           |
| macOS アプリケーション | `My App.app/Contents/MacOS/my-app-byoa`        |
| Linux パッケージ       | `/usr/bin/my-app-byoa`                         |
| Windows                | インストールディレクトリ内の `my-app-byoa.exe` |

[Tauri の例](/ja/guide/byoa/tauri#set-the-policy)のように、アプリケーション自体の実行ファイルのパスを基にサイドカーのパスを組み立て、`command_path` に渡します。

ランタイムに `tauri-runtime-cef` を使用する場合、Debian または RPM パッケージでは、アプリケーションの実行ファイルは `/usr/share/<product-name>` に、サイドカーは `/usr/bin` に配置されます。そのため、Linux では `/usr/bin` でもサイドカーを探すようにしてください。

各バンドルをクリーンなマシンにインストールし、エージェントの一覧が表示されることを確認します。パスが正しくない場合、アプリケーションに **BYOA is not installed** と表示されます。

## アプリケーションに署名する

- リリースに含まれる macOS 用の実行ファイルは、Delino による署名と公証が済んでいます。通常どおり、アプリケーション全体に署名し、公証を受けてください。
- Windows 用の実行ファイルは署名されていません。アプリケーションと一緒に署名してください。

## ユーザーにエージェントを提供する

BYOA にはエージェントが含まれておらず、エージェントをインストールする機能もありません。次の方法から選択できます。

- **ユーザーがエージェントをインストールする。** React コンポーネント `AgentSetup` が、公式のインストールコマンドとコピーボタン、**Check again** ボタンを表示します。コードを書く必要はありません。
- **アプリケーションがエージェントをインストールする。** アプリケーション独自のセットアップ画面から、ベンダーの公式インストーラーを実行します。その後、エージェントの一覧を再取得します。
- **パスがわかっている。** ポリシーの `agent_path` に絶対パスを指定します。これにより、BYOA は別の場所にインストールされた同じエージェントを使用しなくなります。

必ずベンダーのプログラムを改変せずに使用し、事前に[ベンダーの利用規約](/ja/guide/byoa/agents#vendor-terms)をお読みください。

## byoa を更新する

1. ダウンロードスクリプトのバージョンと `Cargo.toml` の `tag` を新しいリリースに変更します。
2. 3 つの npm パッケージをまとめて更新します。これらのパッケージのバージョンは常に同じです。
3. アプリケーションをビルドし、エージェントの一覧表示、ログイン、権限のリクエストを伴う実行、実行のキャンセルをテストします。

コマンド、プラグイン、npm パッケージのバージョンは異なっていてもかまいません。プロトコルのメジャーバージョンが同じであれば、連携して動作します。異なる場合は、アプリケーションに **BYOA needs an update** と表示されます。

## 次のステップ

- [セキュリティとデータ](/ja/guide/byoa/security)には、リリース用のチェックリストがあります。
- [トラブルシューティング](/ja/guide/byoa/troubleshooting)には、ユーザーに表示される可能性のあるエラーの一覧があります。
