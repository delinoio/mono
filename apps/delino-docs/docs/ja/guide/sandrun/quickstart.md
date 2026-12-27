# クイックスタート

このガイドでは、SandRun をセットアップし、開発セッションでコマンドを実行します。

## 始める前に

以下のものが必要です。

- オンラインの Linux デバイスがある OwnSand 組織。デバイスには Linux ベースイメージがあり、リソースの上限が 2 vCPU、メモリ 2048 MiB、ディスク 10 GiB を許容している必要があります。デバイスの追加方法と請求先アカウントのリンク方法については、[OwnSand クイックスタート](/ja/guide/ownsand/quickstart)を参照してください。
- その組織の SandRun 管理者権限が必要です。
- お使いのコンピューターにインストールされた `git`。

## 1. 組織の選択

[Delino Console](https://console.delino.io) にログインしてください。個人組織が自動的に作成されます。 デバイスを所有する組織を選択してください。

オーナーはすべての製品の管理者です。組織の管理者を含むほかのメンバーには、オーナーが **設定** → **権限** で製品ごとにアクセス権を付与します。

## 2. デバイスプールの確認

SandRun は同じ組織の OwnSand デバイスを使用します。OwnSand の API キーを SandRun と共有する必要はありません。

**SandRun** → **概要**を開き、**デバイスプール**で Linux デバイスがオンラインであることを確認してください。

## 3. ランナープロファイルを作成する

1. **ランナープロファイル**を開き、**ランナープロファイルを作成**を選択します。
2. 以下の値を入力し、その他の項目はデフォルト値のままにします。

   | 項目                     | 値                                      |
   | ------------------------ | --------------------------------------- |
   | **名前**                 | `linux-dev`                             |
   | **ワークロードの種類**   | **開発セッション**                      |
   | **ゲストOS**             | **Linux**                               |
   | **ワークスペースのパス** | `/root/work`                            |
   | **ソース**               | **ゲスト OS の OwnSand ベースイメージ** |
   | **vCPU 数**              | `2`                                     |
   | **メモリ（MiB）**        | `2048`                                  |
   | **ディスク（GiB）**      | `10`                                    |

3. **プロファイルを作成**を選択します。

OwnSand の Linux ベースイメージには、BusyBox の基本コマンドのみが含まれています。このガイドではそれで十分です。実際の作業には、[より多くのツールを含むイメージをビルド](/ja/guide/sandrun/images)してください。

## 4. 個人用 API キーを作成する

1. **API キー**を開き、**API キーを作成**を選択します。
2. 名前を入力し、**有効期間**で期間を選択して、**キーを作成**を選択します。
3. キーをコピーします。コンソールにキーが表示されるのは一度だけです。キーは `sandrun_` で始まります。

## 5. CLI をインストールする

[Delino CLI のリリース](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)から、お使いのコンピューターに対応するファイルをダウンロードします。ファイル名の形式は `delino-<system>-<architecture>` です。リリースには、ダウンロードしたファイルを検証するための `SHA256SUMS` も含まれています。

Linux と macOS では、次のようにファイルをインストールします。

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
delino version
```

Windows では、`delino-windows-<architecture>.exe` の名前を `delino.exe` に変更し、`PATH` に含まれるディレクトリに移動します。

`delino version` を実行すると、バージョン番号が表示されます。

## 6. CLI にキーを設定する

**OwnSand** → **設定**で組織 ID をコピーしてください。SandRun でも同じ ID を使用します。URL の組織名はスラッグで、ID ではありません。

Bash の場合：

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

macOS のデフォルトシェルである zsh では、最初の行だけが異なります。

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

PowerShell 7.1 以降の場合：

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
delino sandrun org use <organization-id>
```

`delino sandrun org use` は組織 ID をデフォルトとして保存します。キーを格納した変数は、現在のターミナルでのみ使用できます。

## 7. コマンドを実行する

1. 開発セッション用のプロファイルを一覧表示します。出力に `linux-dev` が含まれていることを確認します。

   ```sh
   delino sandrun session profiles
   ```

2. 開発セッションを作成し、実行中になるまで待ちます。

   ```sh
   delino sandrun session create --wait 10m linux-dev
   ```

   コマンドを実行すると、セッションの情報が表示されます。状態は `REQUEST_STATE_RUNNING` です。`dev_session_id` の値をコピーします。

3. Git リポジトリのディレクトリを開き、その中のファイルをセッションにコピーします。

   ```sh
   delino sandrun session sync <session-id>
   ```

   出力の最終行に、ファイル数が `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.` のように表示されます。

4. コマンドを実行します。コマンドはワークスペースで実行されるため、コピーしたファイルが一覧表示されます。

   ```sh
   delino sandrun session exec <session-id> -- ls -l
   ```

5. セッションを削除します。

   ```sh
   delino sandrun session delete <session-id>
   ```

いずれかの手順で期待どおりの結果が得られない場合は、[トラブルシューティング](/ja/guide/sandrun/troubleshooting)を参照してください。

## 次のステップ

- [ランナーイメージ](/ja/guide/sandrun/images)では、イメージにツールを追加する方法を説明します。
- [GitHub Actions](/ja/guide/sandrun/github-actions)では、GitHub 組織を接続します。
- [MCP サーバー](/ja/guide/sandrun/mcp)を使用すると、コーディングエージェントから開発セッションを利用できます。
