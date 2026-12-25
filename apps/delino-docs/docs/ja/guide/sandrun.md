# SandRun

SandRun は、OwnSand 組織のデバイスで GitHub Actions ジョブ、コーディングエージェントのセッション、開発セッションを実行します。ジョブやセッションごとに新しいサンドボックスを使用します。作業が終わると、SandRun はサンドボックスを削除します。

## 作業の種類

| 作業                   | 開始方法                                                                                                 |
| ---------------------- | -------------------------------------------------------------------------------------------------------- |
| GitHub Actions ジョブ  | ワークフローのジョブがランナープロファイルのラベルを使用します。                                         |
| エージェントセッション | Claude Code、Cursor、または Devin がセッション用のランナーを要求します。                                 |
| 開発セッション         | メンバーまたはコーディングエージェントが、別のシステムでビルドとテストを行うサンドボックスを作成します。 |

すべての作業は 1 つのキューで待機します。デバイスに空きができると、SandRun は優先度が最も高いリクエストから開始します。

このバージョンの SandRun には、次の制限があります。

- ランナーは Linux または macOS を使用します。Windows ランナーは利用できません。
- GitHub Actions ジョブには、github.com の GitHub 組織が必要です。個人アカウントのリポジトリには対応していません。
- エージェントセッションには、セルフホストランナーを含むベンダーのプランが必要です。OpenAI Codex のセッションは利用できません。

## サンドボックスイメージを準備する

OwnSand 用にビルドする Linux のベースイメージは、SandRun の作業には小さすぎます。ランナーには、より多くのソフトウェアを含むイメージが必要です。

- **GitHub Actions ジョブとエージェントセッション**：パッケージマネージャー、`curl` または `wget`、`tar`、`sha256sum` を備えた Linux ディストリビューションを使用します。ランナーの起動時に、SandRun がランナープログラムをインストールします。
- **開発セッション**：プロジェクトのビルドとテストに必要なツールをインストールします。

まず、[より大きな Linux イメージを用意します](/ja/guide/ownsand)。次に、サンドボックスを作成してツールをインストールし、スナップショットを保存して、そのスナップショットからテンプレートを作成します。ランナープロファイルを作成するときに、ソースとして **OwnSand テンプレート**を選択し、テンプレート ID を入力します。

## SandRun を設定する

1. [OwnSand にデバイスを追加します](/ja/guide/ownsand)。OwnSand コンソールの **API キー**でキーを作成します。
2. [SandRun コンソール](https://sandrun.delino.io)にサインインし、組織を作成します。
3. **連携**を開き、**OwnSand を連携**を選択します。OwnSand の組織 ID と API キーを入力します。
4. 同じページで、GitHub Actions ジョブの場合は **GitHub を接続**を、エージェントセッションの場合は**エージェント連携を作成**を選択します。開発セッションにはどちらも必要ありません。
5. **ランナープロファイル**を開き、プロファイルを作成します。プロファイルでは、作業の種類、オペレーティングシステム、リソース、優先度を設定します。

## GitHub Actions ジョブを実行する

プロファイルのラベルは、`sandrun-` の後にプロファイル名を付けたものです。名前が `linux-build` のプロファイルの場合は、ワークフローで次のラベルを使用します。

```yaml
jobs:
  build:
    runs-on: sandrun-linux-build
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

ジョブごとに使用する SandRun のラベルは 1 つだけにしてください。`self-hosted` は追加できますが、それ以外のラベルがあるジョブを SandRun は無視します。

## 開発セッションを使用する

1. 開発セッション用のランナープロファイルを作成します。
2. SandRun コンソールの **API キー**で個人用のキーを作成します。このキーは開発セッションにのみ使用できます。
3. [SandRun CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true) をインストールし、キーを渡します。

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   export SANDRUN_ORG=<organization-id>
   ```

4. セッションを作成し、現在のディレクトリをコピーして、コマンドを実行します。

   ```sh
   sandrun session profiles
   sandrun session create --wait 10m <profile-name>
   sandrun session sync <session-id>
   sandrun session exec <session-id> -- make test
   ```

5. 必要な結果をダウンロードし、セッションを削除します。

   ```sh
   sandrun session download <session-id> <guest-path> <local-path>
   sandrun session delete <session-id>
   ```

## コーディングエージェントを接続する

SandRun CLI には MCP サーバーが含まれています。これを使うと、コンピューター上のコーディングエージェントが、開発セッションの作成、ファイルのコピー、別のオペレーティングシステムでのコマンドの実行を行えます。`SANDRUN_API_KEY` を設定したシェルからエージェントを起動し、エージェントの MCP 設定に次のサーバーを追加します。

```json
{
  "mcpServers": {
    "sandrun": {
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"]
    }
  }
}
```

設定ファイルの名前と形式は、エージェントによって異なります。

## 費用

このバージョンの SandRun は無料です。SandRun が作成するサンドボックスには、OwnSand の通常の[使用料金](/ja/guide/accounts-billing)がかかります。
