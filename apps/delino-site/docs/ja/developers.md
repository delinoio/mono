---
title: 開発者向け
description: AI ゲートウェイ、プライベート VM サンドボックス、CI キュー、デスクトップ向けコーディングエージェントを自前のハードウェアで運用できます。
sidebar: false
outline: false
---

# AI ワークロード、サンドボックス、CI を自前のハードウェアで実行

Delino の各ツールは単独で利用することも、組み合わせてチームで管理するプライベートな実行基盤を構築することもできます。

[ドキュメントを読む](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## 製品

### Delino Gateway

複数のモデルプロバイダーにアプリケーションから単一のエンドポイントでアクセスできます。アプリケーションを変更することなく、モデルのエイリアス、ワークスペースキー、認証情報のローテーション、予算、リクエストの可視性を管理できます。Apache 2.0 ライセンスのセルフホスト型開発プレビューと、ホスト型プレビュー（Gateway Cloud）を提供しています。

[Delino Gateway ガイドを読む](https://docs.delino.io/guide/gateway)

### OwnSand

お手持ちの Linux、macOS、Windows マシンでプライベートなサンドボックスクラウドを構築できます。各サンドボックスは分離された仮想マシンとして動作し、ディスクはお使いのデバイス上に保持されます。Web コンソール、Delino CLI、TypeScript および Go の SDK からデバイスとサンドボックスを管理できます。

[OwnSand ガイドを読む](https://docs.delino.io/guide/ownsand)

### SandRun

GitHub Actions のジョブと対話型の開発セッションを、優先順位付きの単一のキューから OwnSand デバイス上で実行できます。ジョブやセッションごとに新しい仮想マシンのサンドボックスが用意され、作業が終了すると自動的にクリーンアップされます。

[SandRun ガイドを読む](https://docs.delino.io/guide/sandrun)

### BYOA by Delino

OpenAI Codex、Claude Code、Grok Build、Google Antigravity CLI、OpenCode などのコーディングエージェントを Tauri デスクトップアプリケーションに組み込めます。各ユーザーは `byoa` コマンド、Tauri プラグイン、React コンポーネントを通じて、自分のログイン情報と契約プランでエージェントを実行できます。

[BYOA ガイドを読む](https://docs.delino.io/guide/byoa)

## 製品間の連携

- **Delino Gateway** は単独で利用できます。セルフホスト型ゲートウェイには Delino アカウントは不要です。
- **OwnSand** は、Delino アカウント、組織、請求先アカウント、登録済みのデバイスが 1 台以上あれば、単独で利用できます。
- **SandRun** は OwnSand を基盤としており、CI ジョブと開発セッションで単一のキューと同じマシンを共有できます。
- **BYOA by Delino** は単独で利用でき、Delino アカウントは不要です。

## 透明性の高いライセンス体系

すべてのソースコードは [delinoio/mono](https://github.com/delinoio/mono) で公開しています。

| コンポーネント                                                                   | ライセンス                                 |
| -------------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway、Delino CLI、SDK、BYOA、Web コンソール                            | Apache License 2.0                         |
| ホスト型コントロールプレーン、OwnSand のデバイスエージェントおよびゲストヘルパー | Functional Source License (`FSL-1.1-ALv2`) |

`FSL-1.1-ALv2` の下でリリースされた各バージョンのライセンスは、リリースから 2 年後に Apache License 2.0 に切り替わります。

日々のメモやリンクの管理、モニタリングに使えるパーソナル AI アシスタントをお探しですか？ [Lino の紹介](/ja/lino)をご覧いただくか、[プライバシーとハードウェア](/ja/privacy)でデータの保存場所をご確認ください。
