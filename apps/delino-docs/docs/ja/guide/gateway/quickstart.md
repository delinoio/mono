# クイックスタート

この手順では、自分のコンピューターでゲートウェイを起動し、モックプロバイダーにリクエストを送信します。モックプロバイダーは固定のレスポンスを返すため、プロバイダーのアカウントは不要で、料金もかかりません。

## 始める前に

- `delino-gateway` を[インストール](/ja/guide/gateway/installation)します。
- `curl` と `jq` をインストールします。
- 空の PostgreSQL データベースを用意します。テストにはコンテナで十分です。

  ```sh
  docker run -d --name gateway-db -p 127.0.0.1:5432:5432 \
    -e POSTGRES_USER=gateway -e POSTGRES_HOST_AUTH_METHOD=trust postgres:18
  ```

  このデータベースはパスワードなしで接続を受け付けます。今回のテストにのみ使用してください。

このページのコマンドは Bash 用です。

## ゲートウェイを起動する

1. 1 つ目のターミナルで、データベースの URL と新しいインストールキーを設定します。

   ```bash
   export DATABASE_URL='postgres://gateway@127.0.0.1:5432/gateway?sslmode=disable'
   export MASTER_KEY="$(openssl rand -base64 32)"
   ```

   このターミナルは開いたままにしてください。別のキーでゲートウェイを再起動すると、データベースを読み取れなくなります。

2. オーナーを作成します。パスワードは 12～1024 バイトである必要があります。

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

3. サーバーを起動します。

   ```bash
   delino-gateway serve
   ```

   ターミナルに `gateway started address=127.0.0.1:8080` と表示されます。

## コンソールでモックモデルを設定する

1. `http://127.0.0.1:8080` を開きます。`owner@example.org` と設定したパスワードでログインします。**概要**ページが開きます。
2. **プロバイダー**を開き、**モックプロバイダーを追加**を選択します。名前に `demo` と入力し、**モックプロバイダーを追加**を選択します。
3. **エイリアス**を開き、**エイリアスをバインド**を選択します。以下の値を入力し、**エイリアスをバインド**を選択します。

   | 項目                              | 値        |
   | --------------------------------- | --------- |
   | **エイリアス名**                  | `coding`  |
   | **プロバイダー名**                | `demo`    |
   | **アップストリームモデル**        | `demo-v1` |
   | **コンテキスト上限 (トークン数)** | `8192`    |
   | **このモデルは無料**              | 選択済み  |

4. **仮想キー**を開き、**仮想キーを発行**を選択します。名前に `local-demo` と入力し、**仮想キーを発行**を選択します。
5. **今すぐトークンをコピーしてください**ダイアログにトークンが表示されます。再表示されないため、ここでコピーしてください。

次のセクションでは、同じ手順をコマンドラインツールで行います。どちらか一方の方法だけを使用してください。

## CLI でモックモデルを設定する

1. 2 つ目のターミナルでログインします。以下のコマンドでは、セッション情報を環境変数に保存します。

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. プロバイダーとエイリアスを追加します。各コマンドは保存したオブジェクトを出力します。

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   ```

3. 仮想キーを発行し、トークンを変数に保存します。

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

   コンソールでキーを作成した場合は、代わりに以下のコマンドを実行し、トークンを貼り付けます。

   ```bash
   read -rs -p 'Virtual key: ' virtual_key
   ```

## リクエストを送信する

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

モックプロバイダーは以下のレスポンスを返します。

```json
{
  "id": "chatcmpl-mock",
  "object": "chat.completion",
  "model": "demo-v1",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Mock" },
      "finish_reason": "stop"
    }
  ]
}
```

アプリケーションが送信したのは `coding` ですが、レスポンスのモデルは `demo-v1` です。

## リクエストを確認する

コンソールで**リクエスト**を開き、送信したリクエストを選択します。ページにはエイリアス、選択されたモデル、ステータス、各試行の詳細が表示されます。

CLI では、以下のコマンドでリクエストの一覧を表示します。

```bash
delino-gateway rpc request.list
```

このリクエストは、メトリクスにもモックトラフィックとして表示されます。ゲートウェイはモックリクエストの使用量やコストを記録しないため、**使用状況**は空のままです。

## アプリケーションを変更せずにモデルを変更する

同じエイリアスを別のモデルにバインドし、同じリクエストをもう一度送信します。

```bash
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v2","Context":8192,"Free":true}]}' |
  delino-gateway rpc alias.set --input -
```

今度はレスポンスに `"model":"demo-v2"` が含まれます。

## クリーンアップ

1. セッションは 12 時間で期限切れになります。それより前に終了するには、コンソールで**ログアウト**を選択します。2 つ目のターミナルのセッションは、`delino-gateway rpc session.list` と `session.revoke` で失効させます。
2. ターミナルから認証情報を消去します。

   ```bash
   unset DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE virtual_key
   ```

3. 1 つ目のターミナルで Ctrl+C を押してサーバーを停止します。
4. テスト用データベースを使用した場合は、削除します。

   ```sh
   docker rm -f gateway-db
   ```

## 次のステップ

- [プロバイダーとキー](/ja/guide/gateway/providers)では、実際のプロバイダーに接続します。
- [アプリケーションを接続する](/ja/guide/gateway/applications)では、SDK の設定を紹介します。
- [コーディングエージェントを接続する](/ja/guide/gateway/applications#coding-agents)では、Claude Code、Codex、OpenCode を設定します。
- [ポリシーと予算](/ja/guide/gateway/policies)では、料金が発生する前に上限を設定します。
