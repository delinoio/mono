# ダウンロード

コマンドラインツールと OwnSand デバイスエージェントは、それぞれ単一の実行ファイルとして GitHub Releases で公開されています。このページでは、ファイルの選択、検証、インストール、更新、削除の方法を説明します。

## ファイルを選択する

このページでは `byoa` コマンドは扱いません。インストール方法については、[BYOA ガイド](/ja/guide/byoa/command-line)をご覧ください。

各ツールは個別にリリースされます。リリース名は、`delino-cli@<version>` のように、ツール名、`@` 記号、バージョンを並べたものです。GitHub の **Latest** ラベルは、すべてのツールの中で最も新しいリリースにのみ表示されるため、必要なツールのリリースを選択してください。

| ツール                       | リリース                                                                                   | ライセンス                                 |
| ---------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| Delino CLI                   | [delino-cli](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | Apache License 2.0                         |
| OwnSand デバイスエージェント | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| Delino Gateway               | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Apache License 2.0                         |

Delino CLI のコマンド名は `delino` です。OwnSand のコマンド（`delino ownsand`）と SandRun のコマンド（`delino sandrun`）が含まれています。従来の個別ツール `ownsand` と `sandrun` に代わるもので、これらの個別ツールの新しいバージョンは今後リリースされません。

Intel および AMD プロセッサの場合は `amd64` を使用してください。Apple シリコンおよびその他の 64 ビット ARM プロセッサの場合は `arm64` を使用してください。

| システム         | Delino CLI                 | OwnSand デバイスエージェント      |
| ---------------- | -------------------------- | --------------------------------- |
| Linux、`amd64`   | `delino-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux、`arm64`   | `delino-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS、`amd64`   | `delino-darwin-amd64`      | 提供なし                          |
| macOS、`arm64`   | `delino-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows、`amd64` | `delino-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows、`arm64` | `delino-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway は Linux でのみ利用できます。

- **アーカイブ:** `delino-gateway-v<version>-linux-amd64.tar.gz` または `delino-gateway-v<version>-linux-arm64.tar.gz`。アーカイブには実行ファイル `delino-gateway` とライセンスファイルが含まれています。
- **コンテナイメージ:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`。Docker がアーキテクチャを選択します。

各リリースには、ライセンスファイルとチェックサムの一覧である `SHA256SUMS` も含まれています。これらのツールは、Homebrew、WinGet、Linux のパッケージリポジトリでは提供されていません。

## ファイルとチェックサムをダウンロードする

お使いのシステムに対応するファイルと `SHA256SUMS` を、同じリリースから同じディレクトリにダウンロードしてください。ブラウザまたはコマンドを使用できます。次の例では、Apple シリコン搭載 Mac 用の Delino CLI をダウンロードします。`<version>` はリリースページに記載されているバージョンに置き換えてください。

```sh
release="https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
curl -fLO "$release/delino-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

Windows の PowerShell の場合:

```powershell
$release = "https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
Invoke-WebRequest "$release/delino-windows-amd64.exe" -OutFile delino-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## ダウンロードしたファイルを検証する {#check}

チェックサムで、ファイルに欠損がなく、リリースに記載されているファイルと一致することを確認できます。

Linux の場合:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

macOS の場合:

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

コマンドの実行結果に、`delino-darwin-arm64: OK` のように、ファイル名と `OK` が表示されることを確認してください。`FAILED` と表示された場合は、ファイルを削除して再度ダウンロードしてください。

Windows の場合は、1 行目にファイル名を指定してください。

```powershell
$file = "delino-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

最後のコマンドの実行結果に `True` が表示されることを確認してください。

## Linux と macOS にインストールする

`PATH` に含まれるディレクトリに、短い名前でファイルをインストールします。この手順が完了すると、ダウンロード時のファイル名は関係なくなります。

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 delino-darwin-arm64 /usr/local/bin/delino
```

他のファイルにも同じコマンドを使用してください。

| ダウンロードしたファイル | インストール先                 |
| ------------------------ | ------------------------------ |
| `delino-<system>`        | `/usr/local/bin/delino`        |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Delino Gateway の場合は、先にアーカイブを展開してください。

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

インストールを確認するには、新しいターミナルを開き、次のいずれかのコマンドを実行してください。

```sh
delino version
ownsand-agent version
```

`delino help` を実行すると、コマンドとサービスの一覧が表示されます。

### macOS と Gatekeeper {#gatekeeper}

macOS 用のファイルは Apple Developer ID で署名され、Apple の公証を受けています。ブラウザでファイルをダウンロードすると、macOS はダウンロードしたファイルであることを示すマークを付け、初回実行時に Gatekeeper がファイルを検証します。これらのファイルは検証に合格するため、マークを削除したり、セキュリティ設定を変更したりする必要はありません。macOS が Apple に公証記録を照会するため、初回実行時にはインターネット接続が必要になる場合があります。

macOS でファイルを検証できないというメッセージが表示された場合は、**このまま開く** を選択しないでください。チェックサムを再度照合し、ファイルをリリースページから入手したことを確認してください。

ターミナルに `permission denied` と表示された場合は、ファイルに実行権限がありません。上記の `install` コマンドを使用するか、対象のファイルに対して `chmod +x` を実行してください。

## Windows にインストールする

次のコマンドを実行すると、現在のユーザー用に Delino CLI がインストールされ、そのディレクトリが `Path` に追加されます。

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force delino-windows-amd64.exe "$dir\delino.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

新しいターミナルを開き、`delino help` を実行してください。後でファイルを更新する際は、ディレクトリを `Path` に再度追加しないでください。

Windows 用のファイルにはコード署名がないため、ブラウザでダウンロードしたファイルを開くと、Windows に警告が表示される場合があります。まずチェックサムを確認してください。ダウンロードしたファイルであることを示すマークを削除するには、対象のファイルに対して `Unblock-File` を実行してください。

デバイスエージェントは Windows サービスとして動作します。インストール方法については、[OwnSand ガイド](/ja/guide/ownsand)をご覧ください。

## ツールにアクセス権を付与する {#access}

Delino CLI はサービスごとに API キーを使用します。

- **OwnSand:** [OwnSand コンソール](https://console.delino.io/products/ownsand)の **API キー**で組織キーを作成し、`OWNSAND_API_KEY` に設定してください。
- **SandRun:** [SandRun コンソール](https://console.delino.io/products/sandrun)の **API キー**で個人キーを作成し、`SANDRUN_API_KEY` に設定してください。このキーは開発セッションと MCP サーバーでのみ使用できます。

Bash では、次のコマンドを使用すると、キーを画面に表示せずに読み込むことができます。

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

CLI には、すべてのサービスに一度にログインする `delino login` コマンドもあります。ただし、現在リリースされているファイルではまだ動作せず、`logto: the tenant endpoint and the application ID are required` で始まるエラーが表示されて停止します。API キーを使用するか、コンソールで操作を行ってください。

## 更新する {#update}

コマンドラインツールには、自動更新機能も新しいバージョンの通知機能もありません。ツールを更新するには、新しいファイルをダウンロードして検証し、古いファイルに上書きインストールしてください。

Linux でデバイスエージェントを更新するには、新しいファイルをインストールしてサービスを再起動します。

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**警告:** エージェントを再起動すると、デバイス上で実行中のすべてのサンドボックスが終了します。デバイス上で実行中のサンドボックスがなくなるまで待ってください。デバイスにインストールされるバージョンは、OwnSand の組織設定にある**エージェントのバージョンポリシー**によって決まります。エージェントについては、[OwnSand ガイド](/ja/guide/ownsand)をご覧ください。

Delino Gateway を更新する場合は、先に [Delino Gateway ガイド](/ja/guide/gateway)をお読みください。

## アンインストールする {#uninstall}

1. 実行ファイルを削除します。Linux と macOS の場合:

   ```sh
   sudo rm /usr/local/bin/delino
   ```

   Windows の場合は、`%LOCALAPPDATA%\Programs\Delino` から `delino.exe` を削除してください。

2. 設定ディレクトリが存在する場合は削除します。

   | システム | ディレクトリ                           |
   | -------- | -------------------------------------- |
   | Linux    | `~/.config/delino`                     |
   | macOS    | `~/Library/Application Support/delino` |
   | Windows  | `%AppData%\delino`                     |

3. コンソールで **API キー**を開き、ツールが使用していたキーを失効させます。

デバイスエージェントを削除する前に、OwnSand コンソールでデバイスを削除してください。デバイスについては、[OwnSand ガイド](/ja/guide/ownsand)をご覧ください。

## 次のステップ

- [OwnSand をセットアップする](/ja/guide/ownsand)。
- [SandRun をセットアップする](/ja/guide/sandrun)。
- [Delino Gateway を起動する](/ja/guide/gateway)。
