# Windows デバイス

Windows デバイスでは、Hyper-V を使用して Linux サンドボックスと Windows サンドボックスを実行します。

## 要件

| 項目         | 要件                                                                                                                   |
| ------------ | ---------------------------------------------------------------------------------------------------------------------- |
| Windows      | Windows Server、または Windows 11 Pro、Enterprise、Education のいずれか。Windows 11 Home では Hyper-V を利用できません |
| プロセッサー | x64 または Arm64（`amd64` または `arm64`）。Windows サンドボックスと Windows イメージのビルドには x64 が必要です       |
| Hyper-V      | 有効                                                                                                                   |
| 権限         | すべてのエージェントコマンドの実行に管理者権限のプロンプトが必要です。サービスは `SYSTEM` として実行されます           |
| ネットワーク | [ファイアウォールの表](/ja/guide/ownsand/networking#firewall)に記載されているホストへのアウトバウンド接続              |

Hyper-V を有効にするには、管理者として PowerShell を開き、お使いのエディションに対応するコマンドを実行してから、コンピューターを再起動してください。

Windows 11 の場合：

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

Windows Server の場合：

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## エージェントのインストール

すべての手順を、管理者として開いた PowerShell で実行してください。

1. クイックスタートの[ステップ 1](/ja/guide/ownsand/quickstart#create-an-organization) と[ステップ 2](/ja/guide/ownsand/quickstart#link-billing) に従って、組織を選択し、請求先アカウントをリンクします。
2. 最新の[デバイスエージェントのリリース](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)から `ownsand-agent-windows-amd64.exe`（Windows on Arm では `ownsand-agent-windows-arm64.exe`）と `SHA256SUMS` をダウンロードします。
3. ハッシュ値を `SHA256SUMS` の該当するエントリと比較します。Windows on Arm では、この手順と次の手順の `ownsand-agent-windows-amd64.exe` を `ownsand-agent-windows-arm64.exe` に置き換えてください。

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. ファイル名を変更し、管理者のみが変更できるフォルダーにファイルを移動します。以降の手順では、現在のフォルダーにある `ownsand-agent.exe` を使用します。

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. 次のコマンドを実行し、ターミナルは開いたままにします。10 分以内にスマートフォンまたはコンピューターでリンクを開きます。ログインして組織を選択し、デバイス名を確認してから、ターミナルに表示されたコードを入力して登録を承認します。

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. 以降のセクションで説明するベースイメージを少なくとも 1 つインストールします。
7. サービスをインストールして起動します。

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. `.\ownsand-agent.exe status` でデバイスの状態を確認します。接続状態が `connected`、`hyper-v` のチェック結果が `passed` になっていることを確認してください。
9. コンソールで **デバイス** を開き、対象のデバイスを選択して上限を設定します。

`service install` は、復旧ランチャー（`ownsand-service.exe`）とバージョン付きのエージェントコピーを `C:\Program Files\OwnSand Agent` にインストールします。サービスはこのランチャーを起動し、更新時にはエージェントのペイロードが置き換えられます。

## Linux ベースイメージの追加

[Delino が提供するイメージ](/ja/guide/ownsand/base-images#download-the-linux-image)を使用するには、`.\ownsand-agent.exe image install` を実行し、必要に応じて [Windows ベースイメージ](#windows-base-image)のセクションに進んでください。

シェルスクリプトで小さなイメージをビルドすることもできます。Linux、Mac、または WSL で Docker を使用し、アーキテクチャに `amd64`（Windows on Arm では `arm64`）を指定して実行してください。

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

次に、`vmlinux` と `rootfs.ext4` をデバイスにコピーします。管理者として PowerShell を開き、2 つのファイルがあるフォルダーに移動して、以下のコマンドを実行してください。

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

デバイスの登録時に適切なアクセス権を持つ状態ディレクトリが作成されるため、このフォルダーを作成する前にデバイスを登録してください。

フル機能の Linux ディストリビューションを使用するには、[より大きな Linux イメージ](/ja/guide/ownsand/larger-linux-image)を作成してください。

## Windows ベースイメージの追加 {#windows-base-image}

エージェントは x64 用の Windows インストール ISO からイメージをビルドします。ISO はご自身で用意してください。Windows のライセンス条項を遵守する責任は、お客様の組織にあります。Delino は ISO やプロダクトキーを提供していません。

1. Git と Go 1.26.1 以降がインストールされているコンピューターで、お使いのエージェントのバージョンに対応するソースコードからゲストヘルパーをビルドします。`bash` シェルで以下のコマンドを実行してください。

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. `ownsand-guest.exe` をエージェントのフォルダーにコピーします。
3. イメージをビルドします。

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

完了すると、コマンドは `Built the Windows base image` と表示します。実行中のエージェントが新しいイメージを OwnSand に報告します。エージェントを再起動する必要はありません。

| フラグ           | デフォルト                                                                      | 説明                                                  |
| ---------------- | ------------------------------------------------------------------------------- | ----------------------------------------------------- |
| `--os`           | Windows デバイスでは `windows`                                                  | ゲスト OS                                             |
| `--iso`          | なし、必須                                                                      | インストール ISO                                      |
| `--edition`      | `1`                                                                             | ISO 内の Windows エディションのインデックスまたは名前 |
| `--guest-binary` | エージェントと同じフォルダーで `ownsand-guest.exe` を検索し、次に `PATH` を検索 | x64 版 Windows 用のゲストヘルパー                     |
| `--disk-gib`     | `32`、最小 `16`                                                                 | イメージのディスクサイズ                              |
| `--cpus`         | `2`                                                                             | ビルド用仮想マシンの vCPU 数                          |
| `--memory-mib`   | `4096`                                                                          | ビルド用仮想マシンのメモリ容量                        |

1 つの ISO に、デスクトップ環境のあるエディションとないエディションなど、複数のエディションが含まれている場合があります。インデックスを一覧表示するには、ISO をマウントし、そのドライブ文字を指定して以下のコマンドを実行してください。

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Windows サンドボックスでは、コマンドは `LocalSystem` として実行されます。Windows のクライアントエディションのイメージから作成したサンドボックスには、少なくとも 2 個の vCPU と 4096 MiB のメモリが必要です。

**警告：** このバージョンでは、Windows サンドボックスはネットワークにアクセスできません。コンソールの **サンドボックスを作成** フォームでは、Windows ベースイメージと Windows スナップショットに対して **ネットワークなし** が選択されます。Windows サンドボックスから作成したテンプレートでは、**ネットワークなし** を自分で選択してください。CLI では `--network none` を使用してください。OwnSand はアウトバウンドアクセスが有効な Windows サンドボックスを拒否します。

## サービス {#service}

| タスク                   | コマンド                                                     |
| ------------------------ | ------------------------------------------------------------ |
| 起動                     | `sc.exe start ownsand-agent`                                 |
| 停止                     | `sc.exe stop ownsand-agent`                                  |
| ログの確認               | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| エージェントの状態の確認 | `.\ownsand-agent.exe status`                                 |

サービスは Windows の起動時に開始され、障害が発生すると 5 秒後に再起動します。ログを開けない場合は、Windows のアプリケーションイベントログに、ソースを `ownsand-agent` としてエラーを記録します。

**警告：** デフォルトでは、サービスを停止または再起動すると、[一時停止中のサンドボックス](/ja/guide/ownsand/sandboxes#pause)を含め、デバイス上のすべてのサンドボックスが終了します。計画的な作業を行う前に、[デバイスをドレイン](/ja/guide/ownsand/manage-devices#drain)してください。

## 制限事項

- Linux サンドボックスのディスク容量の上限は 2040 GiB です。
- Hyper-V では、メモリ容量を MiB 単位で偶数にする必要があります。奇数のメモリ容量を要求すると、OwnSand は要求量に 1 MiB を加えた容量をデバイスの上限に対して計上します。
- Windows デバイス上のサンドボックスのスナップショットには、ディスクのみが含まれ、メモリは含まれません。

## 次のステップ

- [デバイスの管理](/ja/guide/ownsand/manage-devices)：上限、更新、削除について説明します。
- [スナップショットとテンプレート](/ja/guide/ownsand/snapshots-and-templates)：準備済みのディスクを保存する方法を説明します。
