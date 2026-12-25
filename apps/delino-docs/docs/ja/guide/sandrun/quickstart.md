# クイックスタート

このガイドでは、SandRun をセットアップし、開発セッションでコマンドを実行します。開発セッションには GitHub 組織もエージェントベンダーも必要ないため、一連の流れを最も手早く確認できます。

## 始める前に

以下のものが必要です。

- オンラインの Linux デバイスがある OwnSand 組織。デバイスには Linux ベースイメージがあり、リソースの上限が 2 vCPU、メモリ 2048 MiB、ディスク 10 GiB 以上である必要があります。デバイスの追加方法と請求先アカウントのリンク方法については、[OwnSand クイックスタート](/ja/guide/ownsand/quickstart)を参照してください。
- API キーを作成するための、OwnSand 組織のオーナーまたは管理者のロール。
- お使いのコンピューターにインストールされた `git`。

## 1. 組織を作成する

1. [SandRun コンソール](https://sandrun.delino.io)を開き、**Delino でサインイン**を選択します。
2. **組織を作成**を選択し、名前を入力して**作成**を選択します。

新しい組織のオーナーはあなたです。**概要**ページに**SandRun をセットアップ**カードが表示され、次の手順を確認できます。

## 2. OwnSand をリンクする

1. [OwnSand コンソール](https://ownsand.delino.io)で**API キー**を開き、**API キーを作成**を選択してキーをコピーします。キーは `osk_` で始まります。
2. SandRun コンソールで**連携**を開き、**OwnSand をリンク**を選択します。
3. **OwnSand 組織 ID** と **OwnSand API キー**を入力し、**リンク**を選択します。組織 ID は、OwnSand コンソールの URL の `/orgs/` の後にある UUID です。

リンクの状態が**アクティブ**と表示され、**概要**ページの**デバイスプール**にデバイスが一覧表示されます。

## 3. ランナープロファイルを作成する

1. **ランナープロファイル**を開き、**ランナープロファイルを作成**を選択します。
2. 以下の値を入力し、その他の項目はデフォルト値のままにします。

   | 項目                     | 値                                      |
   | ------------------------ | --------------------------------------- |
   | **名前**                 | `linux-dev`                             |
   | **ワークロードの種類**   | **開発セッション**                      |
   | **ゲスト OS**            | **Linux**                               |
   | **ワークスペースのパス** | `/root/work`                            |
   | **ソース**               | **ゲスト OS の OwnSand ベースイメージ** |
   | **vCPU 数**              | `2`                                     |
   | **メモリ (MiB)**         | `2048`                                  |
   | **ディスク (GiB)**       | `10`                                    |

3. **プロファイルを作成**を選択します。

OwnSand の Linux ベースイメージには、BusyBox の基本コマンドのみが含まれています。このガイドではそれで十分です。実際の作業には、[より多くのツールを含むイメージをビルド](/ja/guide/sandrun/images)してください。

## 4. 個人用 API キーを作成する

1. **API キー**を開き、**API キーを作成**を選択します。
2. 名前を入力し、**有効期間**で期間を選択して、**キーを作成**を選択します。
3. キーをコピーします。コンソールにキーが表示されるのは一度だけです。キーは `sandrun_` で始まります。

## 5. CLI をインストールする

[SandRun CLI のリリース](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)から、お使いのコンピューターに対応するファイルをダウンロードします。ファイル名の形式は `sandrun-<system>-<architecture>` です。リリースには、ダウンロードしたファイルを検証するための `SHA256SUMS` も含まれています。

Linux と macOS では、次のようにファイルをインストールします。

```sh
sudo install -m 0755 sandrun-<system>-<architecture> /usr/local/bin/sandrun
sandrun version
```

Windows では、`sandrun-windows-<architecture>.exe` の名前を `sandrun.exe` に変更し、`PATH` に含まれるディレクトリに移動します。

`sandrun version` を実行すると、バージョン番号が表示されます。

## 6. CLI にキーを設定する

組織 ID は、SandRun コンソールの URL の `/orgs/` の後にある UUID です。

Bash の場合：

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

macOS のデフォルトシェルである zsh では、最初の行だけが異なります。

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

PowerShell 7.1 以降の場合：

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
sandrun org use <organization-id>
```

`sandrun org use` は組織 ID をデフォルトとして保存します。キーを格納した変数は、現在のターミナルでのみ使用できます。

## 7. コマンドを実行する

1. 開発セッション用のプロファイルを一覧表示します。出力に `linux-dev` が含まれていることを確認します。

   ```sh
   sandrun session profiles
   ```

2. 開発セッションを作成し、実行中になるまで待ちます。

   ```sh
   sandrun session create --wait 10m linux-dev
   ```

   コマンドを実行すると、セッションの情報が表示されます。状態は `REQUEST_STATE_RUNNING` です。`dev_session_id` の値をコピーします。

3. Git リポジトリのディレクトリを開き、その中のファイルをセッションにコピーします。

   ```sh
   sandrun session sync <session-id>
   ```

   出力の最終行に、ファイル数が `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.` のように表示されます。

4. コマンドを実行します。コマンドはワークスペースで実行されるため、コピーしたファイルが一覧表示されます。

   ```sh
   sandrun session exec <session-id> -- ls -l
   ```

5. セッションを削除します。

   ```sh
   sandrun session delete <session-id>
   ```

いずれかの手順で期待どおりの結果が得られない場合は、[トラブルシューティング](/ja/guide/sandrun/troubleshooting)を参照してください。

## 次のステップ

- [ランナーイメージ](/ja/guide/sandrun/images)では、イメージにツールを追加する方法を説明します。
- [GitHub Actions](/ja/guide/sandrun/github-actions)では、GitHub 組織を接続します。
- [エージェントセッション](/ja/guide/sandrun/agent-sessions)では、Claude Code、Cursor、Devin のいずれかを接続します。
- [MCP サーバー](/ja/guide/sandrun/mcp)を使用すると、コーディングエージェントから開発セッションを利用できます。
