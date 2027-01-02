# トラブルシューティング

該当するメッセージまたは症状を探し、対処方法に従ってください。まず、次のコマンドを実行します。

- デバイス上：root または管理者として `ownsand-agent status` を実行します。次に、[エージェントのログ](/ja/guide/ownsand/agent#files)を確認します。
- 手元のコンピューター上：`--verbose` を付けて CLI コマンドを再実行します。

## 登録 {#enrollment}

| メッセージ                                                          | 原因と対処方法                                                                                                                                                                               |
| ------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid enrollment token`                                          | トークンが正しくないか、有効期限切れ、失効済み、または使用済みです。新しいトークンを作成してください                                                                                         |
| `the enrollment token is empty`                                     | トークンを入力せずに Enter キーを押したか、トークンファイルが空です                                                                                                                          |
| `enrollment link expired or closed. Run ownsand-agent enroll again` | 10 分以内にリンクが承認されなかったか、リンクが使用できなくなりました。コマンドを再実行し、新しいリンクを承認してください                                                                    |
| `this device is already enrolled; run ... reset first`              | マシンはすでに組織に所属しています。その組織からマシンを削除し、[デバイスをリセット](/ja/guide/ownsand/manage-devices#reset)してください                                                     |
| `billing account required` または `billing blocked`                 | 現在、この組織にはデバイスを追加できません。[請求](#billing)を参照してください                                                                                                               |
| `enrollment timed out`、`connection refused` または `no such host`  | デバイスから TCP ポート 443 で `ownsand-relay.api.delino.io` に接続できません。[ファイアウォール](/ja/guide/ownsand/networking#firewall)を確認し、同じトークンでコマンドを再実行してください |
| 状態ディレクトリに対する `permission denied`                        | root または管理者としてコマンドを実行してください                                                                                                                                            |

## デバイスがオフライン {#offline}

1. サービスが実行中であることを確認します。[Linux](/ja/guide/ownsand/linux-devices#service)、[macOS](/ja/guide/ownsand/macos-devices#service)、[Windows](/ja/guide/ownsand/windows-devices#service) の各 OS に対応するコマンドを使用してください。
2. ログの末尾を確認します。

| ログメッセージまたは症状                                | 原因と対処方法                                                                                                                                                         |
| ------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is not enrolled`                            | 登録情報がないか、デバイスが削除されています。サービスは終了コード 3 で停止します。デバイスを登録し、サービスを開始してください                                        |
| `open state directory failed`                           | エージェントがデータディレクトリを使用できません。ディレクトリが利用可能なディスク上にあり、root または管理者だけが所有していることを確認してください                  |
| `sandbox runtime unavailable`                           | メッセージの `error` フィールドを確認してください。`OWNSAND_AGENT_RUNTIME` を設定している場合は、設定を削除してサービスを再インストールしてください                    |
| `invalid OWNSAND_AGENT_LOG_LEVEL`                       | `debug`、`info`、`warn`、`error` のいずれかを使用し、サービスを再インストールしてください                                                                              |
| 接続エラーが繰り返し発生する                            | ファイアウォールが TCP ポート 443 をブロックしているか、プロキシがエンドツーエンドの HTTP/2 に対応していません                                                         |
| デバイスの接続と切断が繰り返される                      | ディスクをコピーした場合などに、2 台のマシンが同じ識別情報を持つことがあります。一方のマシンを[リセット](/ja/guide/ownsand/manage-devices#reset)し、再登録してください |
| デバイスがスリープ状態になるノート PC または Mac である | スリープを無効にしてください                                                                                                                                           |

## デバイスのチェック {#device-checks}

`ownsand-agent status` には、デバイスのチェック項目が一覧表示されます。`failed` の項目があると、そのデバイスで実行できるサンドボックスが制限されます。

| チェック項目                 | デバイス | 対処方法                                                                                                                                                                                                    |
| ---------------------------- | -------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `kvm-access`                 | Linux    | `/dev/kvm` が存在しないか、アクセスできません。ファームウェアで仮想化を有効にするか、クラウドの場合はネストされた仮想化を有効にしてください。KVM カーネルモジュールが読み込まれていることを確認してください |
| `firecracker-binary`         | Linux    | `/usr/local/bin` など、サービスの `PATH` に含まれるディレクトリに Firecracker `v1.17.0` をインストールしてください                                                                                          |
| `firecracker-jail`           | Linux    | エージェントが Firecracker を隔離できません。[付属のサービス定義](/ja/guide/ownsand/linux-devices#service)のように、すべてのケーパビリティを持つ root としてサービスを実行してください                      |
| `outbound-network`           | Linux    | 詳細に記載されているプログラム（`ip` または `nft`）をインストールし、root としてサービスを実行してください。ネットワークモードが `none` のサンドボックスは引き続き動作します                                |
| `linux-base-image`           | すべて   | `ownsand-agent image install` を実行するか、自分で用意した `vmlinux` と `rootfs.ext4` を[イメージディレクトリ](/ja/guide/ownsand/base-images#linux-image)にコピーしてください                               |
| `virtualization-framework`   | macOS    | Mac が仮想マシンを起動できません。Mac 自体が仮想マシンである場合などに発生します                                                                                                                            |
| `virtualization-entitlement` | macOS    | エージェントの署名がないか、変更されています。リリースに含まれる元のファイルを再インストールしてください                                                                                                    |
| `macos-base-image`           | macOS    | macOS サンドボックスにのみ必要です。[イメージをビルド](/ja/guide/ownsand/macos-devices#macos-base-image)してください                                                                                        |
| `hyper-v`                    | Windows  | Hyper-V を有効にし、コンピューターを再起動してください。エージェントをサービスとして実行するか、管理者権限のコマンドプロンプトで実行してください                                                            |
| `windows-base-image`         | Windows  | Windows サンドボックスにのみ必要です。[イメージをビルド](/ja/guide/ownsand/windows-devices#windows-base-image)してください                                                                                  |

ステータスに `Capabilities: unknown` と表示される場合、実行中のエージェントはまだ接続していません。

## サンドボックスを実行できるデバイスがない {#placement-errors}

メッセージは `no device can run the sandbox:` で始まり、末尾に理由が表示されます。デバイスが複数ある場合でも、表示される理由は 1 つだけです。

次の理由にはコード `failed_precondition` が付いています。リクエストまたはデバイスを変更してください。

| 理由                                                                                                                                                                | 対処方法                                                                                                                               |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| `no enrolled device`                                                                                                                                                | デバイスを追加してください                                                                                                             |
| `the request has more vCPUs than the device vCPU limit`、`the request needs more memory than the device limit`、`the request needs more disk than the device limit` | リクエストするリソース量を減らすか、[上限](/ja/guide/ownsand/manage-devices#limits)を引き上げてください。新しいデバイスの上限は 0 です |
| `the device has not built the base image`                                                                                                                           | デバイスにベースイメージをインストールしてください                                                                                     |
| `the device does not support the guest OS`, `the device does not support macOS guests`                                                                              | [対応デバイスの一覧](/ja/guide/ownsand)にあるデバイスを使用するか、失敗したチェック項目の問題を修正してください                        |
| `the request needs more disk than a Hyper-V Linux guest supports`, `the request needs more disk than a Hyper-V Windows guest supports`                              | より小さいディスクを指定してください。Windows デバイスでは、Linux サンドボックスのディスクは最大 2040 GiB です                         |
| `the device cannot provide outbound networking`                                                                                                                     | `outbound-network` チェックの問題を修正するか、`--network none` を使用してください                                                     |
| `Windows guests require NONE networking`                                                                                                                            | `--network none` を使用してください                                                                                                    |
| `macOS guests need an Apple silicon Mac`                                                                                                                            | Mac デバイスを使用してください                                                                                                         |
| `host OS does not match`、`architecture does not match`                                                                                                             | `--os` または `--arch` を変更してください                                                                                              |
| `the snapshot is not on this device and is not exported`                                                                                                            | スナップショットをエクスポートするか、`--device` を指定しないでください                                                                |
| `the snapshot needs a device with the same OS and architecture`                                                                                                     | 元のデバイスと同じ OS とアーキテクチャのデバイスを使用してください                                                                     |
| `the device does not support the snapshot's macOS hardware model`                                                                                                   | 元の Mac を使用するか、もう一方の Mac でスナップショットを作成してください                                                             |
| `the device lacks the virtualization entitlement`                                                                                                                   | macOS 用の元のエージェントを再インストールしてください                                                                                 |

次の理由にはコード `unavailable` が付いています。しばらくしてから再試行してください。

| 理由                                                                                                                                 | 対処方法                                                                                                                                                                                                            |
| ------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is offline`                                                                                                              | [デバイスがオフライン](#offline)を参照してください                                                                                                                                                                  |
| `the device paused new work`                                                                                                         | デバイス上で新しい作業の受け入れがローカルに一時停止されています（たとえば、Lino のようなローカルデスクトップアプリによる一時停止）。サンドボックスを再び受け入れる準備ができたら、そのデバイス上で再開してください |
| `running sandboxes hold the vCPU capacity`、`running sandboxes hold the memory capacity`、`running sandboxes hold the disk capacity` | しばらく待つか、サンドボックスを削除してください。一時停止中のサンドボックスもリソースを消費します                                                                                                                  |
| `the device does not have enough free disk space`                                                                                    | スナップショットを削除するか、デバイスのディスクに空き容量を確保してください                                                                                                                                        |
| `the host has insufficient available memory`                                                                                         | コンピューターの空きメモリが、サンドボックスに必要な量より少なくなっています。デバイス上のプログラムを終了するか、要求するメモリを減らしてください                                                                  |
| `the device already runs two macOS guests`                                                                                           | しばらく待つか、macOS サンドボックスを削除してください                                                                                                                                                              |
| `a running sandbox uses the macOS machine identifier of the snapshot`                                                                | 同じ元の環境から作成された macOS サンドボックスは、一度に 1 つしか実行できません。しばらく待つか、もう一方のサンドボックスを削除してください                                                                        |
| `the device has not reported its capabilities`                                                                                       | エージェントが接続したばかりです。1 分後に再試行してください                                                                                                                                                        |
| `the device is draining for an agent update`、`the device is installing an agent update`、`the device runs a revoked agent version`  | 現在のサンドボックスが終了し、[更新](/ja/guide/ownsand/manage-devices#updates)がインストールされるまで待ってください                                                                                                |

エラー `device not found` は、`--device` で指定したデバイスがこの組織に存在しないことを意味します。

## サンドボックスが「作成に失敗」で終了する {#create-failed}

OwnSand は、原因をコンソールや CLI に送信しません。エージェントのログで `sandbox create failed` とサンドボックスの ID を検索してください。Linux デバイスでは、次のコマンドを使用します。

```sh
sudo journalctl -u ownsand-agent | grep 'sandbox create failed' | tail
```

よくある原因：

- **ディスクが小さすぎる。** ログに `the Linux base image needs at least` または `the snapshot disk needs at least` と、必要なサイズが記録されます。ディスクサイズを大きくしてください。macOS または Windows サンドボックスの場合は、ディスクサイズとイメージサイズを比較してください。
- **ゲストが応答しない。** サンドボックスがしばらく作成中のままになり、その後失敗します。独自の Linux イメージを使用している場合は、`/sbin/init` がゲストヘルパーであること、ヘルパーがデバイスのアーキテクチャに対応した静的リンクの実行ファイルであること、イメージにパーティションテーブルがないことを確認してください。
- **jail を構成できない。** Linux で、状態ディレクトリが `noexec` または `nodev` でマウントされたファイルシステムにあるか、Firecracker が静的実行ファイルではありません。[Firecracker の jail](/ja/guide/ownsand/linux-devices#jail) を参照してください。
- **ネットワークを起動できない。** Linux では、デバイスのインターフェースが `172.30.0.0/16` の範囲内のアドレスを使用しているか、`nft` がエラーを報告しています。`--network none` でテストしてください。
- **デバイスのディスクに空き容量がないか、上限が変更された。** ディスクの空き容量とデバイスの上限を確認してください。
- **エクスポートされたスナップショットのダウンロードに失敗した。** デバイスから `*.r2.cloudflarestorage.com` に接続できることを確認してください。

## サンドボックスが予期せず終了する {#ended}

| 理由                        | 原因と対処方法                                                                                                                                                      |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **アイドル TTL の期限切れ** | コマンドの実行もファイルのコピーもありませんでした。バックグラウンドプロセスは対象外です。アイドル TTL を長くするか、コマンドを実行し続けてください                 |
| **最大 TTL の期限切れ**     | サンドボックスの存続時間が上限に達しました。一時停止中の時間も含まれます                                                                                            |
| **デバイス上で消失**        | エージェントまたはデバイスが再起動したか、OS のアップデートによってコンピューターが再起動したか、サンドボックス内のシステムがクラッシュまたはシャットダウンしました |
| **デバイスの登録解除**      | 管理者がデバイスを削除しました                                                                                                                                      |

## コマンドとファイル {#operations}

| メッセージ                                                                                                    | 原因と対処方法                                                                                                                                                        |
| ------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the command could not start (program-not-found)`                                                             | プログラムがサンドボックス内に存在しないか、`PATH` に含まれていません。小さい Linux イメージには BusyBox しか含まれていません                                         |
| `program interpreter is not available`                                                                        | プログラムに必要な共有ライブラリまたはインタープリターがイメージに含まれていません。[大容量のイメージ](/ja/guide/ownsand/larger-linux-image)を使用してください        |
| `the command could not start (permission-denied)`                                                             | ファイルに実行権限がありません。`file write --mode 0755` でモードを設定してください                                                                                   |
| `sandbox is not in a state that allows this request`                                                          | サンドボックスが一時停止中または終了処理中です。一時停止中の場合は再開してください                                                                                    |
| `Sandbox <id> is paused; waiting until it resumes. ...`                                                       | `sandbox exec` が一時停止中のサンドボックスを待機しています。サンドボックスを再開するか、Ctrl+C を押してください                                                      |
| `operation expired, or the caller's clock may be behind`、`operation ID is more than 5 minutes in the future` | 手元のコンピューターとデバイスの時刻がずれています。手元のコンピューターの時刻に許容されるずれは、遅れが最大 15 分、進みが最大 5 分です。両方の時刻を修正してください |
| `write: parent directory does not exist`                                                                      | 先にコマンドでディレクトリを作成してください                                                                                                                          |
| `write: target is a directory`                                                                                | ディレクトリではなく、ファイルのフルパスを指定してください                                                                                                            |
| `read: path is not a regular file`                                                                            | `tar` でディレクトリをアーカイブにまとめ、そのアーカイブを読み取ってください                                                                                          |
| `no space left on the guest disk`                                                                             | ファイルを削除するか、より大きなディスクでサンドボックスを作成してください。読み取りにもコピー用の空き容量が必要です                                                  |
| `warning: output was lost`                                                                                    | コマンドの出力量が接続の転送能力を超えました。出力をファイルに書き込んでください                                                                                      |
| `data path: ...` と終了ステータス 255                                                                         | 接続に失敗しました。コマンドを再実行する前に、サンドボックス内ですでに実行されたかどうかを確認してください                                                            |
| 各コマンドの開始までに約 10 秒かかる                                                                          | 直接接続が失敗してからリレーが使用されます。UDP を許可するか、`OWNSAND_TRANSPORT=relay` を設定してください                                                            |

## 一時停止、再開、スナップショット、テンプレート {#snapshots}

| メッセージ                                                                                               | 原因と対処方法                                                                                               |
| -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| `the agent did not confirm the sandbox command`、`the agent did not confirm the requested sandbox state` | デバイスが 60 秒以内に応答しませんでした。サンドボックスの状態を確認し、再試行してください                   |
| `the sandbox's device is offline`、`the sandbox's device has no live agent channel`                      | [デバイスがオフライン](#offline)を参照してください                                                           |
| `PauseSandbox is not allowed in state ...` などのメッセージ                                              | サンドボックスが実行中でも一時停止中でもありません                                                           |
| `only a ready snapshot can be exported`、`only a ready snapshot can back a template`                     | スナップショットの準備が完了するまで待ってください。失敗した場合は、新しいスナップショットを作成してください |
| `a template references the snapshot`                                                                     | 先にテンプレートを削除してください                                                                           |
| `a template with this name already exists`                                                               | 別の名前を使用してください                                                                                   |
| `no device that holds the snapshot has a live agent channel`                                             | スナップショットを保持しているデバイスがオフラインです                                                       |
| `invalid resources.disk_gib: must be at least the snapshot's disk size`                                  | より大きなディスクをリクエストしてください                                                                   |

## アクセス {#access}

| メッセージ                                                 | 原因と対処方法                                                                                                                     |
| ---------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'delino login' or set OWNSAND_API_KEY` | [`OWNSAND_API_KEY`](/ja/guide/ownsand/cli#sign-in) を設定してください                                                              |
| `this command needs an organization`                       | `OWNSAND_ORG` を設定するか、`--org` を使用してください                                                                             |
| `invalid organization_id: must be a canonical UUID v7`     | **設定**から組織 ID をコピーしてください。組織名は使用できません                                                                   |
| `unauthenticated: invalid API key`                         | キーが正しくないか、無効になっています。個人用キーは、所有者が組織を離れると OwnSand が無効にします                                |
| `not_found: organization not found`                        | キーが所属する組織と `OWNSAND_ORG` で指定した組織が異なります。または、個人用キーの所有者に OwnSand のアクセス権がなくなっています |
| `permission_denied: API keys cannot perform this action`   | このコマンドにはログインしたユーザーが必要です。コンソールを使用してください                                                       |
| `rate limit exceeded`                                      | 不正なリクエストが多すぎるか、リクエストの頻度が高すぎます。しばらく待ってからキーを確認してください                               |

## 請求 {#billing}

| メッセージ                 | 原因                                                                                                                    | 影響                                                                                                                                                                             |
| -------------------------- | ----------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `billing account required` | 請求先アカウントがリンクされていません                                                                                  | サンドボックスの作成と再開、ウォームプールの作成とターゲット数の増加、スナップショット、テンプレート、トークンの作成、スナップショットのエクスポート、デバイスの追加ができません |
| `billing blocked`          | サブスクリプションが有効でないか、残高が 0 以下です                                                                     | 上記と同じです                                                                                                                                                                   |
| `billing suspended`        | 上記のいずれかの状態が 3 日間続きました。または、前回の解除から 30 日未満で請求先アカウントのリンクが再び解除されました | 上記に加えて、OwnSand は実行中のサンドボックスを一時停止し、コマンドとファイル操作を拒否します                                                                                   |

[Delino Accounts](https://accounts.delino.io) で組織をリンクするか、サブスクリプションを更新してクレジットをチャージしてください。 約 1 分後に変更が OwnSand に反映されます。その後、OwnSand が一時停止したサンドボックスのうち、最大 TTL に達していないものが再開されます。読み取りと削除は常に可能です。請求の問題が解決するまで、拒否されたリクエストを再試行しないでください。

`delino ownsand billing status` で現在の状態を確認できます。

## サポートを受ける

問題を解決できない場合は、[GitHub リポジトリ](https://github.com/delinoio/mono/issues)で Issue を作成してください。エージェントと OS のバージョン、メッセージ、サンドボックスまたはデバイスの ID を記載してください。API キーや登録トークンは記載しないでください。
