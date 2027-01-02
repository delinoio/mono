# Go packages

A Go program can run the agents directly, without the `byoa` command. The packages are in the module `github.com/delinoio/mono`.

| Package                                          | Content                                                                      |
| ------------------------------------------------ | ---------------------------------------------------------------------------- |
| `github.com/delinoio/mono/go/byoa/agent`         | The interface `Driver`, the type `Execution` for one run, and the error type |
| `github.com/delinoio/mono/go/byoa/codex`         | The driver for Codex                                                         |
| `github.com/delinoio/mono/go/byoa/claude`        | The driver for Claude Code                                                   |
| `github.com/delinoio/mono/go/byoa/acp`           | The drivers for Grok Build, Antigravity CLI and OpenCode                     |
| `github.com/delinoio/mono/go/byoa/serve`         | The protocol server and its policy                                           |
| `github.com/delinoio/mono/protos/delino/byoa/v1` | The messages, with the package name `byoav1`                                 |

## Install

The module has no version tag that Go can use. Use the commit of a release instead. This is the commit of `byoa@0.3.2`:

```sh
go get github.com/delinoio/mono/go/byoa/claude@46f9caaa01c29c64052b8c560be0f93e418ba8a5
```

You need Go 1.26.1 or later. The packages can change without notice in a later commit, so read the changes before you update.

## Run an agent

This program runs one prompt with Claude Code in the current directory, prints the answer and rejects each permission request:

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

- The first argument of `claude.New` is the absolute path of the executable. When it is empty, the driver [searches for the program](/guide/byoa/agents#search).
- The other drivers are `codex.New`, `acp.NewGrok`, `acp.NewAntigravity` and `acp.NewOpenCode`. They have the same arguments.
- The event function receives one event at a time, in order. It must not call the `Execution`, so the example answers in another goroutine.
- Cancel the context to stop the run. `Run` then returns `context.Canceled`.
- Call `Close` on the driver when you no longer need it. It stops the agent's processes.

## RunRequest

| Field                       | Meaning                                                                                                   |
| --------------------------- | --------------------------------------------------------------------------------------------------------- |
| `Prompt`                    | The prompt.                                                                                               |
| `Directory`                 | An absolute path without symbolic links. Use `filepath.EvalSymlinks` for a path that comes from the user. |
| `AutoApprove`               | The agent acts without asking.                                                                            |
| `AllowCodexPersistentRules` | Offers permanent Codex command prefix approvals. The default is `false`.                                  |
| `SessionID`                 | Continues a session. If empty, a new one starts.                                                          |
| `Model`                     | The agent's model. If empty, the default model is used.                                                   |

**Warning:** The drivers do not check a policy. Your program must decide which directories it allows. When a session ID or a model comes from outside your program, check the session ID with `agent.ValidSessionID` and the model with `agent.ValidIdentifier`, because they become arguments of the agent.

## Status and login

- `driver.Status(ctx)` returns the [status of the agent](/guide/byoa/protocol#agent-status).
- `driver.Login(ctx, method, progress)` starts the agent's login and waits for it to finish. The function `progress` receives the page or the code, which you show to the user. The Claude Code and OpenCode drivers return an error, because the user logs in with the agent itself.
- `driver.Logout(ctx)` logs the agent out for all programs.

## Errors

A driver returns errors as an `*agent.Error` with a `Code`, a `Message` and a `RetryTime`. `agent.ProtoError(err)` converts any error to the protocol's error message type and hides the text of an unknown error. See [all error codes](/guide/byoa/troubleshooting#error-codes).

## Next steps

- [Runs and permissions](/guide/byoa/runs) describes how a run behaves.
- [Protocol and transports](/guide/byoa/protocol) describes the events.
