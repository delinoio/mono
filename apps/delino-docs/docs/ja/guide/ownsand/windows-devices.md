# Windows デバイス

Windows デバイスは、Hyper-V を使用して Linux サンドボックスと Windows サンドボックスを実行します。

## 要件

| 項目         | 要件                                                                                                         |
| ------------ | ------------------------------------------------------------------------------------------------------------ |
| Windows      | Windows Server、または Windows 11 Pro、Enterprise、Education。Windows 11 Home には Hyper-V がありません      |
| プロセッサ   | x64。Windows on Arm では Windows サンドボックスの実行と Windows イメージのビルドはできません                 |
| Hyper-V      | 有効になっていること                                                                                         |
| 権限         | すべてのエージェントコマンドの実行に管理者権限のプロンプトが必要です。サービスは `SYSTEM` として実行されます |
| ネットワーク | [ファイアウォールの表](/ja/guide/ownsand/networking#firewall)に記載されているホストへのアウトバウンド接続    |

Hyper-V を有効にするには、PowerShell を管理者として開き、エディションに応じたコマンドを実行して、コンピューターを再起動します。

Windows 11 の場合：

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

Windows Server の場合：

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## エージェントのインストール

すべての手順は、管理者として開いた PowerShell で実行します。

1. クイックスタートの[手順 1](/ja/guide/ownsand/quickstart#create-an-organization) と[手順 2](/ja/guide/ownsand/quickstart#link-billing) に従って、組織を選択し、請求先アカウントをリンクします。
2. 最新の[デバイスエージェントのリリース](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)から `ownsand-agent-windows-amd64.exe` と `SHA256SUMS` をダウンロードします。
3. ハッシュ値を `SHA256SUMS` の該当するエントリと比較します。

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. ファイル名を変更し、管理者のみが変更できるフォルダーに移動します。以降の手順では、現在のフォルダーにある `ownsand-agent.exe` を使用します。

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. コンソールで **登録トークン** を開き、**トークンを作成** を選択します。次に、デバイスの登録コマンドを実行し、トークンを貼り付けて Enter キーを押します。

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. 以降のセクションに従って、ベースイメージを 1 つ以上インストールします。
7. サービスをインストールして起動します。

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. `.\ownsand-agent.exe status` でデバイスを確認します。接続状態が `connected` で、`hyper-v` のチェック結果が `passed` になっていることを確認します。
9. コンソールで **デバイス** を開き、デバイスを選択して上限を設定します。

`service install` はエージェントを `C:\Program Files\OwnSand Agent` にコピーします。サービスはこのコピーを実行し、更新時にはこのコピーが置き換えられます。

## Linux ベースイメージの追加

[Delino が提供するイメージ](/ja/guide/ownsand/base-images#download-the-linux-image)を使う場合は、`.\ownsand-agent.exe image install` を実行してください。Windows ベースイメージが必要な場合は、[Windows ベースイメージ](#windows-base-image)に進みます。

シェルスクリプトを使って、小容量のイメージを自分でビルドすることもできます。Docker が利用できる Linux、Mac、または WSL で、アーキテクチャに `amd64` を指定して実行します。

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

次に、`vmlinux` と `rootfs.ext4` をデバイスにコピーします。PowerShell を管理者として開き、2 つのファイルがあるフォルダーに移動して、次のコマンドを実行します。

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

このフォルダーを作成する前に、デバイスを登録してください。登録時に、適切なアクセス権が設定された状態ディレクトリが作成されます。

完全な Linux ディストリビューションを使用するには、[大容量の Linux イメージ](/ja/guide/ownsand/larger-linux-image)を作成します。

## Windows ベースイメージの追加 {#windows-base-image}

エージェントは、x64 用の Windows インストール ISO からイメージをビルドします。ISO はご自身で用意してください。Windows のライセンス条項を遵守する責任は、お客様の組織にあります。Delino は ISO もプロダクトキーも提供しません。

1. Git と Go 1.26 以降がインストールされたコンピューターで、使用しているエージェントのバージョンに対応するソースからゲストヘルパーをビルドします。`bash` シェルで次のコマンドを実行します。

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

完了すると、`Built the Windows base image` と表示されます。実行中のエージェントが新しいイメージを OwnSand に報告するため、エージェントを再起動する必要はありません。

| フラグ           | デフォルト                                                                        | 説明                                                  |
| ---------------- | --------------------------------------------------------------------------------- | ----------------------------------------------------- |
| `--os`           | Windows デバイスでは `windows`                                                    | ゲストオペレーティングシステム                        |
| `--iso`          | なし、必須                                                                        | インストール ISO                                      |
| `--edition`      | `1`                                                                               | ISO 内の Windows エディションのインデックスまたは名前 |
| `--guest-binary` | エージェントと同じフォルダーで `ownsand-guest.exe` を検索し、次に `PATH` 上で検索 | x64 版 Windows 用のゲストヘルパー                     |
| `--disk-gib`     | `32`、最小 `16`                                                                   | イメージディスクのサイズ                              |
| `--cpus`         | `2`                                                                               | ビルド用仮想マシンの vCPU 数                          |
| `--memory-mib`   | `4096`                                                                            | ビルド用仮想マシンのメモリ容量                        |

1 つの ISO に、デスクトップ付きとデスクトップなしなど、複数のエディションが含まれていることがあります。インデックスの一覧を表示するには、ISO をマウントし、そのドライブ文字を使用して次のコマンドを実行します。

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Windows サンドボックスでは、コマンドは `LocalSystem` として実行されます。Windows クライアントエディションのイメージから作成したサンドボックスには、少なくとも 2 vCPU と 4096 MiB のメモリが必要です。

**警告：** このバージョンでは、Windows サンドボックスはネットワークにアクセスできません。必ずコンソールで **ネットワークなし** を選択するか、CLI で `--network none` を使用してください。OwnSand は、アウトバウンドアクセスが有効な Windows サンドボックスを拒否します。

## サービス {#service}

| タスク                   | コマンド                                                     |
| ------------------------ | ------------------------------------------------------------ |
| 起動                     | `sc.exe start ownsand-agent`                                 |
| 停止                     | `sc.exe stop ownsand-agent`                                  |
| ログの確認               | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| エージェントの状態の確認 | `.\ownsand-agent.exe status`                                 |

サービスは Windows の起動時に開始され、障害が発生すると 5 秒後に再起動します。ログを開けない場合は、Windows のアプリケーションイベントログに、ソースを `ownsand-agent` としてエラーを記録します。

**警告：** サービスを停止または再起動すると、デバイス上のすべてのサンドボックスが終了します。計画的な作業を行う前に、[デバイスをドレイン](/ja/guide/ownsand/manage-devices#drain)してください。

## 制限事項

- Linux サンドボックスのディスク容量の上限は 2040 GiB です。
- Hyper-V では、メモリ容量を MiB 単位で偶数にする必要があります。奇数のメモリ容量をリクエストすると、OwnSand はデバイスの上限に対して 1 MiB 多く計上します。
- Windows デバイス上のサンドボックスのスナップショットには、ディスクのみが含まれ、メモリは含まれません。

## 次のステップ

- [デバイスの管理](/ja/guide/ownsand/manage-devices)：上限、更新、削除。
- [スナップショットとテンプレート](/ja/guide/ownsand/snapshots-and-templates)：準備済みのディスクの保存。
