# ベースイメージ

ベースイメージは、新しいサンドボックスの起動元となるディスクです。各デバイスには、Linux、macOS、Windows のベースイメージをそれぞれ 1 つまで保持できます。Delino は署名済みの Linux イメージを提供しており、`ownsand-agent image install` でダウンロードできます。macOS と Windows のイメージは自分でビルドします。イメージはデバイス上に保存され、OwnSand がデバイス間でベースイメージをコピーすることもありません。

## 利用可能なイメージ

| イメージ | デバイス              | ソース                                                                                            | サンドボックスの最小ディスクサイズ |
| -------- | --------------------- | ------------------------------------------------------------------------------------------------- | ---------------------------------- |
| Linux    | Linux、macOS、Windows | `ownsand-agent image install`、ソースリポジトリ内のビルドスクリプト、または独自のディスクイメージ | イメージのサイズ                   |
| macOS    | macOS                 | [`ownsand-agent image build`](/ja/guide/ownsand/macos-devices#macos-base-image)                   | デフォルトで 64 GiB                |
| Windows  | Windows (x64)         | [`ownsand-agent image build`](/ja/guide/ownsand/windows-devices#windows-base-image)               | デフォルトで 32 GiB                |

サンドボックスを作成すると、OwnSand は指定したサイズのディスクにイメージをコピーし、サンドボックス内のファイルシステムはこのサイズまで拡張されます。サンドボックスのディスクをイメージより小さくすることはできません。

## Linux イメージ {#linux-image}

Linux イメージは 2 つのファイルで構成されます。

- `vmlinux` は、デバイスのプロセッサに対応した非圧縮の Linux カーネルです。
- `rootfs.ext4` は、ext4 ファイルシステムが 1 つあり、パーティションテーブルがないディスクイメージです。`/sbin/init` は OwnSand のゲストヘルパーです。

エージェントは以下のディレクトリからこれらのファイルを読み込みます。変数 `OWNSAND_AGENT_LINUX_KERNEL` と `OWNSAND_AGENT_LINUX_ROOTFS` で別のパスを指定できます。

| デバイス | ディレクトリ                                               |
| -------- | ---------------------------------------------------------- |
| Linux    | `/var/lib/ownsand-agent/images/linux/`                     |
| macOS    | `/Library/Application Support/ownsand-agent/images/linux/` |
| Windows  | `C:\ProgramData\ownsand-agent\images\linux\`               |

### イメージをダウンロードする {#download-the-linux-image}

デバイスで次のコマンドを実行します。Windows では、管理者として開いた PowerShell で `.\ownsand-agent.exe image install` を実行します。

```sh
sudo ownsand-agent image install
```

エージェントは、デバイスのプロセッサに合ったイメージをダウンロードして検証し、`Linux base image ready` と出力します。デバイスにすでに Linux イメージがある場合、`ownsand-agent image install` は既存のイメージを保持し、その場でアップグレードはしません。古いイメージを更新する場合（たとえば、Firecracker のディスクのみのスナップショットでゲストファイルシステム凍結のサポートを利用する場合）は、先に古いファイルを置き換えるか削除してください。

このイメージは、Bash、`apt-get`、Git、`curl`、TLS 証明書を含む Debian システムです。このイメージから作成するサンドボックスには、1 GiB 以上のディスクが必要です。

### 小容量イメージをビルドする

スクリプト `build-image.sh` は、Docker を使って両方のファイルをビルドします。Linux、macOS、WSL で実行できます。

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh <amd64|arm64> <output-directory> [size-in-MiB]
```

- ルートファイルシステムのサイズはデフォルトで 256 MiB です。第 3 引数でサイズを変更できます。
- デバイスのアーキテクチャを指定してください。異なるアーキテクチャ向けのビルドも可能ですが、Docker でエミュレーションが必要になり、ビルドに時間がかかります。
- カーネルのソースは `~/.cache/ownsand-kernel` に保存され、次回以降のビルドで再利用されます。`OWNSAND_KERNEL_CACHE` で別のディレクトリを指定できます。

小容量イメージに含まれるのは BusyBox のみです。Bash、パッケージマネージャー、共有ライブラリ、TLS 証明書は含まれていません。共有ライブラリを必要とするプログラムは起動できません。ほとんどの作業には、[大容量の Linux イメージ](/ja/guide/ownsand/larger-linux-image)を使用してください。

### Linux サンドボックスの特徴

以下の特徴は、すべての Linux イメージに共通します。

- コマンドは `root` として実行されます。ゲストヘルパーが init プロセスとなるため、`systemd` とそのサービスは実行されません。必要なサービスは自分でコマンドを実行して起動してください。
- ホスト名は `sandbox` です。
- `/tmp`、`/run`、`/dev/shm` はメモリ上にあります。これらのディレクトリ内のファイルはサンドボックスのメモリを使用し、ディスクのスナップショットには含まれません。
- カーネルのバージョンは 6.18 です。イメージにはロード可能なカーネルモジュールが含まれていないため、Docker などのコンテナエンジンはサンドボックス内で動作しません。

## イメージを置き換える {#replace-an-image}

新しいイメージは、新規のサンドボックスにのみ使用されます。既存のサンドボックス、スナップショット、テンプレートは、それぞれのディスクを保持します。

Linux デバイスで Linux イメージを置き換えるには、新しいファイルを古いファイルと同じディレクトリにコピーしてから、名前を変更します。こうすることで、同時に起動するサンドボックスがコピー途中のファイルを読み込むことを防げます。

```sh
sudo install -m 0600 "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

macOS または Windows イメージを置き換えるには、`ownsand-agent image build` を再度実行します。エージェントは、新しいイメージが一度起動して完成するまで、古いイメージを保持します。ビルドに失敗した場合は、引き続き古いイメージが使用されます。

ある種類のイメージを初めて追加すると、エージェントは再起動なしでその情報を OwnSand に報告します。報告が届くまでは、サンドボックスの作成は `the device has not built the base image` というエラーで失敗します。

## 複数のデバイスで同じイメージを使用する

OwnSand は、要求されたベースイメージがあるデバイスを選択しますが、イメージの内容は比較しません。デバイスごとに Linux イメージが異なる場合、サンドボックスはそのどれからでも起動する可能性があります。

- 同じアーキテクチャのすべてのデバイスに、同じ `vmlinux` と `rootfs.ext4` をコピーします。
- または、準備済みのサンドボックスから[テンプレート](/ja/guide/ownsand/snapshots-and-templates)を作成し、そのスナップショットをエクスポートします。同じオペレーティングシステムとアーキテクチャを使用する他のデバイスは、必要に応じてそのスナップショットをダウンロードします。

## 次のステップ

- [大容量の Linux イメージ](/ja/guide/ownsand/larger-linux-image)：Linux ディストリビューションからイメージをビルドします。
- [スナップショットとテンプレート](/ja/guide/ownsand/snapshots-and-templates)：サンドボックスにツールをインストールし、その結果を保存します。
