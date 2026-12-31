# Go SDK

通过 Go 包 `github.com/delinoio/mono/go/sandrun`，您可以在 Go 程序中使用[开发会话](/zh-Hans/guide/sandrun/dev-sessions)。它提供与 CLI 相同的功能：创建会话、等待、复制文件、运行命令和下载结果。

此版本的 SandRun 不提供 npm 包。

## 安装

您需要 Go 1.26.1 或更高版本。

```sh
go get github.com/delinoio/mono/go/sandrun
```

该包没有版本标签。`go get` 会选择最新的提交，并将其确切版本写入您的 `go.mod`，例如 `v0.0.0-20261225032732-2846e2f89c48`。在您再次运行 `go get` 之前，构建所用的版本不会改变。较新的提交可能包含不兼容的更改，因此请在更新后测试您的程序。

`Sync` 还要求运行程序的计算机上安装了 `git`。

## 凭据

将 `APIKey` 设为[个人 API 密钥](/zh-Hans/guide/sandrun/organization)。该密钥可用于一个组织内的开发会话。客户端的其他服务（例如运行器配置服务）会拒绝该密钥，并返回 `permission_denied`。

## 示例

此程序使用 `linux-dev` 配置创建会话，复制当前目录，运行测试，然后下载 `dist` 目录。它从环境变量中读取密钥和组织 ID。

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

添加导入语句后，运行 `go mod tidy`。

## 函数

| 函数                                                    | 用途                                                                                             |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------ |
| `sandrun.New(Options)`                                  | 创建客户端。请设置 `APIKey`。`Logger` 接受用于记录调试消息的 `slog` 日志记录器。                 |
| `client.DevSessions()`                                  | 返回自动生成的客户端，提供开发会话的所有调用方法，例如 `CreateDevSession` 和 `DeleteDevSession`  |
| `client.AllDevSessionProfiles`、`client.AllDevSessions` | 遍历列表的所有分页                                                                               |
| `client.WaitDevSession`                                 | 等待会话开始运行或结束。默认每 2 秒查询一次，除非您设置了 `Interval`。请在上下文中设置截止时间。 |
| `client.Sync`                                           | 将 Git 工作树复制到工作区                                                                        |
| `client.Exec`                                           | 运行命令，将输出发送给 `OnEvent` 并返回结果                                                      |
| `client.AttachExec`                                     | 从指定位置继续读取命令的输出                                                                     |
| `client.Download`                                       | 将文件或目录复制到本地路径，并替换该路径下原有的文件或目录                                       |

[包文档](https://pkg.go.dev/github.com/delinoio/mono/go/sandrun)列出了所有类型和字段。

## 结果和错误

- `Exec` 仅在无法取得结果时返回错误。命令失败不会产生错误，因此请检查结果中的 `Kind` 和 `ExitCode`。
- 如果丢失了部分输出，`ExecResult.Incomplete` 为 true。
- 如果连接中断，`Exec` 会重新连接并从正确的位置继续读取。如果无法继续，它会返回一个 `*sandrun.ExecStreamError`，其中包含 `ExecID` 和供 `AttachExec` 使用的位置信息。命令可能仍在会话中运行。
- 服务器返回的错误带有错误码。使用 `connect.CodeOf(err)` 读取错误码，例如，会话未运行时的错误码为 `connect.CodeFailedPrecondition`。
- `sandrun.ErrSyncLocked` 和 `sandrun.ErrNotGitWorkTree` 用于识别 `Sync` 的常见错误。`*sandrun.LimitError` 会列出过大的文件。
- 如果要在结果不确定时重试 `CreateDevSession`，请在首次调用时将 `ClientRequestId` 设为一个 UUID v7，并在重试时使用相同的 ID、配置和标签。重试会返回最初创建的会话，而不会另建会话。

上下文结束时，`Exec` 会停止读取，但命令会继续在会话中运行。要停止命令，请设置 `Timeout` 或删除会话。

## 后续步骤

- [开发会话](/zh-Hans/guide/sandrun/dev-sessions)介绍了文件和命令的规则与限制。
