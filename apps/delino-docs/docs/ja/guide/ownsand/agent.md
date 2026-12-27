# デバイスエージェント

このページでは、`ownsand-agent` のコマンド、設定、ファイル、終了コードについて説明します。コマンドは、Linux と macOS では root として、Windows では管理者権限のプロンプトで実行してください。

## コマンド

| コマンド                        | 用途                                                                                        |
| ------------------------------- | ------------------------------------------------------------------------------------------- |
| `ownsand-agent enroll`          | ワンタイム登録トークンを使ってデバイスを組織に追加する                                      |
| `ownsand-agent run`             | エージェントを実行する。サービスはこのコマンドを使用する                                    |
| `ownsand-agent status`          | 登録、接続、チェック、サンドボックス、スナップショット、更新の状況を表示する                |
| `ownsand-agent impact`          | 削除の影響を受けるサンドボックスとローカルデータを JSON で一覧表示する                      |
| `ownsand-agent image install`   | 署名済みの Linux イメージをダウンロードする（完全なイメージがすでにある場合はそのまま使う） |
| `ownsand-agent image build`     | macOS または Windows のベースイメージをビルドする                                           |
| `ownsand-agent reset --yes`     | すべてのローカルデータとデバイスキーを削除する                                              |
| `ownsand-agent service print`   | サービス定義を表示する。変更は行わない                                                      |
| `ownsand-agent service install` | サービス定義をインストールする                                                              |
| `ownsand-agent service migrate` | Windows のみ：旧バージョンのエージェントのサービスを現在の形式に移行する                    |
| `ownsand-agent version`         | バージョンを表示する                                                                        |

すべてのコマンドで `--state-dir <directory>` と `--no-color` を使用できます。環境変数 `NO_COLOR` でも色付き表示を無効にできます。

### enroll

| フラグ         | デフォルト                            | 意味                           |
| -------------- | ------------------------------------- | ------------------------------ |
| `--token-file` | 標準入力から 1 行を読み取る           | トークンを含むファイル         |
| `--name`       | マシンのホスト名                      | OwnSand でのデバイス名         |
| `--api-url`    | `https://ownsand-relay.api.delino.io` | コントロールプレーンのアドレス |

他のローカルユーザーがプロセスの引数を読み取れるため、トークンを引数として指定することはできません。登録中にネットワーク障害が発生した場合は、同じトークンを使ってコマンドを再実行してください。1 つのトークンで追加できるデバイスは 1 台です。

登録後にデバイス名は変更できません。

### image build

フラグについては、[macOS デバイス](/ja/guide/ownsand/macos-devices#macos-base-image)と [Windows デバイス](/ja/guide/ownsand/windows-devices#windows-base-image)を参照してください。

### status

`status` はローカルファイルを読み取るため、サービスが実行されていないときでも使用できます。`Connection` 行には、データが記録された日時が表示されます。Linux デバイスでの出力例は次のとおりです。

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

`service install` を実行するときに環境変数を設定してください。このコマンドは、値が設定されている環境変数をサービス定義にコピーします。後から値を変更した場合は、`service install` を再実行し、サービスを再起動してください。Windows では、サービスがインストールされていると `service install` を再実行できないため、先にサービスを削除してください。

| 環境変数                             | デフォルト                                                                   | 意味                                             |
| ------------------------------------ | ---------------------------------------------------------------------------- | ------------------------------------------------ |
| `OWNSAND_AGENT_STATE_DIR`            | [ファイル](#files)を参照                                                     | すべてのエージェントデータを保存するディレクトリ |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                       | `debug`、`info`、`warn`、`error` のいずれか      |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `PATH` 上の `firecracker`                                                    | Firecracker の実行ファイル（Linux）              |
| `OWNSAND_AGENT_LINUX_KERNEL`         | 状態ディレクトリ内の `images/linux/vmlinux`                                  | Linux イメージのカーネル                         |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | 状態ディレクトリ内の `images/linux/rootfs.ext4`                              | Linux イメージのルートファイルシステム           |
| `OWNSAND_AGENT_API_URL`              | 登録時のアドレス                                                             | コントロールプレーンのアドレス                   |
| `OWNSAND_AGENT_RUNTIME`              | Linux では `firecracker`、macOS では `virtualization`、Windows では `hyperv` | 仮想マシンを実行するプログラム                   |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`                     | 更新用のリリース一覧                             |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | なし                                                                         | 更新用の追加の公開鍵（カンマ区切り）             |

最後の 4 つの環境変数を変更する必要はありません。`OWNSAND_AGENT_RUNTIME` の値 `process` は、OwnSand 自体のテスト用です。

**警告：** 実際のデバイスでは、ランタイム `process` を絶対に使用しないでください。隔離されずに、コマンドがホスト上で直接実行されます。

## ファイル {#files}

| 内容               | Linux                                       | macOS                                                  | Windows                            |
| ------------------ | ------------------------------------------- | ------------------------------------------------------ | ---------------------------------- |
| エージェントデータ | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent`     |
| エージェントログ   | systemd ジャーナル                          | `/Library/Logs/ownsand-agent.log`                      | エージェントデータ内の `agent.log` |
| サービス           | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | サービス `ownsand-agent`           |

エージェントデータには、デバイスキー、サンドボックスのディスク、スナップショット、ベースイメージが含まれます。読み取りができるのは root のみで、Windows では `SYSTEM` と管理者のみです。2 台のマシンで 1 つのデバイス ID を共有することはできないため、`identity.json` をバックアップして別のマシンに復元しないでください。

ログは JSON 形式です。コマンド、コマンド出力、ファイルの内容、認証情報は含まれません。

## 終了コード

| コード | 意味                                                               |
| ------ | ------------------------------------------------------------------ |
| `0`    | 成功                                                               |
| `1`    | エラー                                                             |
| `2`    | コマンド、フラグ、または設定が正しくない                           |
| `3`    | デバイスが未登録。このコードで終了した場合、サービスは再起動しない |
