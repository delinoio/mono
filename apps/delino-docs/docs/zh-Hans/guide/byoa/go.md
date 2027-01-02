# Go 包

Go 程序可以直接运行智能体，无需使用 `byoa` 命令。这些包位于 `github.com/delinoio/mono` 模块中。

| 包                                               | 内容                                                       |
| ------------------------------------------------ | ---------------------------------------------------------- |
| `github.com/delinoio/mono/go/byoa/agent`         | `Driver` 接口、表示单次运行的 `Execution` 类型以及错误类型 |
| `github.com/delinoio/mono/go/byoa/codex`         | Codex 驱动程序                                             |
| `github.com/delinoio/mono/go/byoa/claude`        | Claude Code 驱动程序                                       |
| `github.com/delinoio/mono/go/byoa/acp`           | Grok Build、Antigravity CLI 和 OpenCode 驱动程序           |
| `github.com/delinoio/mono/go/byoa/serve`         | 协议服务器及其策略                                         |
| `github.com/delinoio/mono/protos/delino/byoa/v1` | 消息，包名为 `byoav1`                                      |

## 安装

该模块没有 Go 可用的版本标签。请使用发布版本对应的提交。以下是 `byoa@0.3.2` 对应的提交：

```sh
go get github.com/delinoio/mono/go/byoa/claude@46f9caaa01c29c64052b8c560be0f93e418ba8a5
```

需要 Go 1.26.1 或更高版本。这些包可能会在后续提交中发生变更，恕不另行通知，因此请在更新前查看变更内容。

## 运行智能体

以下程序在当前目录中使用 Claude Code 运行一条提示词，打印回答并拒绝所有权限请求：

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

- `claude.New` 的第一个参数是可执行文件的绝对路径。如果该参数为空，驱动程序会[搜索该程序](/zh-Hans/guide/byoa/agents#search)。
- 其他驱动程序的构造函数为 `codex.New`、`acp.NewGrok`、`acp.NewAntigravity` 和 `acp.NewOpenCode`。它们的参数相同。
- 事件处理函数按顺序接收事件，每次接收一个。该函数不得调用 `Execution` 的方法，因此示例在另一个 goroutine 中响应请求。
- 取消上下文即可停止运行。此时 `Run` 会返回 `context.Canceled`。
- 不再需要驱动程序时，请调用其 `Close` 方法。该方法会停止智能体的进程。

## RunRequest

| 字段                        | 含义                                                                         |
| --------------------------- | ---------------------------------------------------------------------------- |
| `Prompt`                    | 提示词。                                                                     |
| `Directory`                 | 不含符号链接的绝对路径。对于用户提供的路径，请使用 `filepath.EvalSymlinks`。 |
| `AutoApprove`               | 智能体执行操作时不再询问。                                                   |
| `AllowCodexPersistentRules` | 提供永久批准 Codex 命令前缀的选项。 默认值为 `false`。                       |
| `SessionID`                 | 继续已有会话。留空则启动新会话。                                             |
| `Model`                     | 智能体使用的模型。留空则选择默认模型。                                       |

**警告：** 驱动程序不会检查策略。您的程序必须自行决定允许访问哪些目录。如果会话 ID 或模型来自外部，请使用 `agent.ValidSessionID` 检查会话 ID，使用 `agent.ValidIdentifier` 检查模型，因为它们会作为参数传递给智能体。

## 状态和登录

- `driver.Status(ctx)` 返回[智能体状态](/zh-Hans/guide/byoa/protocol#agent-status)。
- `driver.Login(ctx, method, progress)` 启动智能体的登录流程并等待其结束。`progress` 函数会接收需要向用户展示的页面或代码。Claude Code 和 OpenCode 驱动程序会返回错误，因为用户需要通过智能体本身登录。
- `driver.Logout(ctx)` 会在所有程序中退出该智能体的登录。

## 错误

驱动程序返回的错误类型为 `*agent.Error`，包含 `Code`、`Message` 和 `RetryTime`。`agent.ProtoError(err)` 会将每个错误转换为协议的错误消息类型，并隐藏未知错误的文本。请参阅[所有错误代码](/zh-Hans/guide/byoa/troubleshooting#error-codes)。

## 后续步骤

- [运行与权限](/zh-Hans/guide/byoa/runs)介绍了一次运行的行为。
- [协议和传输](/zh-Hans/guide/byoa/protocol)介绍了各类事件。
