# インストール

サーバー、Web コンソール、コマンドラインツールを含む単一の実行ファイルをインストールします。Linux 用アーカイブ、コンテナイメージ、ソースコードのいずれかを利用できます。

Docker があり、PostgreSQL サーバーがない場合は、代わりに [Docker Compose](/ja/guide/gateway/docker-compose) を使用してください。データベースとインストールキーが自動的に作成されます。

## 始める前に

以下が必要です。

- `amd64` または `arm64` プロセッサを搭載した Linux ホスト、または Linux コンテナを実行できるシステム。
- ゲートウェイ専用の PostgreSQL データベースと、そのデータベースにテーブルを作成できるデータベースロール。
- インストールキーを作成するための `openssl`。

Delino アカウントは不要です。

## Linux 用アーカイブからインストールする {#archive}

1. [Delino Gateway のリリース一覧](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)を開き、バージョンを選択します。
2. `amd64` または `arm64` 用の `delino-gateway-v<version>-linux-<arch>.tar.gz` と、同じリリースの `SHA256SUMS` をダウンロードします。
3. ダウンロードしたファイルを検証します。

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

4. アーカイブを展開し、実行ファイルをインストールします。

   ```sh
   tar -xzf delino-gateway-v<version>-linux-<arch>.tar.gz
   sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
   ```

5. インストールを確認します。コマンドを実行すると、`Version: v0.2.1` のようにバージョンが表示されます。

   ```sh
   delino-gateway version
   ```

アーカイブには `LICENSE`、`NOTICE`、`THIRD_PARTY_NOTICES` も含まれています。実行ファイルをほかの人に配布する場合は、これらのファイルも残してください。

## コンテナイメージを使用する

イメージには同じ実行ファイルが含まれています。アーキテクチャは Docker が選択します。

```sh
docker pull ghcr.io/delinoio/mono/delino-gateway:v<version>
docker run --rm ghcr.io/delinoio/mono/delino-gateway:v<version> version
```

- エントリーポイントは `delino-gateway`、デフォルトのコマンドは `serve` です。
- イメージで `ADDR` が `:8080` に設定されているため、コンテナはすべてのインターフェースのポート 8080 で接続を待ち受けます。
- プロセスはユーザー ID 65532 で実行されます。書き込み可能なボリュームは不要です。

必ずバージョンを指定してください。バージョンを変更するには、[アップグレード手順](/ja/guide/gateway/backup-upgrade#upgrade)に従ってください。

## ソースコードからビルドする {#build}

macOS など、リリースが提供されていないシステムでは、この手順を使用してください。Git、Go 1.26.1 以降、Node.js 24、pnpm 10.26.2 が必要です。

```sh
git clone https://github.com/delinoio/mono.git
cd mono
pnpm install --frozen-lockfile
pnpm exec turbo run build --filter=@apps/delino-gateway
go install -tags=gateway_console ./oss/gateway/cmd/delino-gateway
```

Go の実行ファイル用ディレクトリを `PATH` に追加します。`go env GOPATH` を実行すると、その親ディレクトリが表示されます。実行ファイルは `bin` にあります。

`-tags=gateway_console` を指定しない場合、実行ファイルには API とコマンドラインツールのみが含まれます。Web ページはステータス 503 とテキスト `This Gateway build includes the API and CLI only.` を返します。ソースコードからビルドした実行ファイルのバージョンは `dev` と表示されます。

## インストールキーを作成する {#master-key}

ゲートウェイは、インストールキーという 1 つのキーで保存済みの状態を暗号化します。インストールごとに 1 回だけ作成してください。

```sh
openssl rand -base64 32
```

生成された値をシークレットマネージャーに保存し、すべてのゲートウェイプロセスに `MASTER_KEY` として渡してください。

**警告:** インストールキーを紛失すると、誰も保存済みの状態を読み取れなくなります。ゲートウェイでは、既存のインストールのキーを置き換えることはできません。

## オーナーを作成する {#bootstrap}

1. シークレットマネージャーからデータベース URL とインストールキーを環境変数として渡します。Bash で手動入力する場合は、以下を実行します。

   ```bash
   read -rs -p 'Database URL: ' DATABASE_URL
   read -rs -p 'Installation key: ' MASTER_KEY
   export DATABASE_URL MASTER_KEY
   ```

   データベース URL の形式は `postgres://<user>:<password>@<host>:5432/<database>?sslmode=verify-full` です。同じホスト上のデータベースに TLS を使用せずに接続する場合は、`sslmode=disable` を使用してください。

2. オーナーを作成します。パスワードは 12～1024 バイトである必要があります。

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

   コンテナイメージを使用する場合は、パイプで同じイメージにパスワードを渡します。

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker run --rm -i -e DATABASE_URL -e MASTER_KEY \
       ghcr.io/delinoio/mono/delino-gateway:v<version> bootstrap owner@example.org --json >/dev/null
   unset password
   ```

このコマンドは、テーブル、オーナーアカウント、および `Default` という名前の組織、チーム、ワークスペースを作成します。また、認証情報である個人セッションも出力します。上記の例では、この出力を破棄しています。

`bootstrap` を実行できるのはデータベースごとに 1 回だけです。2 回目は `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login` というメッセージが表示され、失敗します。

## サーバーを起動する

```sh
delino-gateway serve
```

コンテナイメージを使用する場合:

```sh
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL -e MASTER_KEY \
  ghcr.io/delinoio/mono/delino-gateway:v<version>
```

サーバーが標準エラー出力に `gateway started` と出力したら、`http://127.0.0.1:8080` を開きます。**Delino Gateway にサインイン**のページが表示されます。

コンテナ内では、`localhost` はコンテナ自体を指します。コンテナから接続できるデータベースアドレスを使用してください。

デフォルトでは、サーバーは同じホストからの接続のみを受け付けます。ほかのホストからの接続を許可する前に、[デプロイ](/ja/guide/gateway/deployment)をお読みください。

## 次のステップ

- [クイックスタート](/ja/guide/gateway/quickstart)では、最初のリクエストを送信します。
- [設定リファレンス](/ja/guide/gateway/settings)には、すべての環境変数が記載されています。
