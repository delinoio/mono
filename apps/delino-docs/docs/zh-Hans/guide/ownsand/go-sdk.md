# Go SDK

借助 Go SDK，Go 程序可以完成与 CLI 相同的操作：创建沙箱、运行命令、复制文件，以及读取设备和快照信息。SDK 采用 Apache License 2.0。

源代码仓库中还有一个 TypeScript SDK，但此版本尚未将其发布到 npm。

## 安装 {#install}

需要 Go 1.26.1 或更高版本。

```sh
mkdir sandbox-example
cd sandbox-example
go mod init example.com/sandbox-example
go get github.com/delinoio/mono/go/ownsand
```

SDK 没有版本标签。`go get` 会选择仓库中最新的提交，并以 `v0.0.0-<date>-<commit>` 这样的版本号将其写入 `go.mod`。后续构建会使用同一提交。再次运行 `go get` 即可更新，每次更新后都应测试程序。SDK 不保证不同提交之间的接口保持稳定。

## 创建客户端 {#client}

```go
client, err := ownsand.New(ownsand.Options{})
```

如果不指定选项，客户端会从 `OWNSAND_API_KEY` 读取 API 密钥，从 `OWNSAND_ORG` 读取组织 ID。缺少凭据时，`New` 会返回 `ownsand.ErrNoCredential`；需要组织的调用在缺少组织 ID 时会返回 `ownsand.ErrNoOrganization`。

| 选项             | 默认值                          | 含义                                                       |
| ---------------- | ------------------------------- | ---------------------------------------------------------- |
| `APIKey`         | `OWNSAND_API_KEY`               | 组织或个人的 API 密钥                                      |
| `OrganizationID` | `OWNSAND_ORG`                   | 所有调用使用的组织                                         |
| `Transport`      | `ownsand.TransportAuto`         | `TransportAuto`、`TransportPeerToPeer` 或 `TransportRelay` |
| `Logger`         | 不记录日志                      | `*slog.Logger`。它绝不会收到凭据、命令或文件内容           |
| `HTTPClient`     | SDK 自带的客户端                | 自定义的 `*http.Client`                                    |
| `BaseURL`        | `https://ownsand.api.delino.io` | OwnSand API 的地址                                         |

客户端可安全地并发使用。为程序创建一个客户端即可。

SDK 不读取 `OWNSAND_TRANSPORT`。只有 CLI 会读取它。

## 完整示例 {#example}

此程序会创建沙箱、写入文件、运行命令，然后删除沙箱。它需要一台具有 Linux 基础镜像的设备。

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

将其保存为 `main.go`。然后设置 `OWNSAND_API_KEY` 和 `OWNSAND_ORG`，并运行：

```sh
go mod tidy
go run .
```

程序会输出 `hello` 和沙箱的体系架构。

## 沙箱 {#sandboxes}

`CreateSandbox` 会检查参数、发送请求并返回句柄。如果因网络问题丢失了响应，它会使用相同的请求 ID 重试，最长重试 60 秒，因此不会创建第二个沙箱。

- 使用沙箱前，请调用 `WaitStable`。当沙箱进入运行中、已暂停、失败或已删除状态时，该方法会返回。它本身没有时间限制，因此请使用设有截止时间的上下文。
- 如果未设置 `MaxTTL` 或将其设为 0，沙箱就[没有最长生命周期限制](/zh-Hans/guide/ownsand/sandboxes#no-maximum-ttl)。始终必须设置 `IdleTTL`。
- 务必将沙箱状态与 `SANDBOX_STATE_RUNNING` 进行比较。沙箱失败时，`WaitStable` 不会返回错误。
- 在 `CreateSandboxParams` 中设置 `Priority` 和 `MaxQueueWait`，可在容量暂时不足时将请求放入队列。调用 `CreateSandboxParams.WarmPoolRequest` 可构造对应的 `CreateWarmPoolRequest`。
- `client.Sandbox("", sandboxID)` 为现有沙箱返回 `(*Sandbox, error)`。
- `Pause`、`Resume`、`Snapshot`、`Get` 和 `Delete` 都是句柄的方法。
- `Close` 会关闭与设备的连接。它不会删除沙箱，也不会停止命令。

同一个句柄可以同时执行多个命令和文件操作。

## 命令 {#commands}

`Exec` 在命令结束时返回。`OnEvent` 在命令运行期间接收输出。

| `result.Kind`            | 含义                                                     |
| ------------------------ | -------------------------------------------------------- |
| `ExecResultExited`       | 命令已结束。读取 `ExitCode` 或 `Signal`，以及 `TimedOut` |
| `ExecResultFailed`       | 命令无法启动。读取 `FailureReason` 和 `FailureMessage`   |
| `ExecResultSandboxEnded` | 沙箱先于命令结束。读取 `EndReason`                       |

- 非零退出码是执行结果，而不是错误。
- 如果 `Incomplete` 为 true，则表示部分输出已丢失。
- 如果取消上下文，或 `OnEvent` 返回错误，`Exec` 调用就会结束，但命令仍会在沙箱中运行。要停止命令，请使用 `Timeout`。
- 如果沙箱已暂停，`Exec` 会一直等待，直到沙箱恢复、您的上下文结束或沙箱结束。对尚未结束的命令调用 `AttachExec` 时也是如此。设置 `OnPaused` 可以得知等待何时开始。

要从另一个进程继续接收命令的输出，请将 `ExecID` 设为版本 7 的 UUID 并保存该 ID。然后使用此 ID 和已接收的字节数调用 `AttachExec`。命令结束后，设备会将执行结果和每个输出流的最后 8 MiB 数据保留 10 分钟。

## 文件 {#files}

| 方法             | 用途                                                                               |
| ---------------- | ---------------------------------------------------------------------------------- |
| `WriteFile`      | 将 `io.Reader` 中的数据写入文件。`WriteOptions.Mode` 用于设置权限（默认为 `0644`） |
| `WriteFileBytes` | 将 `[]byte` 写入文件                                                               |
| `ReadFile`       | 将文件内容读入 `io.Writer`，并返回文件大小                                         |
| `ReadFileBytes`  | 将文件读入内存                                                                     |
| `ReadFileFrom`   | 从指定偏移量（`FileReadParams`）流式读取文件，支持断点续读                         |
| `OpenFileWrite`  | 打开分块 `*FileWrite` 句柄（`FileWriteParams`），用于可恢复的流式写入              |

路径规则与 [CLI](/zh-Hans/guide/ownsand/commands-and-files#copy-files) 相同。

## 其他资源 {#services}

客户端还允许访问各组 API。请求和响应类型位于 `github.com/delinoio/mono/protos/delino/ownsand/v1` 包中。

| 方法                     | 资源                     | API 密钥权限       |
| ------------------------ | ------------------------ | ------------------ |
| `client.Sandboxes()`     | 沙箱                     | 支持               |
| `client.WarmPools()`     | 预热池                   | 支持               |
| `client.Snapshots()`     | 快照和模板               | 支持               |
| `client.Devices()`       | 设备和代理程序版本策略   | 只读               |
| `client.Billing()`       | 计费状态                 | 仅限 `GetStatus`   |
| `client.Organizations()` | 组织                     | 不支持（仅限用户） |
| `client.APIKeys()`       | 组织 API 密钥            | 不支持（仅限用户） |
| `client.DataPath()`      | 自定义数据路径信令与中继 | 支持               |

此示例读取设备列表的所有分页：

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

## 错误 {#errors}

API 错误属于 Connect 错误。使用 `connectrpc.com/connect` 包中的 `connect.CodeOf` 读取错误码。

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

- 参数不正确时，`github.com/delinoio/mono/go/ownsand/validate` 包中的 `validate.IsValidationError(err)` 返回 true。此时 SDK 未发送任何请求。
- 出现 `DataPathError` 后，请先检查命令的执行情况，不要直接重新运行命令。如果 `OutcomeUnknown` 为 true，则 SDK 无法确定命令是否已结束。
- [故障排除](/zh-Hans/guide/ownsand/troubleshooting)介绍了各条错误消息的含义。

## 后续步骤

- [命令和文件](/zh-Hans/guide/ownsand/commands-and-files)：命令的行为和限制。
- [网络](/zh-Hans/guide/ownsand/networking)：直连和中继。
