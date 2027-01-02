# 大容量の Linux イメージ

小さな Linux ベースイメージには、パッケージマネージャーも共有ライブラリもありません。このページでは、Linux ディストリビューションを使って、選択したパッケージを含むルートファイルシステムを構築し、デバイスにインストールする方法を説明します。[SandRun](/ja/guide/sandrun) にはこのようなイメージが必要です。

作成するのは `rootfs.ext4` ファイルだけです。カーネルには、デバイスにすでにある `vmlinux` を引き続き使います。

## イメージの要件

- パーティションテーブルを持たない 1 つのファイルに、ext4 ファイルシステムが 1 つあること。
- OwnSand ゲストヘルパーが `/sbin/init` として配置されていること。OwnSand はこれを使ってコマンドを実行し、ファイルをコピーします。静的リンクされた Linux 実行ファイルなので、どのディストリビューションでも動作します。
- デバイスと同じアーキテクチャ（`amd64` または `arm64`）であること。
- `/etc/resolv.conf` がシンボリックリンクではなく通常のファイルであること。ゲストヘルパーは起動時に毎回、このファイルにネームサーバーを書き込みます。
- `/etc/hosts` に `localhost` のエントリがあること。

このページの例は、これらの要件をすべて満たします。お使いのコンピューターの root 権限は必要ありません。

## 始める前に

Git、Docker、Go 1.26.1 以降が必要です。デバイスにまだ Linux イメージがない場合は、まず[イメージをダウンロードするかビルド](/ja/guide/ownsand/base-images#linux-image)してください。そのイメージの `vmlinux` が必要です。

コマンドでは `amd64` を使います。`arm64` デバイスの場合は、各コマンドの `amd64` を `arm64` に置き換えてください。

## 1. ゲストヘルパーをビルドする {#build-the-guest-helper}

デバイスで実行しているエージェントと同じバージョンのソースコードを使います。バージョンは `ownsand-agent version` で確認できます。

```sh
git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
mkdir ownsand-rootfs
cd ownsand-source
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ../ownsand-rootfs/ownsand-guest ./cmds/ownsand-guest
cp cmds/ownsand-guest/LICENSE ../ownsand-rootfs/LICENSE
cd ../ownsand-rootfs
```

`CGO_ENABLED=0` を指定すると、実行ファイルが静的リンクされます。ゲストヘルパーには Functional Source License が適用されるため、ライセンスファイルをイメージ内に残す必要があります。

## 2. Dockerfile を作成する {#write-the-dockerfile}

次の内容を `ownsand-rootfs` ディレクトリに `Dockerfile` という名前で保存します。用途に合わせてパッケージの一覧を変更してください。

```dockerfile
FROM debian:trixie AS rootfs
RUN apt-get update \
  && apt-get install -y --no-install-recommends \
    bash build-essential ca-certificates curl git jq openssh-client \
    python3 tar unzip wget xz-utils zstd \
  && rm -rf /var/lib/apt/lists/*
COPY ownsand-guest /usr/sbin/ownsand-guest
COPY LICENSE /usr/share/licenses/ownsand-guest/LICENSE
RUN ln -sf ownsand-guest /usr/sbin/init && mkdir -p /var/lib/ownsand-guest

FROM debian:trixie AS image
ARG IMAGE_SIZE=4G
RUN apt-get update && apt-get install -y --no-install-recommends e2fsprogs
COPY --from=rootfs / /rootfs
RUN printf '127.0.0.1 localhost sandbox\n::1 localhost\n' > /rootfs/etc/hosts \
  && rm -f /rootfs/etc/resolv.conf && : > /rootfs/etc/resolv.conf \
  && truncate -s "$IMAGE_SIZE" /rootfs.ext4 \
  && mkfs.ext4 -q -F -L ownsand-root -d /rootfs /rootfs.ext4

FROM scratch
COPY --from=image /rootfs.ext4 /
```

最初のステージでイメージの内容を用意します。2 番目のステージでその内容を ext4 ファイルシステムに格納します。最後のステージには成果物だけが含まれます。

別のディストリビューションを使うには、最初のステージを変更します。Debian、Ubuntu、Fedora では、`/sbin` は `/usr/sbin` へのリンクなので、`/usr/sbin/init` は `/sbin/init` でもあります。`/sbin` が独立したディレクトリになっているディストリビューションでは、代わりに `/sbin/init` にリンクを作成してください。

## 3. イメージをビルドする {#build-the-image}

```sh
docker build --platform linux/amd64 --output type=local,dest=out .
```

ビルドすると `out/rootfs.ext4` が生成されます。`mkfs.ext4` が `Could not allocate block` と表示した場合は、イメージの内容が収まりません。サイズを大きくしてください。

```sh
docker build --platform linux/amd64 --build-arg IMAGE_SIZE=8G --output type=local,dest=out .
```

`IMAGE_SIZE` は、このイメージから作成するサンドボックスの最小ディスクサイズでもあるため、小さくしておいてください。各サンドボックスのファイルシステムは、指定したディスクサイズまで拡張されます。

## 4. デバイスにイメージをインストールする {#install-the-image}

`out/rootfs.ext4` をデバイスにコピーし、インストールします。macOS と Windows のパスについては、[ベースイメージ](/ja/guide/ownsand/base-images#linux-image)を参照してください。

Linux デバイスの場合：

```sh
sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
sudo install -m 0600 rootfs.ext4 /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

エージェントを再起動する必要はありません。新しいサンドボックスには新しいイメージが使われます。

## 5. イメージをテストする {#test-the-image}

イメージのサイズ以上のディスク容量を持つサンドボックスを作成します。`--disk` の値の単位は GiB です。

```sh
delino ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 2h
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'head -2 /etc/os-release; df -h /; git --version'
```

出力には、ディストリビューション名、約 10 GiB のルートファイルシステム、Git のバージョンが表示されます。ネットワークとパッケージマネージャーを確認するには、次のコマンドを実行します。

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y --no-install-recommends file'
```

サンドボックスが `failed` 状態で終了した場合は、[トラブルシューティング](/ja/guide/ownsand/troubleshooting#create-failed)を参照してください。

## 通常のインストール環境との違い

- `systemd` は動作しません。`systemctl` などのコマンドは失敗し、パッケージのサービスは自動的に起動しません。各サービス専用のコマンドで起動してください。
- `HOME` は `/root` です。エージェントバージョン 0.4.3 以前のゲストヘルパーは `/` に設定します。そのようなヘルパーを使っていて、プログラムに root のホームディレクトリが必要な場合は、`--env HOME=/root` を使ってください。
- コマンドは `root` として実行されます。別のユーザーとしてプログラムを実行するには、Dockerfile でユーザーを作成し、`runuser` などのコマンドを使います。
- カーネルは変更されておらず、ロード可能なモジュールはありません。Docker、FUSE ファイルシステム、カーネルモジュールを必要とする VPN プログラムは動作しません。
- `/tmp` はメモリ上にあり、最大容量はサンドボックスのメモリの半分です。大きな一時ファイルを扱う場合は、`TMPDIR` に `/var/tmp` などのディスク上のディレクトリを指定してください。

## 後からツールを追加する

ツールを追加するには 2 つの方法があります。

- **Dockerfile を変更**して、新しいイメージをインストールします。すべてのサンドボックスで必要なツールにはこの方法を使います。ビルドは繰り返し実行できます。
- **テンプレートを作成します。** サンドボックスを作成し、`delino ownsand sandbox exec` でツールをインストールしてから、スナップショットを取得して[テンプレート](/ja/guide/ownsand/snapshots-and-templates)を作成します。この方法ではデバイスへのアクセスは必要ありません。

## 次のステップ

- [スナップショットとテンプレート](/ja/guide/ownsand/snapshots-and-templates)：ツールがすでにインストールされた状態でサンドボックスを起動します。
- [SandRun](/ja/guide/sandrun)：GitHub Actions のジョブや開発セッションにイメージまたはテンプレートを使います。
