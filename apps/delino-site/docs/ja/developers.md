---
title: 開発者向け
description: モデルゲートウェイの選択、プライベートなサンドボックスでの CI やコーディングエージェントの実行、SandFlow によるワークフローの自動化ができます。
sidebar: false
outline: false
---

# 自分のハードウェアで AI ワークロード、サンドボックス、CI を実行

ご自身で管理しているマシンから始めましょう。一度登録すれば、CI ジョブの実行、コーディングエージェントとの対話、ワークフローのスケジュール実行に利用できます。Delino Gateway や BYOA は、マシンを登録しなくても利用できます。

[Delino Console を開く](https://console.delino.io) · [ドキュメントを読む](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## 製品

### Delino Gateway

アプリケーションから複数のモデルプロバイダーに 1 つのエンドポイントでアクセスできます。アプリケーションコードを変更することなく、モデルのエイリアス、仮想キー、認証情報のローテーション、予算、リクエストログを管理できます。Apache 2.0 ライセンスのセルフホスト型開発プレビュー版と、ホスト型プレビュー版（Gateway Cloud）を提供しています。

[Delino Gateway ガイドを読む](https://docs.delino.io/guide/gateway) · [Gateway Cloud を開く](https://console.delino.io/products/gateway)

### OwnSand

お使いの Linux、macOS、Windows マシンでプライベートなサンドボックスクラウドを構築できます。各サンドボックスは隔離された仮想マシンとして動作し、ディスクはお使いのデバイス上に保持されます。デバイスはウェブコンソールで管理し、サンドボックスはコンソール、Delino CLI、Go SDK から操作できます。

[OwnSand ガイドを読む](https://docs.delino.io/guide/ownsand) · [OwnSand を開く](https://console.delino.io/products/ownsand)

### SandRun

優先順位付きのキューから OwnSand デバイス上で GitHub Actions のジョブを実行できます。各ジョブには新しい仮想マシンのサンドボックスが割り当てられ、作業が終了すると自動的に削除されます。

[SandRun ガイドを読む](https://docs.delino.io/guide/sandrun) · [SandRun を開く](https://console.delino.io/products/sandrun)

### SandCrew

ご自身または所属組織のプロバイダー認証情報を使って、Claude Code や OpenAI Codex とのコーディングセッションを開始できます。失敗したテストの調査をエージェントに依頼したり、差分を確認したり、チャットで権限のリクエストに応答したりできます。プルリクエストを作成せずにセッションを一時停止し、後で再開することもできます。

[SandCrew を開く](https://console.delino.io/products/sandcrew)

### SandFlow

目標と制約を自然言語で記述するか、TypeScript でワークフローを作成します。手動での開始、スケジュール実行、イベントをきっかけとした実行が可能です。たとえば、テストコマンドを実行し、失敗の原因をエージェントに調査してもらい、承認を待ってから次に進むように設定できます。実行履歴では、各ステップのデバイス、試行回数、結果を確認できます。

[SandFlow を開く](https://console.delino.io/products/sandflow)

### DeliDev

1 つのネイティブデスクトップアプリで、SandCrew の会話の再開、権限のリクエストへの応答、SandFlow のステップの承認、キュー内の SandRun ジョブの確認、OwnSand サンドボックスの操作ができます。コンピューターにインストールされたコーディングエージェントも BYOA を通じて実行できます。ウェブインターフェースが必要なときは、Delino Console で同じ製品と組織を開けます。モバイル版のビルドは内部テスト中です。

[Linux、macOS、Windows 向け DeliDev をダウンロード](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)

### Delino CLI

配布されている CLI バイナリには Logto の設定が組み込まれていないため、`delino login` を使用するにはご自身の Logto CLI 設定が必要です。サービスごとに別の API キーを使用してください。

- Delino Console で OwnSand の個人または組織 API キー（`OWNSAND_API_KEY`）を作成し、`delino ownsand` でデバイスの一覧表示やサンドボックスの管理ができます（SandRun 開発セッション用の個人 `SANDRUN_API_KEY` も Console で作成できます）。
- 設定済みの `delino login` セッションで作成したキーを使用して、`delino sandcrew`（`SANDCREW_API_KEY`）でコーディングエージェントのセッションを管理し、`delino sandflow`（`SANDFLOW_API_KEY`）でワークフローを管理できます。設定がない場合は、[Delino Console](https://console.delino.io) で SandCrew と SandFlow をご利用ください。
- `delino mcp` を使用して、設定済みの各サービスにまたがる共有 MCP サーバーを実行できます。SandRun の GitHub Actions ジョブは [Delino Console](https://console.delino.io/products/sandrun) で確認してください。

[Delino CLI をインストール](https://docs.delino.io/guide/getting-started/downloads) · [API キーを設定](https://docs.delino.io/guide/getting-started/downloads#access)

### BYOA by Delino

OpenAI Codex、Claude Code、Grok Build、Google Antigravity CLI、OpenCode などのコーディングエージェントを Tauri デスクトップアプリケーションに組み込めます。各ユーザーは、`byoa` コマンド、Tauri プラグイン、React コンポーネントを通じて、自分のログイン情報とプランでエージェントを実行できます。

[BYOA ガイドを読む](https://docs.delino.io/guide/byoa)

## 製品間の連携

[Delino Console](https://console.delino.io) では、組織を選択すると、その組織内で製品を切り替えられます。このページの製品リンクを開くと、個人用の組織が選択されます。チームで利用する場合は、まず Console でチームを選択し、そこから製品を開いてください。オーナーは製品ごとにアクセス権を付与します。

- **Delino Gateway** は単独で利用できます。セルフホスト型のゲートウェイには Delino アカウントは不要です。
- **OwnSand** は、Delino アカウント、組織、請求先アカウント、登録済みのデバイスが 1 台以上あれば、単独で利用できます。
- **SandRun** は OwnSand を基盤とし、同じマシン上の優先順位付きキューから GitHub Actions の CI ジョブをスケジュール実行します。
- **SandCrew** は、コーディングエージェントのセッションを OwnSand サンドボックス内で直接実行するか、構成されている場合は従来の SandRun ランナープロファイルで実行します。チームが利用できるプロファイルは管理者が選択します。
- **SandFlow** は、OwnSand または SandRun でサンドボックスコマンドを実行し、エージェントの作業を SandCrew に送信します。実行の詳細からリンク先のセッションを開くと、エージェントの作業内容を確認できます。
- **DeliDev** と **Delino CLI** はクライアントです。サンドボックスへの接続に使用するコンピューターを登録する必要はありません。
- **BYOA by Delino** は単独で利用でき、Delino アカウントは不要です。

[組織と請求の設定](https://docs.delino.io/guide/getting-started) · [アカウントの管理](https://accounts.delino.io)

## ライセンス

公開しているソースコードは [delinoio/mono](https://github.com/delinoio/mono) にあります。

| コンポーネント                                                                       | ライセンス                                  |
| ------------------------------------------------------------------------------------ | ------------------------------------------- |
| セルフホスト型 Delino Gateway、DeliDev、Delino CLI、各種 SDK、BYOA、ウェブコンソール | Apache License 2.0                          |
| OwnSand のデバイスエージェント／ゲストヘルパー                                       | Functional Source License（`FSL-1.1-ALv2`） |

`FSL-1.1-ALv2` の下でリリースされた各バージョンのライセンスは、リリースから 2 年後に Apache License 2.0 に切り替わります。

日々のメモやリンクの管理、モニタリングに使える個人向け AI アシスタントをお探しですか？ [Lino の紹介](/ja/lino)をご覧ください。データの保存場所については、[プライバシーとハードウェア](/ja/privacy)をご確認ください。

問題の報告やサポートが必要ですか？[support@delino.io](mailto:support@delino.io) までメールでお問い合わせください。
