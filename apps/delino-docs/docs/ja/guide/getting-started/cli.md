# Delino CLI

[実行ファイルをダウンロードして確認](/ja/guide/getting-started/downloads)してから、新しいターミナルを開いてください。次のコマンドには認証情報は不要です。

```sh
delino version
delino help
delino ownsand help
delino sandcrew help
delino sandflow help
delino sandrun help
```

## 用途に応じたキーの選択

- [OwnSand コマンド](/ja/guide/ownsand/cli#sign-in)では、`OWNSAND_API_KEY` に個人用または組織用のキーを設定して使用します。`OWNSAND_ORG` には、組織の URL に使われる名前ではなく、組織 ID を設定してください。`delino ownsand device list` で動作を確認してください。
- [SandRun コマンド](/ja/guide/sandrun/cli)では、開発セッション用に `SANDRUN_API_KEY` に個人用のキーを設定して使用します。`SANDRUN_ORG` には組織 ID を設定してください。`delino sandrun session profiles` で動作を確認してください。管理作業にはコンソールを使用してください。
- [SandCrew コマンド](/ja/guide/sandcrew)では、`SANDCREW_API_KEY` と `SANDCREW_ORG` を使用します。
- [SandFlow コマンド](/ja/guide/sandflow)では、`SANDFLOW_API_KEY` と `SANDFLOW_ORG` を使用します。
- [Delino MCP サーバー](/ja/guide/sandrun/mcp)（`delino mcp`）は、Gateway（デフォルトは読み取り専用）と設定済みの Sand サービスを提供します。各サービスの API キー（または Sand サービスでは `delino login`、Gateway では Gateway の認証情報）を使用し、対応クライアントへの登録用に `delino mcp install` をサポートしています。

キーをコマンドラインに貼り付けないでください。[入力内容を画面に表示せずにキーを読み込む](/ja/guide/getting-started/downloads#access)か、自動化システムのシークレットストアからキーを渡してください。ある製品のキーでは、別の製品に対する権限は付与されません。

## 共通コマンド

`delino login` には、登録済みのテナントとアプリケーションが必要です。配布ファイルにはデフォルトの登録情報が含まれていません。テナントのエンドポイントまたはアプリケーション ID が設定されていないというエラーが表示された場合は、キーまたは [Delino Console](/ja/guide/getting-started/console) を使用してください。

登録済みの Logto テナントとアプリケーションがある場合は、`DELINO_LOGTO_ENDPOINT` と `DELINO_LOGTO_APP_ID` で使用する登録情報を指定します。`delino login` の実行時に表示される案内に従って、ブラウザーで操作してください。`delino whoami` は、保存されているログイン情報をオフラインで読み取ります。API キーや現在のアクセス権は確認しません。`delino logout` は、保存されているログイン情報を削除し、そのログインの失効を試みます。API キーは失効しません。API キーは発行元の製品で失効させてください。

スクリプトでは、`delino version --output json` を試してみてください。共通コマンドでは、コマンド名の後に `--output text` または `--output json`、`--no-color`、`--verbose`、`--help` を指定できます。結果は標準出力に出力されます。プロンプト、警告、エラーは標準エラー出力に出力されます。終了コードは、成功時が 0、失敗時が 1、使用方法に誤りがある場合が 2、中断時が 130 です。製品ごとのコマンドには、それぞれ独自のフラグと終了コードがあります。
