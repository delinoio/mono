# Go SDK

With the Go SDK, a Go program can do the same things as the CLI: create sandboxes, run commands, copy files, and read devices and snapshots. The SDK uses the Apache License 2.0.

There is a TypeScript SDK in the source repository, but it is not published to npm in this version.

## Install {#install}

You need Go 1.26.1 or later.

```sh
mkdir sandbox-example
cd sandbox-example
go mod init example.com/sandbox-example
go get github.com/delinoio/mono/go/ownsand
```

The SDK has no version tags. `go get` selects the newest commit of the repository and writes it into `go.mod` as a version such as `v0.0.0-<date>-<commit>`. Later builds use the same commit. Run `go get` again to update it, and test your program after each update. The SDK does not promise a stable interface between commits.

## Create a client {#client}

```go
client, err := ownsand.New(ownsand.Options{})
```

Without options, the client reads the API key from `OWNSAND_API_KEY` and the organization ID from `OWNSAND_ORG`. `New` returns `ownsand.ErrNoCredential` without a credential, and calls that need an organization return `ownsand.ErrNoOrganization`.

| Option           | Default                         | Meaning                                                                  |
| ---------------- | ------------------------------- | ------------------------------------------------------------------------ |
| `APIKey`         | `OWNSAND_API_KEY`               | Organization or personal API key                                         |
| `OrganizationID` | `OWNSAND_ORG`                   | Organization for all calls                                               |
| `Transport`      | `ownsand.TransportAuto`         | `TransportAuto`, `TransportPeerToPeer` or `TransportRelay`               |
| `Logger`         | no log                          | `*slog.Logger`. It never receives credentials, commands or file contents |
| `HTTPClient`     | client of the SDK               | Your own `*http.Client`                                                  |
| `BaseURL`        | `https://ownsand.api.delino.io` | Address of the OwnSand API                                               |

A client is safe for concurrent use. Create one client for your program.

The SDK does not read `OWNSAND_TRANSPORT`. Only the CLI does.

## Complete example {#example}

This program creates a sandbox, writes a file, runs a command and deletes the sandbox. It needs a device with a Linux base image.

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

Save it as `main.go`. Then set `OWNSAND_API_KEY` and `OWNSAND_ORG`, and run:

```sh
go mod tidy
go run .
```

The program prints `hello` and the architecture of the sandbox.

## Sandboxes {#sandboxes}

`CreateSandbox` checks the parameters, sends the request and returns a handle. If the response is lost on the network, it retries with the same request ID for up to 60 seconds, so it does not create a second sandbox.

- Call `WaitStable` before you use the sandbox. It returns when the sandbox is running, paused, failed or deleted. It has no time limit of its own, so use a context with a deadline.
- Without `MaxTTL`, or with the value 0, the sandbox has [no maximum lifetime](/guide/ownsand/sandboxes#no-maximum-ttl). `IdleTTL` is always required.
- Always compare the state with `SANDBOX_STATE_RUNNING`. `WaitStable` does not return an error for a failed sandbox.
- Set `Priority` and `MaxQueueWait` on `CreateSandboxParams` to queue requests when capacity is temporarily unavailable. Call `CreateSandboxParams.WarmPoolRequest` to build a matching `CreateWarmPoolRequest`.
- `client.Sandbox("", sandboxID)` returns `(*Sandbox, error)` for a sandbox that already exists.
- `Pause`, `Resume`, `Snapshot`, `Get` and `Delete` are methods of the handle.
- `Close` closes the connection to the device. It does not delete the sandbox or stop commands.

One handle can run several commands and file operations at the same time.

## Commands {#commands}

`Exec` returns when the command ends. `OnEvent` receives the output while the command runs.

| `result.Kind`            | Meaning                                                                |
| ------------------------ | ---------------------------------------------------------------------- |
| `ExecResultExited`       | The command ended. Read `ExitCode` or `Signal`, and `TimedOut`         |
| `ExecResultFailed`       | The command could not start. Read `FailureReason` and `FailureMessage` |
| `ExecResultSandboxEnded` | The sandbox ended first. Read `EndReason`                              |

- An exit code other than 0 is a result, not an error.
- If `Incomplete` is true, part of the output was lost.
- If you cancel the context, or if `OnEvent` returns an error, `Exec` ends, but the command keeps running in the sandbox. Use `Timeout` to stop a command.
- If the sandbox is paused, `Exec` waits until it resumes, your context ends or the sandbox ends. So does `AttachExec` for a command that has not ended. Set `OnPaused` to find out when the wait starts.

To continue a command from another process, set `ExecID` to a UUID version 7 that you store. Then call `AttachExec` with this ID and the number of bytes that you already have. The device keeps the result and the last 8 MiB of each output stream for 10 minutes after the command ends.

## Files {#files}

| Method           | Purpose                                                                                   |
| ---------------- | ----------------------------------------------------------------------------------------- |
| `WriteFile`      | Write an `io.Reader` to a file. `WriteOptions.Mode` sets the permissions (default `0644`) |
| `WriteFileBytes` | Write a `[]byte` to a file                                                                |
| `ReadFile`       | Read a file into an `io.Writer`, and return its size                                      |
| `ReadFileBytes`  | Read a file into memory                                                                   |
| `ReadFileFrom`   | Stream a file from an offset (`FileReadParams`), supporting resumable reads               |
| `OpenFileWrite`  | Open a chunked `*FileWrite` handle (`FileWriteParams`) for resumable streaming writes     |

The rules for paths are the same as for [the CLI](/guide/ownsand/commands-and-files#copy-files).

## Other resources {#services}

The client also gives access to each group of API calls. The requests and responses are in the package `github.com/delinoio/mono/protos/delino/ownsand/v1`.

| Method                   | Resources                            | API key          |
| ------------------------ | ------------------------------------ | ---------------- |
| `client.Sandboxes()`     | Sandboxes                            | Yes              |
| `client.WarmPools()`     | Warm pools                           | Yes              |
| `client.Snapshots()`     | Snapshots and templates              | Yes              |
| `client.Devices()`       | Devices and the agent version policy | Read only        |
| `client.Billing()`       | Billing status                       | `GetStatus` only |
| `client.Organizations()` | Organizations                        | No (user only)   |
| `client.APIKeys()`       | Organization API keys                | No (user only)   |
| `client.DataPath()`      | Custom data-path signaling and relay | Yes              |

This example reads all pages of the device list:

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

## Errors {#errors}

API errors are Connect errors. Read their code with `connect.CodeOf` from `connectrpc.com/connect`.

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

- `validate.IsValidationError(err)` from `github.com/delinoio/mono/go/ownsand/validate` is true if a parameter is invalid. In that case, the SDK sent no request.
- After a `DataPathError`, do not run a command again without checking first. If `OutcomeUnknown` is true, the SDK cannot tell whether the command ended.
- [Troubleshooting](/guide/ownsand/troubleshooting) explains the messages.

## Next steps

- [Commands and files](/guide/ownsand/commands-and-files): behavior and limits of commands.
- [Networking](/guide/ownsand/networking): direct connections and the relay.
