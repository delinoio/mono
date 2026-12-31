# クイックスタート

このガイドでは、Linux デバイスを 1 台追加し、その上にサンドボックスを作成してコマンドを実行します。別のオペレーティングシステムを使用する場合は、このページの手順 1 と 2 を完了してから、[macOS デバイス](/ja/guide/ownsand/macos-devices)または [Windows デバイス](/ja/guide/ownsand/windows-devices)のページに進んでください。

## 始める前に

以下が必要です。

- `amd64` または `arm64` プロセッサを搭載し、`systemd`、root 権限、ハードウェア仮想化を利用できる Linux マシン。クラウドの仮想マシンは、ネストされた仮想化をサポートしている場合にのみ使用できます。
- ベースイメージのビルドに必要な Git、Docker、Go 1.26.1 以降。別のコンピューターでイメージをビルドしてコピーすることもできます。Delino が提供する[イメージをダウンロードする](/ja/guide/ownsand/base-images#download-the-linux-image)場合、これらのツールは不要です。
- Delino アカウント。ログイン時に作成できます。

マシンで KVM にアクセスできることを確認します。

```sh
test -r /dev/kvm && test -w /dev/kvm && echo "KVM is available"
```

この確認は root として実行してください。何も表示されない場合は、マシンのファームウェアまたはハイパーバイザーの設定で仮想化を有効にしてください。

## 1. 組織の選択 {#create-an-organization}

1. [Delino Console](https://console.delino.io) にログインしてください。個人組織が自動的に作成されます。
2. チームで使うには、**組織を作成** を選択し、名前と URL を入力してください。作成者がオーナーになります。
3. 組織で **OwnSand** を開きます。
4. **設定**を開き、**組織 ID** をコピーします。後の手順で使用します。

## 2. 請求先アカウントをリンクする {#link-billing}

新しい組織は、請求先アカウントをリンクするまでブロックされます。ブロックされている間は、デバイスの追加やサンドボックスの作成ができません。

1. 有効なサブスクリプションとクレジット残高がある[請求先アカウント](/ja/guide/accounts-billing)を用意します。
2. Delino Accounts の請求先アカウントで**組織**を開きます。組織のスラッグを入力し、**サービスをリンク**を選択します。

コンソールの上部にあるブロックを知らせるメッセージが消えます。

## 3. デバイスエージェントをインストールする {#install-the-agent}

以下の手順は Linux マシンで実行します。コンソールの**デバイス**ページで**デバイスを追加**を選択すると、ダウンロードリンクと、エージェントをインストールして登録するコマンドも確認できます。

1. `ip` と `nft` をインストールします。ほとんどのディストリビューションでは、それぞれ `iproute2`（または `iproute`）パッケージと `nftables` パッケージに含まれています。
2. [Firecracker](https://github.com/firecracker-microvm/firecracker/releases/tag/v1.17.0) `v1.17.0` をインストールします。`arm64` マシンの場合は、`x86_64` を `aarch64` に置き換えてください。

   ```sh
   curl -fLO https://github.com/firecracker-microvm/firecracker/releases/download/v1.17.0/firecracker-v1.17.0-x86_64.tgz
   tar -xzf firecracker-v1.17.0-x86_64.tgz
   sudo install -m 0755 release-v1.17.0-x86_64/firecracker-v1.17.0-x86_64 /usr/local/bin/firecracker
   ```

3. 最新の[デバイスエージェントのリリース](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)から、`ownsand-agent-linux-amd64` または `ownsand-agent-linux-arm64` と、`SHA256SUMS` をダウンロードします。
4. ファイルを検証してインストールします。

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

   最初のコマンドで `ownsand-agent-linux-amd64: OK` と表示されます。

## 4. ベースイメージをビルドする {#build-the-base-image}

Delino は、Debian、`apt-get`、Git、`curl` を含む署名付きの Linux イメージも提供しています。このイメージを使う場合は、この手順を省略してください。手順 5 では、イメージのディレクトリを作成してファイルをコピーする 2 つのコマンドの代わりに、`sudo ownsand-agent image install` を実行します。

ビルド時に Linux カーネルをダウンロードしてコンパイルするため、性能の低いマシンでは時間がかかることがあります。

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

`arm64` デバイスの場合は、最初の引数に `arm64` を指定してください。出力の最終行は `wrote` で始まり、`vmlinux`、`vmlinux.config`、`rootfs.ext4` のファイル名が表示されます。

この小さなイメージには、シェルと BusyBox の基本コマンドが含まれていますが、パッケージマネージャーはありません。このガイドの手順にはこれで十分です。実際の作業には、[大容量の Linux イメージ](/ja/guide/ownsand/larger-linux-image)を作成してください。

## 5. デバイスを登録する {#enroll-the-device}

1. デバイスでターミナルを開きます。SSH も使用できます。
2. 登録を開始し、ターミナルを開いたままにします。

   ```sh
   sudo ownsand-agent enroll
   ```

3. 10 分以内にスマートフォンまたはコンピューターでリンクを開きます。ログインして組織を選択し、デバイス名を確認します。ターミナルに表示されたコードを入力し、デバイスを承認します。ご自身で開始したリクエストのみを承認してください。コマンドの出力に `Enrolled device <device-id> in organization <organization-id>` と表示されます。
4. ベースイメージとサービスをインストールします。

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

5. デバイスの状態を確認します。

   ```sh
   sudo ownsand-agent status
   ```

   接続状態が `connected` で、`base images` に `linux` が表示され、各チェックの結果が `passed` になっていることを確認します。チェックに失敗した場合は、[トラブルシューティング](/ja/guide/ownsand/troubleshooting#device-checks)を参照してください。

## 6. デバイスのリソース上限を設定する {#set-the-limits}

デバイス一覧では、新しいデバイスに**制限の設定が必要**と表示されます。この段階では、まだサンドボックスを実行できません。

1. コンソールで**デバイス**を開き、対象のデバイスを選択します。
2. **上限**で、すべてのサンドボックスが合計で使用できる vCPU 数、メモリ容量（MiB）、ディスク容量（GiB）を入力します。デバイスのオペレーティングシステム用にリソースをいくらか残しておいてください。
3. **上限を保存**を選択します。

## 7. サンドボックスでコマンドを実行する {#run-a-command}

以下の手順は手元のコンピューターで実行します。コマンドには `bash` を使用します。

1. お使いのシステムに対応する [Delino CLI](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true) をダウンロードし、`PATH` が通っているディレクトリに `delino` という名前で配置します。手順は[コマンドラインツール](/ja/guide/ownsand/cli#install)のページに記載されています。
2. コンソールで **API キー**を開き、**API キーを作成**を選択し、名前を入力して**キーを作成**を選択します。キーをコピーします。キーがコンソールに表示されるのは一度だけです。
3. CLI にキーと組織 ID を設定します。

   ```bash
   read -rs -p 'API key: ' OWNSAND_API_KEY
   export OWNSAND_API_KEY
   export OWNSAND_ORG=<organization-id>
   ```

4. サンドボックスを作成します。メモリの単位は MiB、ディスクの単位は GiB です。

   ```sh
   delino ownsand sandbox create --image linux --vcpu 1 --memory 512 --disk 2 --idle-ttl 30m --max-ttl 2h
   ```

   コマンドはサンドボックスの準備が整うまで待機します。出力には `sandbox_id` を含む行と `state: SANDBOX_STATE_RUNNING` という行が表示されます。

5. コマンドを実行します。

   ```sh
   delino ownsand sandbox exec <sandbox-id> -- uname -a
   ```

6. サンドボックスにファイルをコピーし、その内容を読み取ります。

   ```sh
   echo 'hello from my computer' | delino ownsand file write <sandbox-id> /root/hello.txt
   delino ownsand file read <sandbox-id> /root/hello.txt
   ```

7. サンドボックスを削除します。

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

   状態は `SANDBOX_STATE_DELETED` になります。

## 次のステップ

- [大容量の Linux イメージ](/ja/guide/ownsand/larger-linux-image)：パッケージマネージャーと独自のツールを備えたサンドボックス。
- [サンドボックス](/ja/guide/ownsand/sandboxes)：作成時のすべてのオプションと時間制限。
- [組織とアクセス権](/ja/guide/ownsand/organizations)：チームメンバーの招待。
