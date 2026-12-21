---
pageType: home

hero:
  name: Delino
  text: 自分たちで所有するAIインフラ
  tagline: AIを活用して開発するチームのための、セルフホスト可能なオープンソースツール。自前のゲートウェイを経由してモデルを呼び出し、手持ちのマシンでエージェントやCIを実行できます。
  actions:
    - theme: brand
      text: Delino Gatewayを入手
      link: https://github.com/delinoio/mono/tree/main/oss/gateway
    - theme: alt
      text: ドキュメントを読む
      link: https://docs.delino.io
  image:
    src: /icon.svg
    alt: Delinoのロゴ
features:
  - title: Delino Gateway
    details: OpenAI、Anthropic、Geminiなどに対応する、オープンソースのセルフホスト型統合エンドポイント。アプリからはモデルのエイリアスを呼び出します。再デプロイすることなく、モデルの切り替え、プロバイダーのAPIキーのローテーション、チームの支出上限の設定が可能です。Delinoが会話内容を収集することは一切ありません。
  - title: OwnSand
    details: チームがすでに所有しているLinux、macOS、Windowsマシンを、プライベートなサンドボックスクラウドに。単一のAPIで、隔離されたサンドボックスの作成、実行、スナップショットの取得ができます。サンドボックスのディスクは自前のハードウェア上に保持されます。
  - title: SandRunとSandCrew
    details: GitHub Actionsのジョブと、Claude CodeやOpenAI Codexのセッションを、単一のキューから同じデバイス群で実行できます。処理待ちのタスクがあるのにマシンが遊んでいるという状況をなくします。
---
