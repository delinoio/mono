# OwnSand デバイスの使用

SandRun は同じ組織の OwnSand デバイスを使用します。OwnSand の API キーを SandRun と共有する必要はありません。

[Delino Console](https://console.delino.io) にログインしてください。個人組織が自動的に作成されます。 デバイスを所有する組織を選択してください。

オーナーはすべての製品の管理者です。組織の管理者を含むほかのメンバーには、オーナーが **設定** → **権限** で製品ごとにアクセス権を付与します。

1. [OwnSand](/ja/guide/ownsand/quickstart) → [請求](/ja/guide/accounts-billing)
2. **SandRun** → **概要**. デバイスプールの確認.

## SandRun によるデバイスの使用方法

- 各ランナーが使用するデバイスは OwnSand が選択します。SandRun ではデバイスを名前で指定できません。
- SandRun は、ユーザーや他のプログラムが作成したものも含め、OwnSand 組織内のすべてのサンドボックスのリソースを集計します。SandRun が、自ら作成していないサンドボックスを削除することはありません。
- デバイスの制限と vCPU のオーバーコミットは OwnSand コンソールで変更します。SandRun では、**概要**ページの**デバイスプール**にこれらの設定が表示されます。
- ランナーのサンドボックスには、OwnSand で `sandrun.organization-id`、`sandrun.runner-id`、`sandrun.runner-profile-id` のラベルが付与されます。

**警告:** OwnSand 組織のメンバーは、SandRun ランナーのサンドボックスを含むすべてのサンドボックスでコマンドを実行できます。OwnSand へのアクセス権は、すべての作業内容を閲覧してもよい人にのみ付与してください。

## 次のステップ

- [ランナーイメージ](/ja/guide/sandrun/images)
- [ランナープロファイル](/ja/guide/sandrun/profiles)
