# ダウンロード

コマンドラインツールと OwnSand デバイスエージェントは、GitHub Releases で単一の実行ファイルとして配布されています。このページでは、ファイルの選択、検証、インストール、更新、アンインストールの方法を説明します。

## ファイルの選択

このページでは `byoa` コマンドは扱いません。インストール方法については、[BYOA ガイド](/ja/guide/byoa/command-line)をご覧ください。

各ツールは個別にリリースされます。リリース名は、ツール名、`@` 記号、バージョンの順に並べたもので、たとえば `ownsand-cli@<version>` となります。GitHub の **Latest** ラベルは、すべてのツールの中で最も新しいリリースにのみ表示されるため、必要なツールのリリースを選択してください。

| ツール                       | リリース                                                                                   | ライセンス                                 |
| ---------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| OwnSand CLI                  | [ownsand-cli](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)       | Apache License 2.0                         |
| OwnSand デバイスエージェント | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| SandRun CLI                  | [sandrun-cli](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)       | Apache License 2.0                         |
| Delino Gateway               | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Apache License 2.0                         |

Intel および AMD プロセッサの場合は `amd64` を使用します。Apple シリコンおよびその他の 64 ビット ARM プロセッサの場合は `arm64` を使用します。

| システム         | OwnSand CLI                 | SandRun CLI                 | OwnSand デバイスエージェント      |
| ---------------- | --------------------------- | --------------------------- | --------------------------------- |
| Linux、`amd64`   | `ownsand-linux-amd64`       | `sandrun-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux、`arm64`   | `ownsand-linux-arm64`       | `sandrun-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS、`amd64`   | `ownsand-darwin-amd64`      | `sandrun-darwin-amd64`      | 提供なし                          |
| macOS、`arm64`   | `ownsand-darwin-arm64`      | `sandrun-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows、`amd64` | `ownsand-windows-amd64.exe` | `sandrun-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows、`arm64` | `ownsand-windows-arm64.exe` | `sandrun-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway は Linux でのみ利用できます。

- **アーカイブ:** `delino-gateway-v<version>-linux-amd64.tar.gz` または `delino-gateway-v<version>-linux-arm64.tar.gz`。アーカイブには実行ファイル `delino-gateway` とライセンスファイルが含まれています。
- **コンテナイメージ:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`。Docker がアーキテクチャを選択します。

各リリースには、ライセンスファイルとチェックサムの一覧である `SHA256SUMS` も含まれています。これらのツールは、Homebrew、WinGet、Linux のパッケージリポジトリからは入手できません。

## ファイルとチェックサムのダウンロード

お使いのシステムに対応するファイルと `SHA256SUMS` を、同じリリースから同じディレクトリにダウンロードしてください。ブラウザまたはコマンドを使用できます。次の例では、Apple シリコン搭載 Mac 用の OwnSand CLI をダウンロードします。`<version>` はリリースページに記載されているバージョンに置き換えてください。

```sh
release="https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
curl -fLO "$release/ownsand-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

Windows の PowerShell の場合:

```powershell
$release = "https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
Invoke-WebRequest "$release/ownsand-windows-amd64.exe" -OutFile ownsand-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## ダウンロードしたファイルの検証 {#check}

チェックサムを使用すると、ファイルに欠損がなく、リリースに記載されているファイルと一致することを確認できます。

Linux の場合:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

macOS の場合:

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

コマンドの出力に、`ownsand-darwin-arm64: OK` のようにファイル名と `OK` が表示されることを確認してください。`FAILED` と表示された場合は、ファイルを削除して再度ダウンロードしてください。

Windows の場合は、1 行目にファイル名を指定してください。

```powershell
$file = "ownsand-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

最後のコマンドで `True` と表示されることを確認してください。

## Linux と macOS へのインストール

`PATH` に含まれるディレクトリに、短い名前を付けてファイルをインストールします。この手順が完了すると、ダウンロード時のファイル名は関係なくなります。

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 ownsand-darwin-arm64 /usr/local/bin/ownsand
```

その他のファイルにも同じコマンドを使用します。

| ダウンロードしたファイル | インストール先                 |
| ------------------------ | ------------------------------ |
| `ownsand-<system>`       | `/usr/local/bin/ownsand`       |
| `sandrun-<system>`       | `/usr/local/bin/sandrun`       |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Delino Gateway の場合は、先にアーカイブを展開します。

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

インストールを確認するには、新しいターミナルを開き、次のいずれかのコマンドを実行します。

```sh
ownsand help
sandrun version
ownsand-agent version
```

`ownsand help` はコマンドの一覧を表示します。OwnSand CLI には、バージョンを表示するコマンドはありません。

### macOS と Gatekeeper {#gatekeeper}

macOS 用のファイルは Apple Developer ID で署名され、Apple の公証を受けています。ブラウザでファイルをダウンロードすると、macOS はダウンロードしたファイルであることを示す属性を付与し、初回実行時に Gatekeeper がファイルを検証します。これらのファイルは検証に合格するため、属性を削除したり、セキュリティ設定を変更したりする必要はありません。初回実行時には、macOS が Apple に公証記録を問い合わせるため、インターネット接続が必要になる場合があります。

macOS にファイルを検証できないというメッセージが表示された場合は、**このまま開く** を選択しないでください。チェックサムを再度照合し、ファイルをリリースページから入手したことを確認してください。

ターミナルに `permission denied` と表示された場合は、ファイルに実行権限がありません。上記の `install` コマンドを使用するか、ファイルに対して `chmod +x` を実行してください。

## Windows へのインストール

次のコマンドは、現在のユーザー用に OwnSand CLI をインストールし、そのディレクトリを `Path` に追加します。

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force ownsand-windows-amd64.exe "$dir\ownsand.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

新しいターミナルを開き、`ownsand help` を実行します。SandRun CLI の場合は、ファイルを `$dir\sandrun.exe` に移動します。ディレクトリを `Path` に再度追加する必要はありません。

Windows 用のファイルにはコード署名がないため、ブラウザでダウンロードしたファイルを開くと、Windows が警告を表示する場合があります。先にチェックサムを確認してください。ダウンロードしたファイルであることを示す属性を削除するには、ファイルに対して `Unblock-File` を実行します。

デバイスエージェントは Windows サービスとして実行されます。インストール方法については、[OwnSand ガイド](/ja/guide/ownsand)をご覧ください。

## ツールへのアクセス権の付与 {#access}

コマンドラインツールは API キーを使用します。

- **OwnSand CLI:** [OwnSand コンソール](https://ownsand.delino.io)の **API キー** で組織キーを作成し、`OWNSAND_API_KEY` に設定します。
- **SandRun CLI:** [SandRun コンソール](https://sandrun.delino.io)の **API キー** で個人キーを作成し、`SANDRUN_API_KEY` に設定します。このキーは開発セッションと MCP サーバーでのみ使用できます。

Bash では、次のコマンドで入力内容を画面に表示せずにキーを読み込めます。

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

これらのツールには `ownsand login` と `sandrun login` というコマンドもあります。ただし、現在リリースされているファイルではまだ動作せず、`logto: the tenant endpoint and the application ID are required` で始まるエラーが表示されて停止します。API キーを使用するか、コンソールで操作してください。

## 更新 {#update}

コマンドラインツールには、自動更新機能も新しいバージョンの通知機能もありません。ツールを更新するには、新しいファイルをダウンロードして検証し、古いファイルに上書きインストールします。

Linux でデバイスエージェントを更新するには、新しいファイルをインストールしてサービスを再起動します。

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**警告:** エージェントを再起動すると、デバイス上で実行中のすべてのサンドボックスが終了します。デバイス上で実行中のサンドボックスがなくなるまで待ってください。デバイスにインストールされるバージョンは、OwnSand の組織設定にある **エージェントのバージョンポリシー** によって決まります。エージェントについては、[OwnSand ガイド](/ja/guide/ownsand)をご覧ください。

Delino Gateway を更新する場合は、先に [Delino Gateway ガイド](/ja/guide/gateway)をお読みください。

## アンインストール {#uninstall}

1. 実行ファイルを削除します。Linux と macOS の場合:

   ```sh
   sudo rm /usr/local/bin/ownsand
   sudo rm /usr/local/bin/sandrun
   ```

   Windows の場合は、`%LOCALAPPDATA%\Programs\Delino` から `ownsand.exe` または `sandrun.exe` を削除します。

2. ツールの設定ディレクトリが存在する場合は削除します。

   | システム | OwnSand CLI                             | SandRun CLI                             |
   | -------- | --------------------------------------- | --------------------------------------- |
   | Linux    | `~/.config/ownsand`                     | `~/.config/sandrun`                     |
   | macOS    | `~/Library/Application Support/ownsand` | `~/Library/Application Support/sandrun` |
   | Windows  | `%AppData%\ownsand`                     | `%AppData%\sandrun`                     |

3. コンソールで **API キー** を開き、ツールが使用していたキーを失効させます。

デバイスエージェントを削除する前に、OwnSand コンソールでデバイスを削除してください。デバイスについては、[OwnSand ガイド](/ja/guide/ownsand)をご覧ください。

## 次のステップ

- [OwnSand をセットアップする](/ja/guide/ownsand)。
- [SandRun をセットアップする](/ja/guide/sandrun)。
- [Delino Gateway を起動する](/ja/guide/gateway)。
