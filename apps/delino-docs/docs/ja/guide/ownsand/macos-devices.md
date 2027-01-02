# macOS デバイス

Mac では、Apple の Virtualization フレームワークを使用して Linux サンドボックスと macOS サンドボックスを実行します。

## 要件

| 項目           | 要件                                                                                                      |
| -------------- | --------------------------------------------------------------------------------------------------------- |
| Mac            | Apple シリコン搭載モデル。Intel 搭載 Mac 用のエージェントはありません                                     |
| ホストシステム | macOS 15 以降                                                                                             |
| 権限           | 管理者アカウント。サービスは root として実行されます                                                      |
| ディスク       | ベースイメージとすべてのサンドボックスのディスクを保存するための空き容量                                  |
| ネットワーク   | [ファイアウォールの表](/ja/guide/ownsand/networking#firewall)に記載されているホストへのアウトバウンド接続 |

Firecracker などのハイパーバイザーは必要ありません。

## エージェントのインストール

最新の[デバイスエージェントのリリース](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)から、署名済みの macOS パッケージ（`ownsand-agent-darwin-arm64.pkg`）またはスタンドアロンバイナリ（`ownsand-agent-darwin-arm64`）をインストールできます。

### macOS パッケージでインストールする

1. クイックスタートの[ステップ 1](/ja/guide/ownsand/quickstart#create-an-organization) と[ステップ 2](/ja/guide/ownsand/quickstart#link-billing) に従って、組織を選択し、請求先アカウントをリンクします。
2. `ownsand-agent-darwin-arm64.pkg` をダウンロードし、管理者アカウントでログインした状態で起動ボリューム上で開きます。インストーラーはエージェントを `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` に配置し、`launchd` サービス（`/Library/LaunchDaemons/io.delino.ownsand-agent.plist`）を構成します。`ownsand-agent` は `PATH` に追加されず、Mac の登録も行われません。同じリリースまたは新しいリリースで再インストールまたは修復しても、既存の登録、サンドボックス、イメージ、スナップショットは保持されます。
3. `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent enroll` を実行して Mac を登録します。
4. 次のセクションの手順で少なくとも 1 つのベースイメージをインストールします。パッケージでは `ownsand-agent` が `PATH` に追加されないため、以下の `image install`、`version`、`image build`、`status` コマンドを実行する際は `ownsand-agent` の代わりに `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` を使用してください。
5. `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status` でデバイスの状態を確認し、コンソールで**デバイス**を開いて Mac を選択し、上限を設定します。

パッケージでインストールした環境を後からアンインストールするには、管理者権限で `/Library/PrivilegedHelperTools/io.delino.ownsand-uninstall` を実行します（`sudo /Library/PrivilegedHelperTools/io.delino.ownsand-uninstall`）。

### スタンドアロンバイナリをインストールする

1. クイックスタートの[ステップ 1](/ja/guide/ownsand/quickstart#create-an-organization) と[ステップ 2](/ja/guide/ownsand/quickstart#link-billing) に従って、組織を選択し、請求先アカウントをリンクします。
2. 最新の[デバイスエージェントのリリース](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)から `ownsand-agent-darwin-arm64` と `SHA256SUMS` をダウンロードします。
3. ファイルを検証してからインストールします。

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   最初のコマンドで `ownsand-agent-darwin-arm64: OK` と表示されます。ファイルは Developer ID で署名され、公証を受けています。署名には仮想マシンを起動するための権限が含まれているため、再署名しないでください。

4. 次のコマンドを実行し、ターミナルを開いたままにします。10 分以内にスマートフォンまたはコンピューターでリンクを開きます。ログインして組織を選択し、Mac の名前を確認してから、ターミナルに表示されたコードを入力して登録を承認します。

   ```sh
   sudo ownsand-agent enroll
   ```

5. 以降のセクションに従って、ベースイメージを少なくとも 1 つインストールします。
6. サービスをインストールして起動します。

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. `sudo ownsand-agent status` でデバイスの状態を確認します。接続状態は `connected` と表示されます。
8. コンソールで**デバイス**を開き、Mac を選択して上限を設定します。

## Linux ベースイメージの追加

[Delino が提供するイメージ](/ja/guide/ownsand/base-images#download-the-linux-image)を使用する場合は、`sudo ownsand-agent image install`（macOS パッケージの場合は `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent image install`）を実行し、以下の 2 つのステップをスキップしてください。代わりに小容量のイメージをビルドする場合は、以下の手順に従います。

1. この Mac または別のコンピューターで `arm64` イメージをビルドします。ビルドには Git、Go 1.26.1 以降、Docker が必要です。

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. イメージを状態保存用ディレクトリにコピーします。

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

フル機能の Linux ディストリビューションを使用するには、[より大きな Linux イメージ](/ja/guide/ownsand/larger-linux-image)を作成してください。

## macOS ベースイメージの追加 {#macos-base-image}

エージェントは新しいディスクイメージに macOS をインストールします。復元イメージを指定しない場合は、この Mac がサポートする最新バージョンの macOS を Apple からダウンロードします。macOS のライセンス条項を遵守する責任は、お客様の組織にあります。

macOS パッケージをインストールした場合は、以下の `version` コマンドと `image build` コマンドで `ownsand-agent` の代わりに `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` を使用してください。

1. 使用しているエージェントのバージョンに対応するソースコードからゲストヘルパーをビルドします。エージェントがゲストヘルパーをイメージにインストールします。このステップには Git と Go 1.26.1 以降が必要です。

   ```sh
   git clone --depth 1 --branch "ownsand-agent@$(ownsand-agent version)" https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   go build -o ../ownsand-guest ./cmds/ownsand-guest
   cd ..
   ```

2. イメージをビルドします。

   ```sh
   sudo ownsand-agent image build --guest-binary ./ownsand-guest
   ```

ビルドの進行状況は JSON Lines 形式で出力されます。完了すると `Built the macOS base image` と表示されます。実行中のエージェントが新しいイメージを OwnSand に報告します。エージェントを再起動する必要はありません。

| フラグ           | デフォルト                                                                      | 説明                                |
| ---------------- | ------------------------------------------------------------------------------- | ----------------------------------- |
| `--os`           | Mac では `macos`                                                                | ゲスト OS                           |
| `--ipsw`         | サポートされている最新バージョンを Apple からダウンロード                       | 復元イメージファイル                |
| `--guest-binary` | エージェントと同じディレクトリで `ownsand-guest` を検索し、次に `PATH` 内を検索 | `arm64` 版 macOS 用のゲストヘルパー |
| `--disk-gib`     | `64`                                                                            | イメージのディスクサイズ            |
| `--cpus`         | `4`                                                                             | ビルド用仮想マシンの vCPU 数        |
| `--memory-mib`   | `8192`（ただし、ホストのメモリの半分が上限）                                    | ビルド用仮想マシンのメモリ容量      |

macOS サンドボックスには、イメージのディスクと同じかそれ以上の容量のディスクが必要です。デフォルト設定を使用する場合は、64 GiB 以上のディスクを指定して macOS サンドボックスを作成してください。復元イメージによっては、vCPU 数とメモリ容量にも最小要件があります。

macOS サンドボックスではコマンドが root として実行され、ログイン用のユーザーアカウントはありません。ビルド時にスリープ、Spotlight のインデックス作成、macOS アップデートの自動確認が無効になります。ゲスト内で macOS をアップデートすることはできません。新しいバージョンを使用するには、イメージを再度ビルドしてください。

## サービス {#service}

| 操作                     | コマンド                                                                                                                     |
| ------------------------ | ---------------------------------------------------------------------------------------------------------------------------- |
| 起動                     | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist`                                       |
| 停止                     | `sudo launchctl bootout system/io.delino.ownsand-agent`                                                                      |
| 再起動                   | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                                                                 |
| ログの確認               | `sudo tail -f /Library/Logs/ownsand-agent.log`                                                                               |
| エージェントの状態の確認 | `sudo ownsand-agent status`（macOS パッケージの場合は `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status`） |

サービスは Mac の起動時に、ユーザーがログインする前に起動します。Mac がスリープしないように設定してください。スリープ中の Mac はオフラインになります。

**警告:** デフォルトでは、サービスを停止または再起動すると、[一時停止中のサンドボックス](/ja/guide/ownsand/sandboxes#pause)を含め、その Mac 上のすべてのサンドボックスが終了します。計画的な作業を行う前に、[デバイスをドレイン](/ja/guide/ownsand/manage-devices#drain)してください。

## 制限事項

- 1 台の Mac 上に同時に存在できる macOS サンドボックスは最大 2 つです。一時停止中のサンドボックスはこの上限にカウントされますが、Linux サンドボックスはカウントされません。
- エージェントは独自のネットワークプログラムを使用してサンドボックスをネットワークに接続します。Mac 上にインターフェイスやファイアウォールルールを作成することはありません。
- macOS のスナップショットは、そのスナップショットのハードウェアモデルをサポートする Mac でのみ実行できます。

## 次のステップ

- [デバイスの管理](/ja/guide/ownsand/manage-devices): 上限の設定、更新、削除について説明します。
- [スナップショットとテンプレート](/ja/guide/ownsand/snapshots-and-templates): セットアップ済みの macOS ディスクを保存する方法を説明します。
