# トラブルシューティング

表示されたメッセージまたはエラーコードを探し、原因と対処方法を確認してください。

## 最初に確認すること

1. ターミナルで `byoa status` を実行します。`byoa` が各エージェントを検出できるかどうか、各エージェントのバージョンとログイン状態が表示されます。
2. `claude` や `codex` などのエージェント自体を起動し、短いプロンプトを送信します。これが失敗する場合は、エージェントに問題があります。
3. アプリケーションでは、[プラグインのログ](/ja/guide/byoa/tauri#logs)を確認します。

ターミナルではエージェントが動作するのにアプリケーションでは動作しない場合、アプリケーションが別の `PATH` を使用している可能性があります。[エージェントの状態が「Not installed」になっている](#not-found-in-application)を参照してください。

## アプリケーションのメッセージ

### BYOA is not installed（BYOA がインストールされていません）

プラグインが `byoa` の実行ファイルを見つけられませんでした。ログに `byoa_command_not_found` イベントが記録されています。

- `command_path` を設定している場合は、パスが絶対パスであること、ファイルが存在すること、実行可能であることを確認してください。プラグインはほかの場所を検索しません。
- `tauri.conf.json` の `externalBin` にサイドカーの名前が指定されていることと、Rust コードで同じ名前を使用していることを確認してください。Windows では `.exe` を付けます。
- `command_path` を設定していない場合は、[プラグインが検索するディレクトリ](/ja/guide/byoa/tauri#search)に `byoa` をインストールしてください。

### BYOA needs an update（BYOA の更新が必要です）

`byoa` と `@delino/byoa-react` が使用するプロトコルのメジャーバージョンが異なります。`byoa`、プラグイン、npm パッケージを最新リリースに更新してください。アプリケーションに `byoa` を同梱している場合は、`command_path` が古いインストール先ではなく、同梱したファイルを指定していることを確認してください。

### BYOA stopped（BYOA が停止しました）

`byoa` が起動しなかったか、終了しました。**Check again** を選択して、もう一度起動してください。メッセージが再び表示される場合は、次の原因がないか確認してください。

- **許可されたディレクトリが存在しない。** この場合、`byoa serve` は `permitted directory: the directory does not exist` と表示してすぐに終了します。ディレクトリを作成するか、存在するディレクトリだけを許可してください。
- **許可されたディレクトリのパスが絶対パスではない。** `permitted directory: the path is not absolute` というメッセージが表示されます。
- **許可されたディレクトリのパスへのアクセスが Windows に拒否される。** 0.2.6 より後のバージョンの `byoa` は、Windows が報告する最終パスを確認します。ネットワーク共有では、Windows アカウントに UNC パスの親フォルダーの一覧表示と読み取りの権限が必要になる場合があります。`permitted directory: Windows denied access while resolving the final directory path` というメッセージが表示されます。この権限を得られない場合は、そのディレクトリ自体を共有し、その共有を使ってください。
- **権限が不足している。** ウィンドウのケイパビリティに `byoa:default` を追加してください。ケイパビリティでウィンドウのラベルを確認してください。
- **プラグインが登録されていない。** ビルダーに `tauri_plugin_byoa::init` を追加してください。
- **実行ファイルが別のプラットフォーム用である。** [ターゲット用のファイル](/ja/guide/byoa/distribution#files)を確認してください。

ログには `byoa` のメッセージが記録されています。ターミナルで同じコマンドを実行することもできます：`byoa serve --stdio --allow-dir <directory>`。

### エージェントの状態が「Not installed」になっている {#not-found-in-application}

プログラムが [`byoa` の検索対象](/ja/guide/byoa/agents#search)にありません。macOS のデスクトップアプリケーションは、シェルの `PATH` を引き継ぎません。

- ターミナルで `command -v codex` を実行します。プログラム名は使用するエージェントのものに置き換えてください。ディレクトリが検索対象の一覧にない場合は、公式インストーラーでエージェントをインストールするか、`agent_path` でパスを設定してください。
- `agent_path` または `--agent-path` で設定するパスは絶対パスでなければなりません。パスが間違っている場合、`byoa` は「not installed」と表示し、ほかの場所を検索しません。

### Version ... is too old（バージョンが古すぎます）

[エージェントの更新コマンド](/ja/guide/byoa/agents#install)を実行し、**Check again** を選択してください。エージェントが 2 か所にインストールされている場合、`byoa` は `PATH` で最初に見つかったものを使用します。そちらを更新するか、`agent_path` でもう一方を指定してください。

### ログインしたのに「Not logged in」と表示される

- **Check again** を選択してください。一覧は自動では更新されません。
- 同じインストール先のエージェントに、同じ OS ユーザーアカウントでログインしたことを確認してください。
- シェルで設定した環境変数（API キーや別の設定ディレクトリなど）は、デスクトップから起動したアプリケーションでは使用できません。

### The login state is unknown（ログイン状態が不明）

エージェントがログイン状態の問い合わせに時間内に応答しなかったか、`byoa` が読み取れない応答を返しました。エージェント自体を起動し、初期設定を完了してください。その後、**Check again** を選択します。

### 「Open login page」を選択しても何も起こらない

Tauri ウィンドウでは `window.open` は機能しません。`ByoaProvider` に `openUrl` を渡し（例：`@tauri-apps/plugin-opener` の関数）、`opener:default` 権限を追加してください。BYOA が開くのは `https` のページだけです。

### コンポーネントにスタイルが適用されない

`@delino/byoa-react/styles.css` をインポートしてください。`Agent`、`Login`、`Setup`、`Run` のスタイルなしコンポーネントには、スタイルが設定されていません。

## エラーコード {#error-codes}

TypeScript では、コードは列挙型 `ErrorCode` の値です。プロトコルでは、コードに接頭辞 `ERROR_CODE_` が付きます。

| コード                     | 原因                                                                                                                                                                                                                                                               | 対処方法                                                                                                                                                           |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `INTERNAL`                 | BYOA の不具合です。                                                                                                                                                                                                                                                | ログを添えて[報告してください](https://github.com/delinoio/mono/issues/new)。                                                                                      |
| `INVALID_REQUEST`          | フィールドの値が無効です。プロンプトが空、ディレクトリが存在しない、パスが相対パス、モデルが不明、セッションですでに別の実行が進行中などが考えられます。プロトコルでは、行の形式が不正な場合も該当します。                                                         | プロンプト、ディレクトリ、モデルを確認してください。進行中の実行が終了するまで待ってください。                                                                     |
| `UNSUPPORTED_REQUEST`      | このバージョンの `byoa` はリクエストを認識できません。                                                                                                                                                                                                             | `byoa` を更新してください。                                                                                                                                        |
| `UNSUPPORTED_PROTOCOL`     | このバージョンの `byoa` はプロトコルのメジャーバージョンをサポートしていません。                                                                                                                                                                                   | 互換性のあるバージョンの `byoa` とクライアントを使用してください。                                                                                                 |
| `UNSUPPORTED_FEATURE`      | エージェントがこのログイン方法またはログアウトに対応していないか、このバージョンの `byoa` がエージェントを認識できません。                                                                                                                                         | `loginMethods` に含まれる方法を使用してください。Claude Code と OpenCode には、それぞれのコマンドでログインしてください。                                          |
| `NOT_FOUND`                | セッション、実行、権限リクエスト、または選択肢が存在しません。                                                                                                                                                                                                     | セッションの場合は、初回実行時のエージェントとディレクトリを使用するか、新しいセッションを開始してください。すでに終了した権限リクエストの場合は無視してください。 |
| `LOGIN_IN_PROGRESS`        | この接続で、同じエージェントのログインまたはログアウトが進行中です。                                                                                                                                                                                               | 完了するか、キャンセルしてください。                                                                                                                               |
| `CANCELLED`                | ユーザーまたはアプリケーションがリクエストをキャンセルしました。                                                                                                                                                                                                   | 対処は不要です。                                                                                                                                                   |
| `AGENT_NOT_INSTALLED`      | `byoa` がプログラムを見つけられませんでした。                                                                                                                                                                                                                      | [エージェントをインストールしてください](/ja/guide/byoa/agents#install)。                                                                                          |
| `AGENT_INCOMPATIBLE`       | プログラムが最低バージョンより古いか、`byoa` が権限の確認を求めるように設定できないバージョンの OpenCode です。                                                                                                                                                    | エージェントを更新してください。OpenCode の新しいメジャーバージョンを使用している場合は、`byoa` を更新してください。                                               |
| `LOGIN_REQUIRED`           | エージェントにログインしていないか、ログインの有効期限が切れています。                                                                                                                                                                                             | もう一度ログインしてください。                                                                                                                                     |
| `LOGIN_FAILED`             | ベンダーがログインを拒否したか、ユーザーが時間内にログインを完了しませんでした。                                                                                                                                                                                   | もう一度試してください。再び失敗する場合は、エージェント自体でログインし、表示されるメッセージを確認してください。                                                 |
| `USAGE_LIMIT_REACHED`      | プランまたは API アカウントの利用枠を使い切りました。                                                                                                                                                                                                              | `retryTime` が設定されている場合はその時刻まで待つか、別のエージェントを使用してください。                                                                         |
| `DIRECTORY_NOT_ALLOWED`    | ポリシーで作業ディレクトリが許可されていません。シンボリックリンクが別のディレクトリを指している可能性があります。0.2.6 より後のバージョンの `byoa` では、許可されたディレクトリの外にある、存在しないディレクトリやファイルを指定した場合もこのコードになります。 | `allow_directory` でディレクトリを許可し、新しい接続を開いてください。                                                                                             |
| `AUTO_APPROVE_NOT_ALLOWED` | ポリシーで自動承認が許可されていません。                                                                                                                                                                                                                           | 自動承認を使用せずに実行を開始するか、`allow_auto_approve()` を呼び出してください。                                                                                |
| `AGENT_FAILED`             | エージェントのプロセスが失敗したか、終了したか、`byoa` が読み取れないデータを送信しました。                                                                                                                                                                        | [エージェントの実行に失敗した](#agent-failed)を参照してください。                                                                                                  |

コードのない `ByoaError` は、応答が返る前に `byoa` との接続が終了したことを意味します。

## エージェントの実行に失敗した {#agent-failed}

エージェントのエラー出力にはプロンプトやパスが含まれる可能性があるため、`byoa` はこの出力を破棄します。`byoa` のメッセージには、失敗したステップだけが示されます。

| メッセージ                                                                                                           | 原因                                                                                                                                  |
| -------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| `<program> did not start`                                                                                            | OS がプログラムを起動できませんでした。実行権限を確認し、npm でインストールした場合は `node` が使用可能であることも確認してください。 |
| `the agent did not answer <step> in time`                                                                            | プログラムは起動しましたが、初期設定の完了を待っているなどの理由で応答しませんでした。                                                |
| `the agent rejected <step> with error <number>`                                                                      | エージェントがエラーを返しました。Grok、Antigravity、OpenCode は、利用上限に達した場合もこの方法で通知します。                        |
| `the agent process ended during <step>`                                                                              | クラッシュや更新などにより、プログラムが停止しました。                                                                                |
| `claude ended without a result`                                                                                      | Claude Code がターンの終了前に停止しました。設定ファイルに誤りがある可能性があります。                                                |
| `codex could not complete the turn`、`claude could not complete the turn`                                            | ネットワークの問題などにより、モデルへのリクエストが失敗しました。                                                                    |
| `the agent ended the turn before it was complete`                                                                    | エージェントが結果を返さずにターンを終了しました。                                                                                    |
| `OPENCODE_CONFIG_CONTENT is not a valid JSON configuration`, `OPENCODE_PERMISSION is not a valid JSON configuration` | この環境変数を修正または削除してください。                                                                                            |

原因を特定するには、同じディレクトリで同じプロンプトを使ってエージェント自体を実行してください。

BYOA は自動で再実行しません。エージェントが一部のファイルを変更した可能性があるため、再実行する前にファイルを確認してください。

## コマンドのメッセージ

| メッセージ                                                                                | 対処方法                                                                                                                                 |
| ----------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| `Claude Code has its own login; run: claude auth login`                                   | メッセージに表示されたコマンドを実行してください。OpenCode でも同様のメッセージが表示されます。                                          |
| `unknown agent "<name>"`                                                                  | `codex`、`claude-code`、`grok`、`antigravity`、`opencode` のいずれかを使用してください。                                                 |
| `must be <agent>=<path> with a known agent`                                               | `--agent-path` の値を修正してください。例：`claude-code=/usr/local/bin/claude`。                                                         |
| `agy does not support this login method`                                                  | `--device-code` を付けずに `byoa login antigravity` を実行してください。                                                                 |
| `log out with the claude command`                                                         | `claude auth logout` を実行してください。                                                                                                |
| `opencode does not support a logout`                                                      | `opencode auth logout` を実行してください。                                                                                              |
| `Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.`        | ターミナルでプロンプトを引数として `byoa` を実行するか、[自動承認](/ja/guide/byoa/runs#automatic-approval)に関する警告を読んでください。 |
| `the agent asks for permission and gives no option to reject it, so byoa stopped the run` | 確認に応答できるよう、ターミナルで `byoa` を実行してください。                                                                           |
| `serve needs --stdio and takes no argument`                                               | `byoa serve --stdio` を実行してください。                                                                                                |

## ビルドに失敗する

- **Cargo が `tauri` のバージョンを選択できない。** プラグインには `tauri` のバージョン `3.0.0-alpha.7` が必須です。`Cargo.toml` にこのバージョンを指定してください。Tauri 2 では動作しません。
- **npm が `@tauri-apps/api` の競合を報告する。** `@tauri-apps/api@3.0.0-alpha.4` をインストールしてください。`latest` は Tauri 2 用です。
- **ビルド時に `binaries/` 内のリソースパスが存在しないと報告される。** ビルド対象のターゲット用の `byoa` ファイルを入手してください。ファイル名の末尾にはターゲットを付ける必要があります。
- **Rust がサポート対象外のエディションまたはバージョンを報告する。** Rust を 1.95 以降に更新してください。
- **TypeScript が `@delino/byoa-react` を見つけられない。** `moduleResolution` を `bundler` または `nodenext` に設定してください。

## サポートを受ける

[GitHub で Issue を作成してください](https://github.com/delinoio/mono/issues/new)。`byoa version` の出力、エージェント名とそのバージョン、OS、エラーコード、ログを記載してください。アカウント名や非公開のデータは削除してください。
