# ランナーイメージ

ランナーは OwnSand イメージから起動します。ランナーは毎回新しいサンドボックスとして起動し、作業が終わると SandRun がサンドボックスを削除するため、イメージには作業に必要なツールが含まれている必要があります。

ランナープロファイルでは、次の 2 種類のソースを使用できます。

- **ゲスト OS の OwnSand ベースイメージ：** デバイスにインストールしたイメージです。
- **OwnSand テンプレート：** ツールをインストールしたサンドボックスのディスクを保存したものです。

OwnSand 用にビルドする Linux ベースイメージには、BusyBox しか含まれていません。開発セッションのテストには十分ですが、GitHub Actions ジョブや通常のビルドには不十分です。まず、Debian や Ubuntu などの[より大きな Linux イメージを用意](/ja/guide/ownsand/larger-linux-image)してください。次に、テンプレートを使ってツールを追加します。

## 作業の種類ごとの要件

すべてのランナーにインターネットアクセスが必要です。SandRun はすべてのサンドボックスを、外部へのネットワーク接続を許可した状態で作成します。

| 作業                  | イメージに含める必要があるもの                                                                                                                                                             | 含まれていない場合に SandRun がインストールするもの             |
| --------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------- |
| GitHub Actions ジョブ | `/bin/sh`、`curl` または `wget`、gzip 対応の `tar`、`sha256sum` または `shasum`。Linux の場合は、GitHub Actions ランナーがサポートするディストリビューションとそのパッケージマネージャー。 | GitHub Actions ランナー（`/opt/actions-runner` にインストール） |
| 開発セッション        | `/bin/sh`、`tar`、`xargs`、プロジェクトで使用するツール                                                                                                                                    | なし                                                            |

- イメージの `/opt/actions-runner` に GitHub Actions ランナーがすでにある場合、SandRun はそれを使用します。
- SandRun はランナーが起動するたびにこれらのプログラムをインストールします。イメージにあらかじめ含めておくと、ランナーの起動が速くなり、ダウンロードにも依存しません。
- GitHub が GitHub Actions でサポートする Linux ディストリビューションには、Debian 10、Ubuntu 20.04、Fedora 29、Red Hat Enterprise Linux 8、およびそれぞれの後続バージョンなどがあります。Alpine Linux はサポート対象の一覧に含まれていません。

## ランナーの特性

- Linux および macOS ゲストでは、コマンド、ジョブ、セッションは `root` として実行されます。Homebrew など、`root` としての実行を拒否するツールもあります。そのようなツールは、スクリプト内で別のユーザーとして実行してください。
- Linux ゲストには `systemd` などのサービスマネージャーがありません。サービスをインストールしても自動では起動しないため、ジョブまたはセッション内で起動してください。
- SandRun は Docker のインストールも起動も行いません。GitHub Actions のコンテナジョブ、サービスコンテナ、Docker アクションには Docker が必要なため、使用するイメージでテストしていない限り、これらを使用しないでください。
- イメージのアーキテクチャはデバイスと一致している必要があります。`amd64` テンプレートは `arm64` デバイスでは動作しません。

## テンプレートを作成する

[Delino CLI](/ja/guide/ownsand/cli) または OwnSand コンソールと、OwnSand API キーが必要です。以下のコマンドでは Debian または Ubuntu のベースイメージを使用します。

1. サンドボックスを作成します。ランナープロファイルではテンプレートのディスクより小さいディスクを使用できないため、必要な容量を満たす最小のディスクを使用してください。

   ```sh
   delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. ツールをインストールします。この例では、C または C++ のビルドに必要なツールを追加します。

   ```sh
   delino ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. スナップショットを保存し、その ID をコピーします。状態が `SNAPSHOT_STATE_READY` になるまで、2 番目のコマンドを繰り返し実行します。

   ```sh
   delino ownsand snapshot create <sandbox-id>
   delino ownsand snapshot get <snapshot-id>
   ```

4. この作業に使用するデバイスが複数ある場合は、スナップショットをエクスポートします。エクスポートしない場合、そのスナップショットからランナーを起動できるのは、スナップショットがあるデバイスだけです。

   ```sh
   delino ownsand snapshot export <snapshot-id>
   ```

   OwnSand では、エクスポートしたスナップショットの保存に料金がかかります。エクスポートしたスナップショットは、OS とアーキテクチャが同じデバイスで使用できます。

5. テンプレートを作成し、出力からその ID をコピーします。

   ```sh
   delino ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

6. サンドボックスを削除します。

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

7. SandRun コンソールで、ランナープロファイルを作成または編集します。**ソース** で **OwnSand テンプレート** を選択し、**テンプレート ID** を入力します。

SandRun はプロファイルの保存時にテンプレートを確認します。テンプレートが存在しない場合やゲスト OS が異なる場合は、そのテンプレートを受け付けません。

**警告：** テンプレートに含まれるすべてのものに、そのテンプレートを使用する各ジョブやセッションからアクセスできます。長期間有効な認証情報をテンプレートに保存しないでください。ツールに認証情報が必要な場合は、アクセス権限を必要最小限に制限したものを使用してください。

## macOS テンプレート

- まず Mac 上で macOS ベースイメージをビルドします。手順は [OwnSand ガイド](/ja/guide/ownsand)を参照してください。
- 1 台の Mac で同時に実行できる macOS サンドボックスは最大 2 つです。これは Apple による制限で、SandRun 以外で作成したサンドボックスも含まれます。
- OwnSand で同じ macOS オリジンを持つサンドボックスを同時に実行できるのは 1 つまでです。同じ macOS サンドボックスから作成したすべてのサンドボックスとテンプレートは、同じオリジンを持ちます。そのため、Mac が複数台ある場合でも、macOS テンプレートを使用するプロファイルで同時に実行できるランナーは 1 つだけです。
- テンプレートを作成したら、作成元のサンドボックスを削除してください。作成元のサンドボックスが存在する間は、そのテンプレートからランナーを起動できません。

2 つの macOS ランナーを同時に実行するには、ベースイメージをソースとして使用するか、別のサンドボックスから 2 つ目のテンプレートを作成して 2 つ目のプロファイルで使用します。

## イメージを更新する

1. `delino ownsand sandbox create --template <template-id> --idle-ttl 2h --vcpu 2 --memory 4096 --disk 20` で現在のテンプレートからサンドボックスを作成します。`--memory` は MiB、`--disk` は GiB で指定します。
2. ツールを更新し、新しいスナップショットを保存して、新しいテンプレートを作成します。
3. ランナープロファイルの **テンプレート ID** を変更します。

すでに起動しているランナーは引き続き古いイメージを使用します。新しいランナーは新しいイメージを使用します。古いイメージを使用する最後のランナーが終了したら、OwnSand で古いテンプレートとそのスナップショットを削除してください。

## イメージをテストする

SandRun は起動に失敗したランナーを削除するため、そのランナーは調査できません。代わりに OwnSand でイメージをテストしてください。プロファイルと同じリソース構成でテンプレートからサンドボックスを作成し、作業に必要なコマンドを実行します。

```sh
delino ownsand sandbox exec <sandbox-id> -- sh -c '
  if command -v sha256sum >/dev/null; then
    checksum=sha256sum
  elif command -v shasum >/dev/null; then
    checksum=shasum
  else
    printf "Install either sha256sum or shasum.\n" >&2
    exit 1
  fi
  command -v curl bash git tar "$checksum" && uname -m && curl -fsSI https://github.com | head -n 1
'
```

このコマンドは、ツールのパス、アーキテクチャ、GitHub の HTTP ステータスを出力します。`sha256sum` または `shasum` のどちらかが必要です。どちらも利用できない場合は、どちらか一方をイメージにインストールしてください。
