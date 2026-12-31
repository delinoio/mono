# Go SDK

Go パッケージ `github.com/delinoio/mono/go/sandrun` を使うと、Go プログラムから[開発セッション](/ja/guide/sandrun/dev-sessions)を利用できます。CLI と同じ機能があり、セッションの作成、待機、ファイルのコピー、コマンドの実行、結果のダウンロードができます。

このバージョンでは、SandRun の npm パッケージは提供されていません。

## インストール

Go 1.26.1 以降が必要です。

```sh
go get github.com/delinoio/mono/go/sandrun
```

このパッケージにはバージョンタグがありません。`go get` は最新のコミットを選択し、その正確なバージョン（例：`v0.0.0-20261225032732-2846e2f89c48`）を `go.mod` に書き込みます。`go get` を再度実行するまで、ビルドは変わりません。新しいコミットには互換性のない変更が含まれることがあるため、更新後はプログラムをテストしてください。

`Sync` を使うには、プログラムを実行するコンピューターに `git` も必要です。

## 認証情報

`APIKey` に[個人用 API キー](/ja/guide/sandrun/organization)を設定します。このキーは、1 つの組織の開発セッションで使用できます。ランナープロファイル用のサービスなど、クライアントの他のサービスでは、このキーは `permission_denied` エラーで拒否されます。

## 使用例

このプログラムは、プロファイル `linux-dev` を使ってセッションを作成し、現在のディレクトリをコピーしてテストを実行した後、ディレクトリ `dist` をダウンロードします。キーと組織 ID は環境変数から読み取ります。

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	org := os.Getenv("SANDRUN_ORG")
	client, err := sandrun.New(sandrun.Options{APIKey: os.Getenv("SANDRUN_API_KEY")})
	if err != nil {
		return err
	}

	profileID := ""
	for p, err := range client.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org}) {
		if err != nil {
			return err
		}
		if p.GetName() == "linux-dev" {
			profileID = p.GetRunnerProfileId()
		}
	}
	if profileID == "" {
		return fmt.Errorf("no dev session profile has the name linux-dev")
	}

	created, err := client.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId:  org,
		RunnerProfileId: profileID,
		Label:           "go-sdk",
	}))
	if err != nil {
		return err
	}
	id := created.Msg.GetDevSession().GetDevSessionId()
	defer client.DevSessions().DeleteDevSession(context.WithoutCancel(ctx), connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{
		OrganizationId: org,
		DevSessionId:   id,
	}))

	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	session, err := client.WaitDevSession(waitCtx, sandrun.WaitDevSessionParams{OrganizationID: org, DevSessionID: id})
	if err != nil {
		return err
	}
	if session.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		return fmt.Errorf("the session ended: %s", session.GetEndReason())
	}

	if _, err := client.Sync(ctx, sandrun.SyncParams{OrganizationID: org, DevSessionID: id, LocalDir: "."}); err != nil {
		return err
	}

	result, err := client.Exec(ctx, sandrun.ExecParams{
		OrganizationID: org,
		DevSessionID:   id,
		Command:        []string{"make", "test"},
		OnEvent: func(event sandrun.ExecEvent) error {
			switch event.Kind {
			case sandrun.ExecEventStdout:
				_, err := os.Stdout.Write(event.Data)
				return err
			case sandrun.ExecEventStderr:
				_, err := os.Stderr.Write(event.Data)
				return err
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if result.ExitCode == nil || *result.ExitCode != 0 {
		return fmt.Errorf("the tests did not pass: %s", result.Kind)
	}

	_, err = client.Download(ctx, sandrun.DownloadParams{OrganizationID: org, DevSessionID: id, GuestPath: "dist", LocalPath: "dist-linux"})
	return err
}
```

インポートを追加した後、`go mod tidy` を実行してください。

## 関数

| 関数                                                    | 用途                                                                                                                                                    |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `sandrun.New(Options)`                                  | クライアントを作成します。`APIKey` を設定してください。`Logger` にはデバッグメッセージ用の `slog` ロガーを指定できます。                                |
| `client.DevSessions()`                                  | `CreateDevSession` や `DeleteDevSession` など、開発セッションに関するすべての呼び出しを備えた自動生成クライアントを返します。                           |
| `client.AllDevSessionProfiles`, `client.AllDevSessions` | リストの全ページを順に処理します。                                                                                                                      |
| `client.WaitDevSession`                                 | セッションが実行状態になるか終了するまで待機します。`Interval` を設定しない限り、2 秒ごとに状態を問い合わせます。コンテキストに期限を設定してください。 |
| `client.Sync`                                           | Git の作業ツリーをワークスペースにコピーします。                                                                                                        |
| `client.Exec`                                           | コマンドを実行し、出力を `OnEvent` に送信して結果を返します。                                                                                           |
| `client.AttachExec`                                     | 指定した位置からコマンドの出力の読み取りを再開します。                                                                                                  |
| `client.Download`                                       | ファイルまたはディレクトリをローカルパスにコピーし、そのパスの既存の内容を置き換えます。                                                                |

すべての型とフィールドは[パッケージドキュメント](https://pkg.go.dev/github.com/delinoio/mono/go/sandrun)に記載されています。

## 結果とエラー

- `Exec` がエラーを返すのは、結果を取得できない場合だけです。コマンドが失敗してもエラーは返されません。結果の `Kind` と `ExitCode` を確認してください。
- 出力の一部が失われた場合、`ExecResult.Incomplete` は true になります。
- 接続が切れると、`Exec` は再接続し、正しい位置から読み取りを再開します。再開できない場合は、`ExecID` と `AttachExec` に必要な位置情報を含む `*sandrun.ExecStreamError` を返します。コマンドはセッション内で引き続き実行されている可能性があります。
- サーバーから返されるエラーにはコードがあります。`connect.CodeOf(err)` で取得できます。たとえば、セッションが実行状態にない場合は `connect.CodeFailedPrecondition` です。
- `sandrun.ErrSyncLocked` と `sandrun.ErrNotGitWorkTree` で、`Sync` の一般的なエラーを識別できます。`*sandrun.LimitError` には、サイズが大きすぎるファイルの一覧が含まれます。
- 結果が不明な `CreateDevSession` を再試行するには、最初の呼び出しで `ClientRequestId` に UUID v7 を設定し、同じプロファイルとラベルで同じ値を再利用してください。再試行では新しいセッションは作成されず、最初のセッションが返されます。

コンテキストが終了すると、`Exec` は読み取りを停止しますが、コマンドはセッション内で実行を続けます。コマンドを停止するには、`Timeout` を設定するか、セッションを削除してください。

## 次のステップ

- [開発セッション](/ja/guide/sandrun/dev-sessions)では、ファイルとコマンドに関するルールと制限について説明しています。
