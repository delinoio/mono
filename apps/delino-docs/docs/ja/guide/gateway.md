# Delino Gateway

Delino Gateway は、セルフホスト型の AI ゲートウェイです。アプリケーションは、ワークスペースキーとモデルのエイリアスを使って 1 つのエンドポイントを呼び出します。アプリケーションを変更せずに、エイリアスの背後にあるモデル、プロバイダー、認証情報を変更できます。

**Delino Gateway は開発プレビュー版です**。まずモックプロバイダーを使用し、料金が発生するプロバイダーを有効にする前に[運用ガイド](https://github.com/delinoio/mono/blob/main/oss/gateway/OPERATIONS.md)を読んでください。

## ゲートウェイをインストールする

1. [Delino Gateway のリリース](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)を開きます。
2. `amd64` または `arm64` 用の `delino-gateway-v<version>-linux-<arch>.tar.gz` をダウンロードします。
3. ファイルを `SHA256SUMS` の該当する項目と比較します。
4. アーカイブを展開し、`delino-gateway` を `PATH` に配置します。

実行ファイルには、サーバー、コマンドラインツール、Web コンソールが含まれています。

## ゲートウェイを起動する

専用の PostgreSQL データベースと、テーブルを作成できるデータベースロールが必要です。

1. `DATABASE_URL` にデータベースの接続 URL を設定します。
2. `openssl rand -base64 32` でインストールキーを作成し、`MASTER_KEY` に設定します。キーはシークレットマネージャーに保管してください。キーを失うと、保存されたデータを読み取れなくなります。
3. 所有者を作成し、サーバーを起動します。パスワードは 12～1024 バイトにしてください。

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   delino-gateway serve
   ```

4. `http://127.0.0.1:8080` を開き、Web コンソールにサインインします。

リモートアクセスを許可する前に、ゲートウェイの前段に TLS エンドポイントを配置してください。

## テストリクエストを送信する

この例ではモックプロバイダーを使用するため、プロバイダーのアカウントは不要で、費用もかかりません。`curl` と `jq` が必要です。

1. 2 つ目のターミナルでサインインし、セッションを環境変数に保存します。

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. モックプロバイダー、エイリアス `coding`、ワークスペースキーを追加します。

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

3. OpenAI 互換のエンドポイントでエイリアスを呼び出します。

   ```bash
   curl http://127.0.0.1:8080/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

コンソールには、リクエスト、選択されたモデル、プロバイダーへの試行が表示されます。

## プロバイダーを接続する

ゲートウェイは、OpenAI、Anthropic、Gemini のネイティブなリクエスト形式を受け付けます。実際のプロバイダーを使用するには、エンドポイントと認証情報を登録し、支出の上限を設定してから、エイリアスのモックルートを置き換えます。コマンドは[プロバイダーの設定](https://github.com/delinoio/mono/blob/main/oss/gateway/README.md#connect-an-authorized-provider)にあります。実際のプロバイダーを呼び出すと、そのプロバイダーの料金が発生する場合があります。

## Gateway Cloud を使用する

Delino Gateway Cloud は、2 つのモードがあるホスト型のプレビュー版です。

- **ホスト型推論**：Delino がゲートウェイを実行し、プロバイダーの認証情報は自分で用意します。
- **ハイブリッド**：自分の環境でリクエストを実行し、ポリシーを Gateway Cloud で管理します。

モデルプロバイダーには直接支払います。プレビュー期間中、Gateway Cloud の追加料金はありません。設定方法は [Gateway Cloud ガイド](https://github.com/delinoio/mono/blob/main/oss/gateway/CLOUD.md)を参照してください。
