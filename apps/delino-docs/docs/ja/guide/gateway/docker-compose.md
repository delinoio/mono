# Docker Compose

`delino-gateway init` は、1 台のホストにインストールするために必要なものをすべて用意します。これには PostgreSQL、ゲートウェイ、ランダムに生成されたインストールキーが含まれます。PostgreSQL サーバーがない場合に使用してください。

## 始める前に

- Compose 2 以降が付属する Docker と Bash をインストールしてください。
- [実行ファイルをインストールする](/ja/guide/gateway/installation#archive)か、次のセクションで説明するようにコンテナイメージを使用してください。バージョン 0.3.0 以降が必要です。

## インストール環境の作成 {#create}

1. ファイルを生成します。このコマンドは `delino-gateway` ディレクトリを作成します。

   ```bash
   delino-gateway init delino-gateway
   cd delino-gateway
   ```

   macOS を使用している場合など、実行ファイルがない場合は、コンテナイメージから同じコマンドを実行します。

   ```bash
   docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
     ghcr.io/delinoio/mono/delino-gateway:v<version> init delino-gateway
   cd delino-gateway
   ```

2. サービスを起動し、ゲートウェイの準備が整うまで待ちます。

   ```bash
   docker compose up -d --wait
   curl --fail --silent --retry 30 --retry-delay 1 --retry-all-errors http://127.0.0.1:8080/readyz
   ```

3. オーナーを作成します。この操作は一度だけ行います。パスワードは 12～1024 バイトである必要があります。

   ```bash
   IFS= read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker compose run --rm -T gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

4. `http://127.0.0.1:8080` を開き、サインインします。

最初の 2 つの手順は AI エージェントでも実行できます。ただし、AI エージェントは `.env` ファイルを読み取ってはいけません。パスワードは必ず人が入力してください。

## ファイル {#files}

| ファイル       | 内容                                                                                                       |
| -------------- | ---------------------------------------------------------------------------------------------------------- |
| `compose.yaml` | PostgreSQL と、コマンドと同じバージョンのゲートウェイイメージ。ゲートウェイは `127.0.0.1` で待ち受けます。 |
| `.env`         | ランダムに生成されたインストールキーとデータベースのパスワード。読み取れるのは自分のユーザーのみです。     |
| `.gitignore`   | `.env` を Git の管理対象から除外します。                                                                   |

**警告:** `.env` のコピーは、データベースのバックアップとは別に、シークレットマネージャーに保管してください。紛失すると、保存されたデータは二度と誰にも読み取れなくなります。

`init` は既存のファイルを上書きしません。インストール環境がすでに存在する場合は、そのファイルの一覧を表示します。`compose.yaml` と `.env` のいずれか一方しか存在しない場合は、処理を停止し、もう一方のファイルを復元するよう求めます。ディレクトリに別の Compose プロジェクトがある場合や、`.gitignore` が存在するものの `.env` を除外していない場合も、処理を停止します。

## オプション {#options}

| オプション      | デフォルト                   | 説明                                                                                               |
| --------------- | ---------------------------- | -------------------------------------------------------------------------------------------------- |
| `--image <ref>` | 同じバージョンの公開イメージ | ゲートウェイイメージ。ソースからビルドした実行ファイルを使用する場合は、このオプションが必要です。 |
| `--port <port>` | `8080`                       | `127.0.0.1` のポート。                                                                             |
| `--dry-run`     | オフ                         | ファイル名、イメージ、アドレスを表示します。書き込みは行いません。                                 |
| `--json`        | オフ                         | 結果を JSON 形式で出力します。結果にシークレットは含まれません。                                   |

## インストール環境の運用 {#operate}

以下のコマンドは、`compose.yaml` があるディレクトリで実行してください。

- **設定:** `REQUEST_TTL` などのその他の[設定](/ja/guide/gateway/settings)は、`gateway` サービスの `environment` マップに追加します。初回起動後は、`MASTER_KEY`、データベースのパスワード、プロジェクトの `name` を変更しないでください。
- **バックアップ:** データベースをバックアップし、バックアップファイルは `.env` とは別に保管してください。復旧には両方が必要です。

  ```bash
  docker compose exec -T postgres pg_dump -U delino_gateway -Fc delino_gateway > gateway.dump
  ```

- **アップグレード:** [アップグレード](/ja/guide/gateway/backup-upgrade#upgrade)を読み、バックアップを作成します。次に、`gateway` サービスのイメージタグを変更し、`docker compose up -d --wait` を実行します。PostgreSQL のメジャーバージョンは変更しないでください。
- **リモートアクセス:** ゲートウェイのポートはホストからの接続のみを受け付けます。ゲートウェイの前段に [TLS エンドポイント](/ja/guide/gateway/deployment#tls)を配置してください。PostgreSQL のポートは外部に公開されていません。
- **削除:** `docker compose down` ではデータが保持されます。`docker compose down --volumes` を実行すると、データベースが完全に削除されます。

## 次のステップ

- [クイックスタート](/ja/guide/gateway/quickstart)では、モックモデルを設定し、最初のリクエストを送信します。コンソールまたは CLI のセクションから始めてください。
- [プロバイダーとキー](/ja/guide/gateway/providers)では、実際のプロバイダーに接続します。
- [自分のアカウントのプール](/ja/guide/gateway/account-pools)では、AI サブスクリプションを接続します。
- [AI エージェントで運用する](/ja/guide/gateway/ai-agents)では、エージェントにインストール環境を管理させます。
