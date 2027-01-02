# Go パッケージ

Go プログラムからは、`byoa` コマンドを使わずにエージェントを直接実行できます。パッケージは `github.com/delinoio/mono` モジュールに含まれています。

| パッケージ                                       | 内容                                                                 |
| ------------------------------------------------ | -------------------------------------------------------------------- |
| `github.com/delinoio/mono/go/byoa/agent`         | `Driver` インターフェース、1 回の実行を表す `Execution` 型、エラー型 |
| `github.com/delinoio/mono/go/byoa/codex`         | Codex のドライバー                                                   |
| `github.com/delinoio/mono/go/byoa/claude`        | Claude Code のドライバー                                             |
| `github.com/delinoio/mono/go/byoa/acp`           | Grok Build、Antigravity CLI、OpenCode のドライバー                   |
| `github.com/delinoio/mono/go/byoa/serve`         | プロトコルのサーバーとそのポリシー                                   |
| `github.com/delinoio/mono/protos/delino/byoa/v1` | メッセージ（パッケージ名は `byoav1`）                                |

## インストール

このモジュールには Go で使用できるバージョンタグがありません。リリースのコミットを使用してください。以下は `byoa@0.3.2` のコミットです。

```sh
go get github.com/delinoio/mono/go/byoa/claude@46f9caaa01c29c64052b8c560be0f93e418ba8a5
```

Go 1.26.1 以降が必要です。以降のコミットでパッケージが予告なく変更される可能性があるため、更新する前に変更内容を確認してください。

## エージェントの実行

次のプログラムは、現在のディレクトリで Claude Code を使って 1 つのプロンプトを実行し、回答を表示して、すべての権限リクエストを拒否します。

```go
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"

	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/claude"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, agent.ProtoError(err).GetCode(), err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	directory, err := os.Getwd()
	if err != nil {
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	driver := claude.New("", log)
	defer driver.Close()

	var execution *agent.Execution
	execution = agent.NewExecution(driver, agent.RunRequest{
		Prompt:    "Explain this repository",
		Directory: directory,
	}, func(event *byoav1.RunEvent) {
		if chunk := event.GetMessageChunk(); chunk != nil {
			fmt.Print(chunk.GetText())
		}
		if request := event.GetPermissionRequest(); request != nil {
			go reject(execution, request)
		}
	})
	outcome, err := execution.Run(ctx)
	if err != nil {
		return err
	}
	fmt.Println("\n" + outcome.String())
	return nil
}

func reject(execution *agent.Execution, request *byoav1.PermissionRequest) {
	for _, option := range request.GetOptions() {
		if option.GetKind() == byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE {
			_ = execution.Answer(request.GetPermissionRequestId(), option.GetOptionId())
			return
		}
	}
}
```

- `claude.New` の第 1 引数は実行ファイルの絶対パスです。空の場合、ドライバーが[プログラムを検索します](/ja/guide/byoa/agents#search)。
- その他のドライバーは `codex.New`、`acp.NewGrok`、`acp.NewAntigravity`、`acp.NewOpenCode` です。引数はすべて同じです。
- イベントを処理する関数は、イベントを順番に 1 つずつ受け取ります。この関数から `Execution` のメソッドを呼び出してはいけないため、この例では別のゴルーチンで応答しています。
- 実行を停止するには、コンテキストをキャンセルします。すると `Run` は `context.Canceled` を返します。
- ドライバーが不要になったら、そのドライバーの `Close` を呼び出してください。エージェントのプロセスが停止します。

## RunRequest

| フィールド                  | 意味                                                                                                          |
| --------------------------- | ------------------------------------------------------------------------------------------------------------- |
| `Prompt`                    | プロンプト。                                                                                                  |
| `Directory`                 | シンボリックリンクを含まない絶対パス。ユーザーが指定したパスには `filepath.EvalSymlinks` を使用してください。 |
| `AutoApprove`               | エージェントが確認を求めずに操作を実行します。                                                                |
| `AllowCodexPersistentRules` | Codex のコマンドの接頭辞を恒久的に承認する選択肢を表示します。 デフォルトは `false` です。                    |
| `SessionID`                 | セッションを再開します。空の場合は新しいセッションを開始します。                                              |
| `Model`                     | エージェントのモデル。空の場合はデフォルトのモデルが選択されます。                                            |

**警告:** ドライバーはポリシーをチェックしません。どのディレクトリを許可するかは、プログラム側で決める必要があります。セッション ID やモデルを外部から受け取る場合は、エージェントの引数として渡されるため、セッション ID は `agent.ValidSessionID` で、モデルは `agent.ValidIdentifier` で検証してください。

## ステータスとログイン

- `driver.Status(ctx)` は[エージェントのステータス](/ja/guide/byoa/protocol#agent-status)を返します。
- `driver.Login(ctx, method, progress)` はエージェントのログインを開始し、完了するまで待機します。`progress` 関数はページまたはコードを受け取るので、それをユーザーに表示してください。Claude Code と OpenCode ではユーザーがエージェント自体でログインするため、これらのドライバーはエラーを返します。
- `driver.Logout(ctx)` は、すべてのプログラムでエージェントをログアウトさせます。

## エラー

ドライバーのエラーは、`Code`、`Message`、`RetryTime` を持つ `*agent.Error` 型です。`agent.ProtoError(err)` は各エラーをプロトコルのエラーメッセージ型に変換し、不明なエラーのテキストを非表示にします。[すべてのエラーコード](/ja/guide/byoa/troubleshooting#error-codes)を参照してください。

## 次のステップ

- [実行と権限](/ja/guide/byoa/runs)では、実行時の動作について説明します。
- [プロトコルとトランスポート](/ja/guide/byoa/protocol)では、イベントについて説明します。
