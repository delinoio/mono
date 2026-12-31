# Go SDK

Use the Go package `github.com/delinoio/mono/go/sandrun` to work with [dev sessions](/guide/sandrun/dev-sessions) from a Go program. Like the CLI, it can create a session, wait for it, copy files, run commands and download results.

There is no npm package for SandRun in this version.

## Install

You need Go 1.26.1 or later.

```sh
go get github.com/delinoio/mono/go/sandrun
```

The package has no version tags. `go get` selects the newest commit and writes its exact version to your `go.mod`, for example `v0.0.0-20261225032732-2846e2f89c48`. Your build does not change until you run `go get` again. A newer commit can contain incompatible changes, so test your program after you update.

`Sync` also needs `git` on the computer that runs the program.

## Credentials

Set `APIKey` to a [personal API key](/guide/sandrun/organization). The key works for dev sessions in one organization. The other services of the client, for example for runner profiles, reject it with `permission_denied`.

## Example

This program creates a session with the profile `linux-dev`, copies the current directory, runs the tests, and downloads the directory `dist`. It reads the key and the organization ID from the environment.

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

Run `go mod tidy` after you add the imports.

## Functions

| Function                                                | Use                                                                                                                       |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `sandrun.New(Options)`                                  | Creates a client. Set `APIKey`. `Logger` accepts an `slog` logger for debug messages.                                     |
| `client.DevSessions()`                                  | Returns the generated client with all calls for dev sessions, for example `CreateDevSession` and `DeleteDevSession`       |
| `client.AllDevSessionProfiles`, `client.AllDevSessions` | Iterate over all pages of a list                                                                                          |
| `client.WaitDevSession`                                 | Waits until the session runs or ends. It checks every 2 seconds unless you set `Interval`. Set a deadline in the context. |
| `client.Sync`                                           | Copies a Git working tree into the workspace                                                                              |
| `client.Exec`                                           | Runs a command, sends the output to `OnEvent` and returns the result                                                      |
| `client.AttachExec`                                     | Continues reading the output of a command from given positions                                                            |
| `client.Download`                                       | Copies a file or directory to a local path, and replaces the local path                                                   |

The [package documentation](https://pkg.go.dev/github.com/delinoio/mono/go/sandrun) lists all types and fields.

## Results and errors

- `Exec` returns an error only when it cannot get the result. A command that fails does not cause an error, so check `Kind` and `ExitCode` of the result.
- `ExecResult.Incomplete` is true when a part of the output was lost.
- If the connection breaks, `Exec` reconnects and continues at the correct position. If it cannot continue, it returns a `*sandrun.ExecStreamError` with the `ExecID` and the positions for `AttachExec`. The command may still be running in the session.
- Errors from the server have a code. Read it with `connect.CodeOf(err)`, for example `connect.CodeFailedPrecondition` for a session that is not running.
- `sandrun.ErrSyncLocked` and `sandrun.ErrNotGitWorkTree` identify common errors of `Sync`. `*sandrun.LimitError` lists files that are too large.
- To retry `CreateDevSession` after an uncertain result, set `ClientRequestId` to a UUID v7 on the first call, and reuse it with the same profile and label. The retry returns the first session instead of creating another one.

When the context ends, `Exec` stops reading, but the command continues in the session. Set `Timeout` to stop the command, or delete the session.

## Next steps

- [Dev sessions](/guide/sandrun/dev-sessions) explains the rules and limits for files and commands.
