# Go SDK

Go SDK を使うと、Go プログラムで CLI と同じ機能を利用できます。サンドボックスの作成、コマンドの実行、ファイルのコピー、デバイスとスナップショットの情報の取得ができます。ライセンスは Apache License 2.0 です。

ソースリポジトリには TypeScript SDK もありますが、このバージョンでは npm に公開されていません。

## インストール {#install}

Go 1.26.1 以降が必要です。

```sh
mkdir sandbox-example
cd sandbox-example
go mod init example.com/sandbox-example
go get github.com/delinoio/mono/go/ownsand
```

SDK にはバージョンタグがありません。`go get` はリポジトリの最新のコミットを選択し、`v0.0.0-<date>-<commit>` のようなバージョンとして `go.mod` に書き込みます。以降のビルドでは同じコミットが使われます。更新するには `go get` を再度実行し、更新のたびにプログラムをテストしてください。SDK はコミット間でのインターフェースの安定性を保証していません。

## クライアントの作成 {#client}

```go
client, err := ownsand.New(ownsand.Options{})
```

オプションを指定しない場合、クライアントは `OWNSAND_API_KEY` から API キーを、`OWNSAND_ORG` から組織 ID を読み取ります。認証情報がない場合は `New` が `ownsand.ErrNoCredential` を返し、組織が必要な呼び出しで組織 ID がない場合は `ownsand.ErrNoOrganization` が返されます。

| オプション       | デフォルト                      | 説明                                                                         |
| ---------------- | ------------------------------- | ---------------------------------------------------------------------------- |
| `APIKey`         | `OWNSAND_API_KEY`               | 組織または個人用の API キー                                                  |
| `OrganizationID` | `OWNSAND_ORG`                   | すべての呼び出しで使用する組織                                               |
| `Transport`      | `ownsand.TransportAuto`         | `TransportAuto`、`TransportPeerToPeer`、`TransportRelay` のいずれか          |
| `Logger`         | ログなし                        | `*slog.Logger`。認証情報、コマンド、ファイルの内容が渡されることはありません |
| `HTTPClient`     | SDK のクライアント              | 独自の `*http.Client`                                                        |
| `BaseURL`        | `https://ownsand.api.delino.io` | OwnSand API のアドレス                                                       |

クライアントは並行して安全に使用できます。プログラムごとに 1 つ作成してください。

SDK は `OWNSAND_TRANSPORT` を読み取りません。読み取るのは CLI だけです。

## 完全なサンプル {#example}

このプログラムは、サンドボックスを作成し、ファイルを書き込み、コマンドを実行してから、サンドボックスを削除します。Linux ベースイメージのあるデバイスが必要です。

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	client, err := ownsand.New(ownsand.Options{})
	if err != nil {
		return err
	}

	sb, err := client.CreateSandbox(ctx, ownsand.CreateSandboxParams{
		BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX,
		Resources: ownsand.Resources{VCPUCount: 2, MemoryMiB: 2048, DiskGiB: 10},
		IdleTTL:   30 * time.Minute,
		MaxTTL:    8 * time.Hour,
		Labels:    map[string]string{"purpose": "example"},
	})
	if err != nil {
		return err
	}
	defer sb.Close()
	defer func() {
		if _, err := sb.Delete(context.WithoutCancel(ctx)); err != nil {
			log.Printf("delete sandbox %s: %v", sb.ID(), err)
		}
	}()

	info, err := sb.WaitStable(ctx)
	if err != nil {
		return err
	}
	if info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		return fmt.Errorf("sandbox is %s (%s)", info.GetState(), info.GetEndReason())
	}

	if _, err := sb.WriteFile(ctx, "/tmp/notes.txt", strings.NewReader("hello\n"), ownsand.WriteOptions{Mode: 0o600}); err != nil {
		return err
	}
	result, err := sb.Exec(ctx, ownsand.ExecParams{
		Command: []string{"/bin/sh", "-c", "cat /tmp/notes.txt; uname -m"},
		Timeout: time.Minute,
		OnEvent: func(ev ownsand.ExecEvent) error {
			switch ev.Kind {
			case ownsand.ExecEventStdout:
				_, err := os.Stdout.Write(ev.Data)
				return err
			case ownsand.ExecEventStderr:
				_, err := os.Stderr.Write(ev.Data)
				return err
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if result.Kind != ownsand.ExecResultExited || result.ExitCode == nil || *result.ExitCode != 0 {
		return fmt.Errorf("the command did not succeed: %+v", result)
	}
	return nil
}
```

これを `main.go` として保存します。次に `OWNSAND_API_KEY` と `OWNSAND_ORG` を設定し、以下を実行します。

```sh
go mod tidy
go run .
```

プログラムは `hello` とサンドボックスのアーキテクチャを出力します。

## サンドボックス {#sandboxes}

`CreateSandbox` はパラメータを検証し、リクエストを送信して、ハンドルを返します。ネットワーク上で応答が失われた場合は、同じリクエスト ID で最長 60 秒間再試行するため、サンドボックスが重複して作成されることはありません。

- サンドボックスを使用する前に `WaitStable` を呼び出してください。サンドボックスが実行中、一時停止、失敗、削除済みのいずれかの状態になると処理が戻ります。このメソッド自体には時間制限がないため、期限を設定したコンテキストを使用してください。
- `MaxTTL` を指定しない場合、または 0 に設定した場合、サンドボックスの[存続期間に上限はありません](/ja/guide/ownsand/sandboxes#no-maximum-ttl)。`IdleTTL` は常に必須です。
- 必ず状態を `SANDBOX_STATE_RUNNING` と比較してください。サンドボックスが失敗状態になっても、`WaitStable` はエラーを返しません。
- 容量が一時的に不足している場合にリクエストをキューに入れるには、`CreateSandboxParams` で `Priority` と `MaxQueueWait` を設定します。対応する `CreateWarmPoolRequest` を作成するには、`CreateSandboxParams.WarmPoolRequest` を呼び出します。
- `client.Sandbox("", sandboxID)` は既存のサンドボックスに対して `(*Sandbox, error)` を返します。
- `Pause`、`Resume`、`Snapshot`、`Get`、`Delete` はハンドルのメソッドです。
- `Close` はデバイスへの接続を閉じます。サンドボックスの削除やコマンドの停止は行いません。

1 つのハンドルで複数のコマンドやファイル操作を同時に実行できます。

## コマンド {#commands}

`Exec` はコマンドが終了すると処理を返します。`OnEvent` はコマンドの実行中に出力を受け取ります。

| `result.Kind`            | 説明                                                                                   |
| ------------------------ | -------------------------------------------------------------------------------------- |
| `ExecResultExited`       | コマンドが終了しました。`ExitCode` または `Signal` と、`TimedOut` を確認してください   |
| `ExecResultFailed`       | コマンドを開始できませんでした。`FailureReason` と `FailureMessage` を確認してください |
| `ExecResultSandboxEnded` | サンドボックスが先に終了しました。`EndReason` を確認してください                       |

- 0 以外の終了コードはエラーではなく、実行結果として返されます。
- `Incomplete` が true の場合、出力の一部が失われています。
- コンテキストをキャンセルした場合や `OnEvent` がエラーを返した場合、`Exec` は終了しますが、コマンドはサンドボックス内で実行され続けます。コマンドを停止するには `Timeout` を使用してください。
- サンドボックスが一時停止中の場合、`Exec` は、サンドボックスが再開されるか、コンテキストが終了するか、サンドボックスが終了するまで待機します。まだ終了していないコマンドに対する `AttachExec` も同様です。待機の開始を知るには `OnPaused` を設定してください。

別のプロセスからコマンドの処理を引き継ぐには、`ExecID` にバージョン 7 の UUID を設定し、その UUID を保存しておきます。次に、この ID と受信済みのバイト数を指定して `AttachExec` を呼び出します。デバイスはコマンドの終了後 10 分間、実行結果と各出力ストリームの末尾 8 MiB を保持します。

## ファイル {#files}

| メソッド         | 用途                                                                                                        |
| ---------------- | ----------------------------------------------------------------------------------------------------------- |
| `WriteFile`      | `io.Reader` からファイルに書き込みます。`WriteOptions.Mode` でアクセス権を設定します（デフォルトは `0644`） |
| `WriteFileBytes` | `[]byte` をファイルに書き込みます                                                                           |
| `ReadFile`       | ファイルを読み取って `io.Writer` に書き込み、ファイルサイズを返します                                       |
| `ReadFileBytes`  | ファイルをメモリに読み込みます                                                                              |
| `ReadFileFrom`   | 指定したオフセット（`FileReadParams`）からファイルをストリーミングし、再開可能な読み取りに対応します        |
| `OpenFileWrite`  | 再開可能なストリーミング書き込み用のチャンク単位の `*FileWrite` ハンドル（`FileWriteParams`）を開きます     |

パスの規則は [CLI](/ja/guide/ownsand/commands-and-files#copy-files) と同じです。

## その他のリソース {#services}

クライアントからは、各グループの API 呼び出しも利用できます。リクエストとレスポンスは `github.com/delinoio/mono/protos/delino/ownsand/v1` パッケージに定義されています。

| メソッド                 | リソース                                   | API キー             |
| ------------------------ | ------------------------------------------ | -------------------- |
| `client.Sandboxes()`     | サンドボックス                             | 使用可能             |
| `client.WarmPools()`     | ウォームプール                             | 使用可能             |
| `client.Snapshots()`     | スナップショットとテンプレート             | 使用可能             |
| `client.Devices()`       | デバイスとエージェントのバージョンポリシー | 読み取り専用         |
| `client.Billing()`       | 請求状況                                   | `GetStatus` のみ     |
| `client.Organizations()` | 組織                                       | 不可（ユーザーのみ） |
| `client.APIKeys()`       | 組織の API キー                            | 不可（ユーザーのみ） |
| `client.DataPath()`      | カスタムデータパスのシグナリングとリレー   | 使用可能             |

次の例では、デバイス一覧のすべてのページを取得します。

```go
var pageToken string
for {
	res, err := client.Devices().List(ctx, &ownsandv1.ListDevicesRequest{PageToken: pageToken})
	if err != nil {
		return err
	}
	for _, d := range res.GetDevices() {
		fmt.Println(d.GetDeviceId(), d.GetName(), d.GetState())
	}
	if pageToken = res.GetNextPageToken(); pageToken == "" {
		break
	}
}
```

## エラー {#errors}

API エラーは Connect エラーです。`connectrpc.com/connect` の `connect.CodeOf` でエラーコードを取得できます。

```go
var dp *ownsand.DataPathError
switch {
case ownsand.IsBillingError(err):
	// Billing blocks the call. A person must correct it.
case errors.As(err, &dp):
	// The connection to the sandbox failed. The command may have run.
case connect.CodeOf(err) == connect.CodeUnavailable:
	// Temporary: no device is free, or the device is offline. Try again later.
default:
	// The same request would fail again.
}
```

- `github.com/delinoio/mono/go/ownsand/validate` の `validate.IsValidationError(err)` は、パラメータが不正な場合に true を返します。この場合、SDK はリクエストを送信していません。
- `DataPathError` が発生した場合は、コマンドを再実行する前に状況を確認してください。`OutcomeUnknown` が true の場合、SDK はコマンドが終了したかどうかを判定できません。
- 各メッセージの意味については、[トラブルシューティング](/ja/guide/ownsand/troubleshooting)を参照してください。

## 次のステップ

- [コマンドとファイル](/ja/guide/ownsand/commands-and-files)：コマンドの動作と制限。
- [ネットワーク](/ja/guide/ownsand/networking)：直接接続とリレー。
