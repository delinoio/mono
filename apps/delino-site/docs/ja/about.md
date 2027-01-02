---
title: Delino について
description: Delino が個人向け AI ソフトウェアと、お手持ちのハードウェアで運用できるプライベートインフラを開発する理由をご紹介します。
sidebar: false
outline: false
---

# Delino について

Delino は、個人向け AI アシスタントとエンジニアリングチーム向けのツールを開発しています。サンドボックスを実行するマシンは、ご自身で選べます。Delino のホステッドサービスが、これらのマシン間の作業を調整します。

## 個人とチーム向けの製品

Delino は、ユーザーが主導権を保ちながら、便利に使える AI ツールを目指しています。

- **個人向け：** [Lino](/ja/lino) は、共有した情報を記憶し、依頼した対象を継続的にチェックして、見つけた情報ごとに根拠を示すパーソナルアシスタントです。
- **開発者とチーム向け：** [OwnSand](/ja/developers) はお使いのマシンを隔離された仮想マシンのサンドボックスへと変え、SandRun はその上で GitHub Actions の CI ジョブをスケジュール実行します。SandCrew は、それらのサンドボックス内でコーディングエージェントを実行します。SandFlow では、サンドボックスコマンド、エージェントセッション、承認を組み合わせて、繰り返し実行できるワークフローを作成できます。
- **アプリ開発者向け：** [Delino Gateway と BYOA by Delino](/ja/developers) を使うと、モデルへのリクエストをルーティングしたり、デスクトップアプリにローカルのコーディングエージェントを組み込んだりできます。

## チームでの作業方法

[Delino Console](https://console.delino.io) では、同じ組織内で製品を切り替えたり、SandRun のジョブを確認したりできます。[DeliDev](https://github.com/delinoio/mono/releases?q=delidev&expanded=true) でエージェントセッションを再開することも、ターミナルから [Delino CLI](https://docs.delino.io/guide/getting-started/downloads) を使って OwnSand サンドボックスの管理や共有 MCP サーバーの実行を行うこともでき、CLI ログインが設定されている環境では SandCrew セッションや SandFlow ワークフローも管理できます。

## オープンソースとソースアベイラブルのコード

Delino は、モノレポを [github.com/delinoio/mono](https://github.com/delinoio/mono) で公開しています。クライアントアプリケーション、Delino CLI、SDK、BYOA、ウェブコンソール、セルフホスト版の Delino Gateway には、**Apache License 2.0** を採用しています。ホステッドサービス、OwnSand のデバイスエージェント、およびそのゲストヘルパーには、**Functional Source License（`FSL-1.1-ALv2`）** を採用しており、各リリースの 2 年後に Apache 2.0 に移行します。

## サポート

問題の報告やサポートが必要な場合は、[support@delino.io](mailto:support@delino.io) までメールでお問い合わせください。製品名、発生した状況、エラーメッセージまたはリクエスト ID を記載してください。API キー、トークン、認証情報、非公開データは含めないでください。

## リンク

- **パーソナルアシスタント：** [Lino のご紹介](/ja/lino)
- **開発者向け製品：** [開発者向けツール](/ja/developers)
- **データの所有権：** [プライバシーとハードウェア](/ja/privacy)
- **ドキュメント：** [Delino Docs](https://docs.delino.io)
- **アカウントと請求：** [Delino Accounts](https://accounts.delino.io)
- **ソースコードとリリース：** [GitHub](https://github.com/delinoio)
- **サポート：** [support@delino.io](mailto:support@delino.io)
