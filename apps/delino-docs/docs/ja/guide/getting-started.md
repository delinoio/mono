# 使い始める

目的に合った製品を選択し、アカウントとハードウェアを準備します。

## 製品を選択する

| 目的                                                                     | 製品                                                                   |
| ------------------------------------------------------------------------ | ---------------------------------------------------------------------- |
| 1 つのエンドポイントでモデルにリクエストを送信する                       | [Delino Gateway](/ja/guide/gateway)                                    |
| 所有するデバイスに隔離されたサンドボックスを作成する                     | [OwnSand](/ja/guide/ownsand)                                           |
| デバイスで CI ジョブ、コーディングエージェント、開発セッションを実行する | 最初に [OwnSand](/ja/guide/ownsand)、次に [SandRun](/ja/guide/sandrun) |

## 要件を確認する

| 製品           | Delino アカウント | 請求先アカウント | その他の要件                           |
| -------------- | ----------------- | ---------------- | -------------------------------------- |
| Delino Gateway | 不要              | 不要             | Linux ホストと PostgreSQL データベース |
| OwnSand        | 必要              | 必要             | ハードウェア仮想化に対応するデバイス   |
| SandRun        | 必要              | OwnSand 経由     | 1 台以上のデバイスがある OwnSand 組織  |

請求先アカウントと料金については、[アカウントと請求](/ja/guide/accounts-billing)を参照してください。

## サインインする

1. [OwnSand コンソール](https://ownsand.delino.io)または [SandRun コンソール](https://sandrun.delino.io)を開きます。
2. **Delino でサインイン**を選択します。どちらのコンソールでも同じアカウントを使用できます。
3. 組織を作成します。管理者から招待された場合は、代わりに招待リンクを開きます。

## コマンドラインツールをダウンロードする

各ツールは GitHub で個別にリリースされます。

- [Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)
- [OwnSand CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)
- [OwnSand デバイスエージェント](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)
- [SandRun CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)

同じリリースから、オペレーティングシステムに合ったファイルと `SHA256SUMS` をダウンロードします。Linux では、使用する前にダウンロードしたファイルを確認します。

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

## サポート

問題を報告するには、[GitHub の Issue を作成](https://github.com/delinoio/mono/issues/new)してください。バージョン、期待した結果、実際の結果を記載してください。認証情報や非公開データは含めないでください。
