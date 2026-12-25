# OwnSand

OwnSand は、チームが所有するデバイスをプライベートなサンドボックスクラウドに変えます。ユーザーやプログラムは、それらのデバイスで隔離されたサンドボックスを作成、使用、削除します。

## OwnSand の仕組み

- **デバイス**は、OwnSand デバイスエージェントを実行するマシンです。1 つの組織に属します。
- **サンドボックス**は、1 台のデバイス上の仮想マシンです。終了するまでそのデバイスに残ります。
- 各サンドボックスには、アイドル時間の上限と、最長 7 日の最大存続期間があります。いずれかに達すると、OwnSand はサンドボックスを削除します。
- **スナップショット**は、サンドボックスの状態を保存します。**テンプレート**は、スナップショットに名前を付け、そこからサンドボックスを作成できるようにします。

## 対応デバイス

| デバイス | サンドボックス | 要件                                                                              |
| -------- | -------------- | --------------------------------------------------------------------------------- |
| Linux    | Linux          | `/dev/kvm` にアクセスできる `amd64` または `arm64`                                |
| macOS    | Linux、macOS   | Apple シリコン                                                                    |
| Windows  | Linux、Windows | Hyper-V を有効にした Windows Server、または Windows 11 Pro、Enterprise、Education |

- サンドボックスのプロセッサアーキテクチャは、デバイスと同じです。
- 1 台の Mac で同時に実行できる macOS サンドボックスは 2 つまでです。
- このバージョンでは、Windows サンドボックスはネットワークにアクセスできません。

## 組織を設定する

1. [OwnSand コンソール](https://ownsand.delino.io)にサインインし、組織を作成します。
2. 有効なサブスクリプションとクレジットがある[請求先アカウント](/ja/guide/accounts-billing)を準備します。
3. コンソールで**設定**を開き、**請求と使用量**を開きます。請求先アカウントをリンクします。リンクできるのは組織の所有者だけです。

## Linux デバイスを追加する

1. [Firecracker](https://github.com/firecracker-microvm/firecracker/releases) `v1.17.0` をインストールし、`firecracker`、`ip`、`nft` がシステムの `PATH` にあることを確認します。
2. アーキテクチャに合った[デバイスエージェント](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)をダウンロードし、インストールします。

   ```sh
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

3. Linux のベースイメージをビルドします。ビルドには Git、Go、Docker が必要です。`arm64` デバイスの場合は、ビルドコマンドで `arm64` を使用します。

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
   ```

4. コンソールで**登録トークン**を開き、**トークンを作成**を選択します。1 つのトークンで追加できるデバイスは 1 台で、トークンは 24 時間以内に期限切れになります。
5. デバイスを登録します。コマンドが入力を待機したら、トークンを貼り付けて Enter キーを押します。

   ```sh
   sudo ownsand-agent enroll
   ```

6. ベースイメージをインストールし、サービスを開始します。

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

7. コンソールで**デバイス**を開き、デバイスを選択して上限を設定します。管理者が上限を設定するまで、新しいデバイスではサンドボックスが実行されません。

デバイスを確認するには、`sudo ownsand-agent status` を実行します。

手順 3 で作成した Linux のベースイメージには、シェルと BusyBox の基本コマンドだけが含まれています。Bash、パッケージマネージャー、共有ライブラリはありません。ほかのソフトウェアを実行するには、`rootfs.ext4` を、`ownsand-guest` ヘルパーを `/sbin/init` として含む Linux ディストリビューションの ext4 イメージに置き換えます。Delino はこのようなイメージを提供していません。

macOS と Windows では、デバイス上で `ownsand-agent image build` を使って macOS または Windows のベースイメージもビルドします。これらのオペレーティングシステムのライセンス条件については、組織が責任を負います。

## サンドボックスを作成する

サンドボックスはコンソールで作成できます。[OwnSand CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true) を使用するには、まずコンソールの **API キー**でキーを作成します。次に、キーを CLI に渡します。

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
```

サンドボックスを作成します。メモリの単位は MiB、ディスクの単位は GiB です。

```sh
ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 8h
```

出力されたサンドボックス ID を使用して、ファイルのコピー、コマンドの実行、サンドボックスの削除を行います。

```sh
ownsand file write <sandbox-id> /tmp/notes.txt --from notes.txt
ownsand sandbox exec <sandbox-id> -- cat /tmp/notes.txt
ownsand sandbox delete <sandbox-id>
```

サンドボックスは既定でインターネットに接続できますが、デバイス自体やそのローカルネットワークには接続できません。すべてのネットワークアクセスを禁止するには、`--network none` を追加します。

## 次のステップ

- [アカウントと請求](/ja/guide/accounts-billing)で OwnSand の料金を確認できます。
- [SandRun](/ja/guide/sandrun) を使うと、同じデバイスで CI ジョブとコーディングエージェントを実行できます。
