# ダウンロード

コマンドラインツールと OwnSand デバイスエージェントは、それぞれ単一の実行ファイルとして GitHub Releases で配布されています。このページでは、ファイルの選択、検証、インストール、更新、削除の方法を説明します。

## ファイルの選択

デスクトップアプリについては、[DeliDev のインストール](/ja/guide/delidev/installation)をご覧ください。`byoa` コマンドについては、[BYOA ガイド](/ja/guide/byoa/command-line)をご覧ください。[SandCrew](/ja/guide/sandcrew) と [SandFlow](/ja/guide/sandflow) は、CLI をインストールしなくてもブラウザーで利用できます。

リリースはツールごとに分かれています。リリース名は、ツール名、`@` 記号、バージョンの順に並べたもので、たとえば `delino-cli@<version>` です。GitHub では、すべてのツールの中で最も新しいリリースにのみ **Latest** ラベルが付くため、必要なツールのリリースを選択してください。

| ツール                       | リリース                                                                                   | ライセンス                                 |
| ---------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| Delino CLI                   | [delino-cli](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | Apache License 2.0                         |
| OwnSand デバイスエージェント | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| Delino Gateway               | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Apache License 2.0                         |

Delino CLI のコマンド名は `delino` です。OwnSand のコマンド（`delino ownsand`）、SandCrew のコマンド（`delino sandcrew`）、SandFlow のコマンド（`delino sandflow`）、SandRun のコマンド（`delino sandrun`）、および Delino MCP サーバー（`delino mcp`）が含まれています。従来の個別ツール `ownsand` と `sandrun` は Delino CLI に置き換えられ、今後は新しいバージョンがリリースされません。

Intel および AMD のプロセッサーには `amd64` を使用してください。Apple シリコンおよびその他の 64 ビット ARM プロセッサーには `arm64` を使用してください。

| システム         | Delino CLI                 | OwnSand デバイスエージェント      |
| ---------------- | -------------------------- | --------------------------------- |
| Linux、`amd64`   | `delino-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux、`arm64`   | `delino-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS、`amd64`   | `delino-darwin-amd64`      | 提供なし                          |
| macOS、`arm64`   | `delino-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows、`amd64` | `delino-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows、`arm64` | `delino-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway は Linux でのみ利用できます。

- **アーカイブ：** `delino-gateway-v<version>-linux-amd64.tar.gz` または `delino-gateway-v<version>-linux-arm64.tar.gz` です。アーカイブには、実行ファイル `delino-gateway` とライセンスファイルが含まれています。
- **コンテナイメージ：** `ghcr.io/delinoio/mono/delino-gateway:v<version>` です。Docker がアーキテクチャを選択します。

各リリースには、ライセンスファイルとチェックサムの一覧 `SHA256SUMS` も含まれています。これらのツールは、Homebrew、WinGet、Linux のパッケージリポジトリでは配布されていません。

## ファイルとチェックサムのダウンロード

お使いのシステムに対応するファイルと `SHA256SUMS` を、同じリリースから同じディレクトリにダウンロードしてください。ブラウザーまたはコマンドを使用できます。次の例では、Apple シリコン搭載 Mac 用の Delino CLI をダウンロードします。`<version>` はリリースページに記載されているバージョンに置き換えてください。

```sh
release="https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
curl -fLO "$release/delino-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

Windows の PowerShell では、次のコマンドを実行します。

```powershell
$release = "https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
Invoke-WebRequest "$release/delino-windows-amd64.exe" -OutFile delino-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## ダウンロードしたファイルの検証 {#check}

チェックサムを使って、ファイルが完全にダウンロードされ、リリースに記載されているファイルと一致することを確認できます。

Linux の場合：

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

macOS の場合：

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

コマンドの出力に、`delino-darwin-arm64: OK` のようにファイル名と `OK` が表示されることを確認してください。`FAILED` と表示された場合は、ファイルを削除して再度ダウンロードしてください。

Windows では、1 行目にダウンロードしたファイルの名前を指定してください。

```powershell
$file = "delino-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

最後のコマンドで `True` と表示されることを確認してください。

## Linux と macOS へのインストール

`PATH` に含まれるディレクトリに、短い名前を付けてファイルをインストールしてください。この手順を終えると、ダウンロード時のファイル名は不要になります。

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 delino-darwin-arm64 /usr/local/bin/delino
```

ほかのファイルにも同じコマンドを使用してください。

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

macOS 用のファイルは、Apple Developer ID で署名され、Apple の公証を受けています。ブラウザーでファイルをダウンロードすると、macOS がダウンロードしたファイルであることを示すマークを付け、初回実行時に Gatekeeper がファイルを検証します。これらのファイルは検証に合格するため、マークを削除したり、セキュリティ設定を変更したりする必要はありません。初回実行時には、macOS が Apple に公証記録を照会するため、インターネット接続が必要になる場合があります。

ファイルを検証できないと macOS に表示された場合は、**このまま開く**を選択しないでください。チェックサムをもう一度照合し、リリースページからダウンロードしたファイルであることを確認してください。

ターミナルに `permission denied` と表示された場合は、ファイルに実行権限がありません。上記の `install` コマンドを使用するか、ファイルに対して `chmod +x` を実行してください。

## Windows へのインストール

次のコマンドは、お使いのユーザーアカウントに Delino CLI をインストールし、インストール先のディレクトリを `Path` に追加します。

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force delino-windows-amd64.exe "$dir\delino.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

新しいターミナルを開き、`delino help` を実行してください。後でファイルを更新するときは、ディレクトリを `Path` に再度追加しないでください。

Windows 用のファイルにはコード署名がないため、ブラウザーでダウンロードしたファイルを開くと、Windows が警告を表示する場合があります。まずチェックサムを確認してください。ダウンロードマークを削除するには、ファイルに対して `Unblock-File` を実行してください。

デバイスエージェントは Windows サービスとして実行されます。インストール方法については、[OwnSand ガイド](/ja/guide/ownsand)をご覧ください。

## ツールへのアクセス権の付与 {#access}

Delino CLI はサービスごとに API キーを使用します。

- **OwnSand：** [OwnSand コンソール](https://console.delino.io/products/ownsand)で **API キー**を開きます。[個人用または組織用のキー](/ja/guide/ownsand/organizations#api-keys)を作成し、`OWNSAND_API_KEY` に設定してください。
- **SandRun：** [SandRun コンソール](https://console.delino.io/products/sandrun)の **API キー**で個人用のキーを作成し、`SANDRUN_API_KEY` に設定してください。このキーは SandRun の開発セッションと SandRun MCP 操作でのみ使用できます。
- **SandCrew および SandFlow：** Delino Console にはこれらのサービス用の **API キー**ページがありません。登録済みの Logto テナントとアプリケーション用に `DELINO_LOGTO_ENDPOINT` と `DELINO_LOGTO_APP_ID` を設定し、`delino login` で Logto ユーザーとしてログインしてから CLI で個人用キーを作成してください（既存の API キーではキーを管理できません）。`--org`、`SANDCREW_ORG`、または `SANDFLOW_ORG` で組織を選択し、`delino sandcrew api-key create --name <name>` または `delino sandflow api-key create --name <name>` を実行して、返されたシークレットを `SANDCREW_API_KEY` または `SANDFLOW_API_KEY` に設定します。キーの管理には、同じコマンドグループの `api-key list` と `api-key revoke <api-key-id>` を使用してください。`SANDCREW_API_KEY` と `SANDFLOW_API_KEY` は保存済みの Logto ログインより優先されるため、`api-key` コマンドを実行する前に `SANDCREW_API_KEY` または `SANDFLOW_API_KEY` を一時的に解除してください。登録済みの Logto CLI アプリケーションがない場合は、[Delino Console](https://console.delino.io) で SandCrew と SandFlow を使用してください。

Bash では、次のコマンドでキーを画面に表示せずに入力できます。

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

CLI には、すべてのサービスに一度にログインできる `delino login` コマンドもあります。リリース済みのバイナリには組み込みの Logto 設定が含まれていないため、登録済みのテナントとアプリケーション向けに `DELINO_LOGTO_ENDPOINT` と `DELINO_LOGTO_APP_ID` を設定しない限り、`delino login` は `logto: the tenant endpoint and the application ID are required` エラーで停止します。設定していない場合は、API キーを使用するか、コンソールで操作してください。

## 更新 {#update}

コマンドラインツールには、自動更新機能や新しいバージョンの通知機能はありません。ツールを更新するには、新しいファイルをダウンロードして検証し、古いファイルに上書きインストールしてください。

Linux でデバイスエージェントを更新するには、新しいファイルをインストールし、サービスを再起動してください。

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**警告：** エージェントを再起動すると、デバイス上で実行中のすべてのサンドボックスが終了します。デバイス上で実行中のサンドボックスがなくなるまでお待ちください。組織のデバイスにインストールされるバージョンは、OwnSand の組織設定にある**エージェントのバージョンポリシー**で決まります。エージェントについて詳しくは、[OwnSand ガイド](/ja/guide/ownsand)をご覧ください。

Delino Gateway を更新する場合は、先に [Delino Gateway ガイド](/ja/guide/gateway)をお読みください。

## アンインストール {#uninstall}

1. ツールが使用していたキーを失効させます。OwnSand と SandRun の場合は、コンソールで **API キー**を開きます。SandCrew と SandFlow の場合は、実行ファイルと設定ディレクトリを削除する前に、Logto ユーザーとしてログインした状態で `SANDCREW_API_KEY` または `SANDFLOW_API_KEY` を一時的に解除し、`delino sandcrew api-key revoke <api-key-id>` または `delino sandflow api-key revoke <api-key-id>` を実行してください。

2. 実行ファイルを削除します。Linux と macOS では、次のコマンドを実行してください。

   ```sh
   sudo rm /usr/local/bin/delino
   ```

   Windows では、`%LOCALAPPDATA%\Programs\Delino` から `delino.exe` を削除してください。

3. 設定ディレクトリが存在する場合は削除します。

   | システム | ディレクトリ                           |
   | -------- | -------------------------------------- |
   | Linux    | `~/.config/delino`                     |
   | macOS    | `~/Library/Application Support/delino` |
   | Windows  | `%AppData%\delino`                     |

デバイスエージェントを削除する前に、OwnSand コンソールでデバイスを削除してください。デバイスについて詳しくは、[OwnSand ガイド](/ja/guide/ownsand)をご覧ください。

## 次のステップ

- [OwnSand のセットアップ](/ja/guide/ownsand)。
- [SandRun のセットアップ](/ja/guide/sandrun)。
- [Delino Gateway の起動](/ja/guide/gateway)。
