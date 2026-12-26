# トラブルシューティング

表示されている状態またはメッセージを探してください。[SandRun コンソール](https://sandrun.delino.io)の**リクエスト**ページと**ランナー**ページには、失敗した処理の**終了理由**が表示されます。すべての状態と終了理由については、[キューとランナー](/ja/guide/sandrun/queue)を参照してください。

## セットアップ

| メッセージまたは問題                                                                            | 原因と対処方法                                                                                                                                    |
| ----------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)`                    | 別の種類のキーを入力しています。SandRun ではなく、OwnSand コンソールでキーを作成してください。                                                    |
| `invalid ownsand_api_key: OwnSand rejected the key`                                             | キーが正しくないか、失効しています。新しいキーを作成してください。                                                                                |
| `invalid ownsand_api_key: the key does not belong to OwnSand organization ...`                  | 組織 ID とキーが異なる組織のものです。                                                                                                            |
| `this OwnSand organization is already linked to another SandRun organization`                   | 1 つの OwnSand 組織と連携できる SandRun 組織は 1 つだけです。先にもう一方の連携を解除してください。                                               |
| **リクエストの割り当てが停止しました**                                                          | OwnSand が保存済みの API キーを拒否しました。[キーを交換してください](/ja/guide/sandrun/ownsand-link)。                                           |
| **デバイスプール**に**デバイスがありません**と表示される                                        | OwnSand 組織にデバイスがありません。[デバイスを追加してください](/ja/guide/ownsand/quickstart)。                                                  |
| `invalid state: unknown, expired, already used or created by another user or organization; ...` | GitHub のインストールリンクの作成から 10 分以上経過しているか、リンクがすでに使用されています。もう一度 **GitHub を接続**を選択してください。     |
| `the installation is on a personal account; ...`                                                | GitHub 組織にアプリをインストールしてください。                                                                                                   |
| `the installation is linked to another SandRun organization`                                    | 先にもう一方の SandRun 組織で連携を解除してください。                                                                                             |
| `invalid source.ownsand_template_id: the linked OwnSand organization has no such template`      | テンプレート ID が正しくないか、テンプレートが別の OwnSand 組織にあります。スナップショットの ID ではなく、テンプレートの ID を入力してください。 |

## リクエストがキューに入ったままになる

1. コンソールに**リクエストの割り当てが停止しました**と表示されている場合は、OwnSand API キーを交換してください。
2. **概要**ページで**デバイスプール**を確認してください。デバイスが**オンライン**であり、プロファイルに必要な空き vCPU、メモリ、ディスク容量があることが必要です。SandRun 以外で作成されたサンドボックスもリソースを消費します。
3. macOS の場合は、Mac 上の macOS サンドボックスの数を確認してください。上限は 2 つです。macOS テンプレートを使用する場合、同じ作成元のサンドボックスを実行できるのは 1 つだけで、テンプレートの作成元となったサンドボックスもカウントされます。[ランナーイメージ](/ja/guide/sandrun/images)を参照してください。
4. ランナーが**作成中**のままの場合は、OwnSand で請求状況を確認してください。クレジット残高も有効なサブスクリプションもない場合、OwnSand は新しいサンドボックスの作成を拒否します。[請求に関する問題](/ja/guide/accounts-billing/non-payment)を解決すると、リクエストの処理が再開されます。
5. 他のリクエストの優先度が高い場合は、待つか、プロファイルで優先度を変更してください。変更は新しいリクエストにのみ適用されます。

## 条件を満たすデバイスがない

アイドル状態でもプロファイルを実行できるデバイスがありません。主な原因は次のとおりです。

- プロファイルに必要な vCPU 数、メモリ容量、またはディスク容量が、どのデバイスの上限も超えています。
- OwnSand でデバイスの上限を設定していません。新しいデバイスでは、管理者が上限を設定するまでサンドボックスを実行できません。
- ゲスト OS が macOS ですが、macOS ベースイメージを備えた Apple シリコン搭載 Mac がありません。
- テンプレートの作成元のスナップショットがエクスポートされておらず、そのスナップショットがあるデバイスを組織で利用できなくなっています。
- テンプレートとデバイスのアーキテクチャが異なります。

## ランナーの起動に失敗した

SandRun は起動を 3 回試みました。コンソールには詳しい原因が表示されません。OwnSand で同じ作成元からサンドボックスを作成し、次の項目を確認してください。

1. イメージに[この種類の処理に必要なツール](/ja/guide/sandrun/images)がすべて含まれていること。
2. サンドボックスがインターネットに接続でき、`github.com` からダウンロードできること。
3. プロファイルのディスク容量がテンプレートのディスク容量以上で、ランナープログラム用の空き容量があること。
4. 開発セッションの場合、ワークスペースのパスが既存のファイルのパスと一致しないこと。
5. OwnSand テンプレートの場合、テンプレートが現在も存在すること。

## GitHub Actions

| 問題                                                                                       | 原因と対処方法                                                                                                                                                                                                                              |
| ------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| GitHub でジョブがキューに入っているが、SandRun にリクエストが表示されない                  | リポジトリにアプリがインストールされていない、`runs-on` に 1 つの SandRun ラベルと `self-hosted` 以外のラベルがある、この名前のプロファイルがない、またはインストールが**有効**になっていません。問題を修正し、ジョブを再実行してください。 |
| ランナーが**タスク待機中**になっているが、ジョブがキューに入ったままになる                 | ランナーグループがリポジトリの利用を許可していません。GitHub 組織の設定でグループを変更してください。                                                                                                                                       |
| リクエストが**期限切れ**になり、ジョブがキューに入ったままになる                           | リクエストの待ち時間が長すぎました。GitHub でジョブをキャンセルして再実行するか、プロファイルのキューの最大待機時間を延長してください。                                                                                                     |
| ジョブが停止し、GitHub にランナーとの接続が失われたと表示される                            | ランナーの終了理由を確認してください。`MAX_TTL_EXPIRED` の場合は、最大 TTL を延長してください。その他の理由の場合は、デバイスを確認してください。                                                                                           |
| ステップが `command not found` で失敗する                                                  | イメージにツールが含まれていません。[テンプレート](/ja/guide/sandrun/images)に追加するか、ジョブ内でインストールしてください。                                                                                                              |
| プロファイルを保存できない：`a previous runner profile still holds this GitHub label; ...` | 同じ名前の以前のプロファイルのランナーがまだ稼働しています。ランナーが終了するまで待ってから、もう一度お試しください。                                                                                                                      |

## CLI と開発セッション

| メッセージ                                                                         | 原因と対処方法                                                                                                                                                                                                                    |
| ---------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'delino login' or set SANDRUN_API_KEY`                         | このターミナルで変数 `SANDRUN_API_KEY` が設定されていません。                                                                                                                                                                     |
| `logto: the tenant endpoint and the application ID are required ...`               | このバージョンでは `delino login` を利用できません。API キーを使用してください。[CLI リファレンス](/ja/guide/sandrun/cli)を参照してください。                                                                                     |
| `unauthenticated: invalid personal API key`                                        | キーが正しくないか、有効期限が切れているか、失効しています。新しいキーを作成してください。                                                                                                                                        |
| `permission_denied: a personal API key is accepted only on DevSessionService RPCs` | このコマンドにはサインインが必要です。コンソールを使用してください。                                                                                                                                                              |
| `not_found: organization not found`                                                | キーが別の組織に属しているか、その組織のメンバーではなくなっています。`--org` と `SANDRUN_ORG` を確認してください。                                                                                                               |
| `this command needs an organization: ...`                                          | `delino sandrun org use <organization-id>` を実行してください。                                                                                                                                                                   |
| `no dev session profile is named "..."`                                            | `delino sandrun session profiles` に表示される名前を使用してください。他の種類の処理用のプロファイルはここには表示されません。                                                                                                    |
| `the per-user dev session limit of the organization is reached`                    | 不要なセッションを削除するか、管理者に上限の引き上げを依頼してください。                                                                                                                                                          |
| `the dev session is not RUNNING`                                                   | セッションが待機中、起動中、一時停止中、または終了済みです。`delino sandrun session get <session-id>` を実行してください。一時停止中のセッションを再開するには、`delino sandrun session resume <session-id>` を実行してください。 |
| `only the session owner can run commands and transfer files`                       | 他のメンバーのセッションは使用できません。自分のセッションを作成してください。                                                                                                                                                    |
| `the command could not start (program-not-found): ...`                             | プログラムがイメージに含まれていないか、`PATH` にありません。シェルコマンドには `sh -c` を使用してください。                                                                                                                      |
| `rate limit exceeded; retry in ... s`                                              | API キーを使用した認証の失敗回数が上限を超えました。キーを確認し、しばらく待ってからもう一度お試しください。                                                                                                                      |

## 同期とダウンロード

| メッセージ                                                                | 原因と対処方法                                                                                                                                    |
| ------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the local directory is not in a Git working tree`                        | `sync` は Git リポジトリ内でのみ使用できます。新しいディレクトリの場合は、`git init` を実行してください。ファイルをコミットする必要はありません。 |
| `sandrun: sync needs git on the local machine`                            | Git をインストールし、`PATH` に含まれていることを確認してください。                                                                               |
| `another sync is running in this dev session (the sync lock exists); ...` | もう一方の `sync` が終了するまでお待ちください。実行中のものがない場合は、`--force` を追加してください。                                          |
| `sync limit exceeded (at most 100 MiB per file and 2 GiB in total): ...`  | ファイルを `.gitignore` に追加するか、セッション内でコマンドを使ってダウンロードしてください。                                                    |
| `paths differ only in case, and the guest file system ignores case: ...`  | いずれかのファイルの名前を変更してください。macOS では両方を保存できません。                                                                      |
| ワークスペースにファイルがない                                            | Git がファイルを無視しているか、ファイルがサブモジュール内にあります。`git status --ignored` で無視されているファイルを確認できます。             |
| `the guest path ... does not exist`                                       | 相対パスの起点はワークスペースのパスです。`delino sandrun session exec <session-id> -- ls` でファイルを確認してください。                         |

## MCP サーバー

| 問題                                             | 原因と対処方法                                                                                                                                                                                      |
| ------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| エージェントが `delino` を見つけられない         | `command` にプログラムのフルパスを指定してください。                                                                                                                                                |
| ツールが `unauthenticated: not signed in` を返す | エージェントがサーバーに `SANDRUN_API_KEY` を渡していません。[設定](/ja/guide/sandrun/mcp)の `env` または `env_vars` を確認し、この変数が設定されているターミナルでエージェントを起動してください。 |
| `exec` が `missing_env` に変数名を返す           | `--pass-env` で指定した変数がサーバーの環境に設定されていません。                                                                                                                                   |
| `transfer_status` が `not_found` を返す          | サーバーが再起動したか、転送から時間が経ちすぎています。`sync` または `download` をもう一度開始してください。                                                                                       |

## サポートを受ける

問題が解決しない場合は、[GitHub の Delino リポジトリ](https://github.com/delinoio/mono/issues)で Issue を作成してください。CLI のバージョン、リクエストまたはランナーの ID、発生時刻を記載してください。ID は**ランナー**ページと `delino sandrun session get` で確認できます。キーや機密情報を含む出力は記載しないでください。
