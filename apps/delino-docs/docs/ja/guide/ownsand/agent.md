# デバイスエージェント

このページでは、`ownsand-agent` のコマンド、設定、ファイル、終了コードを一覧で紹介します。Linux と macOS では root として、Windows では管理者権限で開いたプロンプトでコマンドを実行してください。

## コマンド

| コマンド                        | 用途                                                                                                |
| ------------------------------- | --------------------------------------------------------------------------------------------------- |
| `ownsand-agent enroll`          | ブラウザーでの承認またはワンタイムトークンを使ってデバイスを追加します                              |
| `ownsand-agent run`             | エージェントを実行します。サービスはこのコマンドを使用します                                        |
| `ownsand-agent status`          | 登録、接続、チェック、サンドボックス、スナップショット、更新の状況を表示します                      |
| `ownsand-agent impact`          | 削除の影響を受けるサンドボックスとローカルデータの一覧を JSON 形式で表示します                      |
| `ownsand-agent image install`   | 署名済みの Linux イメージをダウンロードします。完全なイメージがすでにある場合は、そのまま保持します |
| `ownsand-agent image build`     | macOS または Windows のベースイメージをビルドします                                                 |
| `ownsand-agent reset --yes`     | すべてのローカルデータとデバイスキーを削除します                                                    |
| `ownsand-agent service print`   | 何も変更せずにサービス定義を表示します                                                              |
| `ownsand-agent service install` | サービス定義をインストールします                                                                    |
| `ownsand-agent version`         | バージョンを表示します                                                                              |

すべてのコマンドで `--state-dir <directory>` と `--no-color` を使用できます。環境変数 `NO_COLOR` でも色付き表示を無効にできます。

### enroll

ターミナルで `ownsand-agent enroll` を実行します。トークンフラグを指定しない場合、ターミナルセッションではブラウザーでの承認が開始され、入力がリダイレクトされている場合は 1 行を登録トークンとして読み取ります。信頼できるデバイスでリンクを開き、ログインして組織を選択します。デバイス名とプラットフォームを確認します。ターミナルに表示されたコードを入力し、10 分以内に承認してください。ご自身で開始したリクエストのみを承認してください。デバイスを承認できるのは、オーナーと OwnSand の[管理者](/ja/guide/ownsand/organizations#roles)だけです。リンクの有効期限が切れた場合は、コマンドを再実行してください。

ターミナルなしで SSH を使用する場合は、`--browser` を使ってリンクを出力します。自動化する場合は、**登録トークン**でワンタイムトークンを作成し、パイプでコマンドに渡すか、`--token-file` を使用します。ターミナルにトークンを貼り付けるには、`--token-stdin` を使用します。

| フラグ          | デフォルト                            | 意味                                     |
| --------------- | ------------------------------------- | ---------------------------------------- |
| `--browser`     | オフ                                  | ブラウザーでの承認を強制し、リンクを出力 |
| `--token-stdin` | オフ                                  | 標準入力から登録トークンを読み取る       |
| `--token-file`  | なし                                  | トークンを含むファイル                   |
| `--name`        | マシンのホスト名                      | OwnSand でのデバイス名                   |
| `--api-url`     | `https://ownsand-relay.api.delino.io` | コントロールプレーンのアドレス           |

他のローカルユーザーがプロセスの引数を読み取れるため、トークンを引数として渡すことはできません。登録中にネットワーク障害が発生した場合は、同じトークンを使用してコマンドを再実行してください。1 つのトークンで追加できるデバイスは 1 台です。

登録後にデバイス名を変更することはできません。

### image build

フラグの一覧は、[macOS デバイス](/ja/guide/ownsand/macos-devices#macos-base-image)と [Windows デバイス](/ja/guide/ownsand/windows-devices#windows-base-image)に記載されています。

### status

`status` はローカルファイルを読み取るため、サービスが実行されていない場合でも機能します。`Connection` 行には、接続データが記録された日時が表示されます。Linux デバイスでの出力例は次のとおりです。

```text
Enrollment: enrolled (device <device-id>, organization <organization-id>)
Control plane: https://ownsand-relay.api.delino.io
Connection: connected (as of 2026-01-15 09:30:12)
Agent: 0.4.0, runtime firecracker
Update: up to date
Capabilities: guest OSes linux; base images linux (reported 2026-01-15 09:30:10)
  kvm-access: passed (/dev/kvm is readable and writable)
  firecracker-binary: passed (Firecracker v1.17.0)
  firecracker-jail: passed (Linux capabilities for per-VM chroot, namespaces and identity are present)
  linux-base-image: passed (kernel and root file system are present)
  outbound-network: passed (CAP_NET_ADMIN, ip and nft for tap devices and nftables)
Sandboxes: 2 records
Snapshots: 1
```

各チェックについては、[トラブルシューティング](/ja/guide/ownsand/troubleshooting#device-checks)で説明しています。

## 環境変数 {#environment-variables}

`service install` を実行するときに環境変数を設定してください。このコマンドは、値が設定されている変数をすべてサービス定義にコピーします。後で変数を変更した場合は、`service install` を再実行し、サービスを再起動してください。Windows では、サービスがインストールされていると `service install` を再実行できないため、先にサービスを削除してください。

| 変数                                 | デフォルト                                                                   | 意味                                                                                                    |
| ------------------------------------ | ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| `OWNSAND_AGENT_STATE_DIR`            | [ファイル](#files)を参照                                                     | エージェントのすべてのデータを保存するディレクトリ                                                      |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                       | `debug`、`info`、`warn`、`error` のいずれか                                                             |
| `OWNSAND_AGENT_MEMORY_STATE_PAUSE`   | `false`                                                                      | [一時停止時にメモリをディスクに保存する](/ja/guide/ownsand/sandboxes#pause)ことを試みます（実験的機能） |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `PATH` 上の `firecracker`                                                    | Firecracker の実行ファイル（Linux）                                                                     |
| `OWNSAND_AGENT_LINUX_KERNEL`         | 状態ディレクトリ内の `images/linux/vmlinux`                                  | Linux イメージのカーネル                                                                                |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | 状態ディレクトリ内の `images/linux/rootfs.ext4`                              | Linux イメージのルートファイルシステム                                                                  |
| `OWNSAND_AGENT_API_URL`              | 登録時のアドレス                                                             | コントロールプレーンのアドレス                                                                          |
| `OWNSAND_AGENT_RUNTIME`              | Linux では `firecracker`、macOS では `virtualization`、Windows では `hyperv` | 仮想マシンを実行するプログラム                                                                          |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`                     | 更新用のリリース一覧                                                                                    |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | なし                                                                         | 更新用の追加の公開鍵（カンマ区切り）                                                                    |

最後の 4 つの変数は変更する必要がありません。`OWNSAND_AGENT_RUNTIME` の値 `process` は、OwnSand 自体のテスト用です。この値では隔離せずにホスト上で直接コマンドを実行するため、エージェントの開発ビルドでのみ使用できます。リリース版のエージェントは、この値が設定されていると起動しません。

## ファイル {#files}

| 内容               | Linux                                       | macOS                                                  | Windows                            |
| ------------------ | ------------------------------------------- | ------------------------------------------------------ | ---------------------------------- |
| エージェントデータ | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent`     |
| エージェントログ   | systemd ジャーナル                          | `/Library/Logs/ownsand-agent.log`                      | エージェントデータ内の `agent.log` |
| サービス           | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | サービス `ownsand-agent`           |

エージェントデータには、デバイスキー、サンドボックスのディスク、スナップショット、ベースイメージが含まれます。このデータを読み取れるのは root のみです。Windows では、`SYSTEM` と管理者のみが読み取れます。2 台のマシンで 1 つのデバイス ID を共有することはできないため、`identity.json` をバックアップして別のマシンに復元しないでください。

ログは JSON 形式です。コマンド、コマンドの出力、ファイルの内容、認証情報は含まれません。

## 終了コード

| コード | 意味                                                                             |
| ------ | -------------------------------------------------------------------------------- |
| `0`    | 成功                                                                             |
| `1`    | エラー                                                                           |
| `2`    | 無効なコマンド、フラグ、または設定                                               |
| `3`    | デバイスが登録されていません。このコードで終了した場合、サービスは再起動しません |
