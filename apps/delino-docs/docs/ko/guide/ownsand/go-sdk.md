# Go SDK

Go SDK를 사용하면 Go 프로그램에서 CLI와 같은 작업을 수행할 수 있습니다. 샌드박스를 만들고, 명령을 실행하고, 파일을 복사하고, 기기와 스냅샷 정보를 조회합니다. Go SDK에는 Apache License 2.0이 적용됩니다.

소스 저장소에 TypeScript SDK도 있지만, 이 버전에서는 npm에 게시되지 않았습니다.

## 설치 {#install}

Go 1.26.1 이상이 필요합니다.

```sh
mkdir sandbox-example
cd sandbox-example
go mod init example.com/sandbox-example
go get github.com/delinoio/mono/go/ownsand
```

SDK에는 버전 태그가 없습니다. `go get`은 저장소의 최신 커밋을 선택하고 `v0.0.0-<date>-<commit>`과 같은 버전으로 `go.mod`에 기록합니다. 이후 빌드에서는 동일한 커밋을 사용합니다. 업데이트하려면 `go get`을 다시 실행하고, 업데이트할 때마다 프로그램을 테스트하세요. SDK는 커밋 간 인터페이스 호환성을 보장하지 않습니다.

## 클라이언트 생성 {#client}

```go
client, err := ownsand.New(ownsand.Options{})
```

옵션을 지정하지 않으면 클라이언트는 `OWNSAND_API_KEY`에서 API 키를, `OWNSAND_ORG`에서 조직 ID를 읽습니다. 자격 증명이 없으면 `New`가 `ownsand.ErrNoCredential`을 반환하며, 조직이 필요한 호출은 조직 ID가 없으면 `ownsand.ErrNoOrganization`을 반환합니다.

| 옵션             | 기본값                          | 설명                                                         |
| ---------------- | ------------------------------- | ------------------------------------------------------------ |
| `APIKey`         | `OWNSAND_API_KEY`               | 조직 또는 개인 API 키                                        |
| `OrganizationID` | `OWNSAND_ORG`                   | 모든 호출에 사용할 조직                                      |
| `Transport`      | `ownsand.TransportAuto`         | `TransportAuto`, `TransportPeerToPeer` 또는 `TransportRelay` |
| `Logger`         | 로깅 안 함                      | `*slog.Logger`. 자격 증명, 명령, 파일 내용은 전달되지 않음   |
| `HTTPClient`     | SDK의 클라이언트                | 직접 지정하는 `*http.Client`                                 |
| `BaseURL`        | `https://ownsand.api.delino.io` | OwnSand API 주소                                             |

클라이언트는 동시에 사용해도 안전합니다. 프로그램마다 클라이언트 하나를 만드세요.

SDK는 `OWNSAND_TRANSPORT`를 읽지 않습니다. CLI만 이 값을 읽습니다.

## 전체 예제 {#example}

이 프로그램은 샌드박스를 생성하고, 파일을 쓰고, 명령을 실행한 다음 샌드박스를 삭제합니다. Linux 기본 이미지가 있는 기기가 필요합니다.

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

이 코드를 `main.go`로 저장하세요. 그런 다음 `OWNSAND_API_KEY`와 `OWNSAND_ORG`를 설정하고 다음 명령을 실행하세요.

```sh
go mod tidy
go run .
```

프로그램은 `hello`와 샌드박스의 아키텍처를 출력합니다.

## 샌드박스 {#sandboxes}

`CreateSandbox`는 매개변수를 검사하고 요청을 보낸 다음 핸들을 반환합니다. 네트워크 문제로 응답이 유실되면 최대 60초 동안 동일한 요청 ID로 재시도하므로 샌드박스가 중복 생성되지 않습니다.

- 샌드박스를 사용하기 전에 `WaitStable`을 호출하세요. 샌드박스가 실행 중, 일시 중지, 실패 또는 삭제 상태가 되면 반환됩니다. 자체 시간 제한이 없으므로 기한이 설정된 컨텍스트를 사용하세요.
- `MaxTTL`을 지정하지 않거나 0으로 설정하면 샌드박스의 [최대 수명에 제한이 없습니다](/ko/guide/ownsand/sandboxes#no-maximum-ttl). `IdleTTL`은 항상 필수입니다.
- 항상 상태를 `SANDBOX_STATE_RUNNING`과 비교하세요. 샌드박스가 실패 상태여도 `WaitStable`은 오류를 반환하지 않습니다.
- 용량이 일시적으로 부족할 때 요청을 대기열에 넣으려면 `CreateSandboxParams`에 `Priority`와 `MaxQueueWait`를 설정하세요. 일치하는 `CreateWarmPoolRequest`를 만들려면 `CreateSandboxParams.WarmPoolRequest`를 호출하세요.
- `client.Sandbox("", sandboxID)`는 기존 샌드박스에 대해 `(*Sandbox, error)`를 반환합니다.
- `Pause`, `Resume`, `Snapshot`, `Get`, `Delete`는 핸들의 메서드입니다.
- `Close`는 기기와의 연결을 닫습니다. 샌드박스를 삭제하거나 명령을 중지하지는 않습니다.

하나의 핸들로 여러 명령과 파일 작업을 동시에 실행할 수 있습니다.

## 명령 {#commands}

`Exec`는 명령이 종료되면 반환됩니다. `OnEvent`는 명령이 실행되는 동안 출력을 받습니다.

| `result.Kind`            | 설명                                                                           |
| ------------------------ | ------------------------------------------------------------------------------ |
| `ExecResultExited`       | 명령이 종료되었습니다. `ExitCode` 또는 `Signal`과 함께 `TimedOut`을 확인하세요 |
| `ExecResultFailed`       | 명령을 시작하지 못했습니다. `FailureReason`과 `FailureMessage`를 확인하세요    |
| `ExecResultSandboxEnded` | 샌드박스가 먼저 종료되었습니다. `EndReason`을 확인하세요                       |

- 0이 아닌 종료 코드는 오류가 아니라 실행 결과입니다.
- `Incomplete`가 true이면 출력의 일부가 유실된 것입니다.
- 컨텍스트를 취소하거나 `OnEvent`가 오류를 반환하면 `Exec`는 종료되지만 명령은 샌드박스에서 계속 실행됩니다. 명령을 중지하려면 `Timeout`을 사용하세요.
- 샌드박스가 일시 중지되어 있으면 `Exec`는 샌드박스가 재개되거나, 컨텍스트가 끝나거나, 샌드박스가 종료될 때까지 기다립니다. 아직 끝나지 않은 명령에 대한 `AttachExec`도 마찬가지입니다. 대기가 시작되는 시점을 알려면 `OnPaused`를 설정하세요.

다른 프로세스에서 명령 실행을 이어서 처리하려면 `ExecID`를 UUID 버전 7로 설정하고 이 ID를 저장하세요. 그런 다음 이 ID와 이미 받은 바이트 수를 지정해 `AttachExec`를 호출하세요. 기기는 명령 종료 후 10분 동안 실행 결과와 각 출력 스트림의 마지막 8 MiB를 보관합니다.

## 파일 {#files}

| 메서드           | 용도                                                                                          |
| ---------------- | --------------------------------------------------------------------------------------------- |
| `WriteFile`      | `io.Reader`의 내용을 파일에 씁니다. `WriteOptions.Mode`로 권한을 설정합니다(기본값 `0644`).   |
| `WriteFileBytes` | `[]byte`를 파일에 씁니다.                                                                     |
| `ReadFile`       | 파일을 읽어 `io.Writer`에 쓰고 파일 크기를 반환합니다.                                        |
| `ReadFileBytes`  | 파일을 메모리로 읽어 들입니다.                                                                |
| `ReadFileFrom`   | 지정한 오프셋(`FileReadParams`)부터 파일을 스트리밍하며 이어받기를 지원합니다.                |
| `OpenFileWrite`  | 이어쓰기 가능한 스트리밍 쓰기를 위한 청크 단위 `*FileWrite` 핸들(`FileWriteParams`)을 엽니다. |

경로 규칙은 [CLI](/ko/guide/ownsand/commands-and-files#copy-files)와 동일합니다.

## 기타 리소스 {#services}

클라이언트로 각 API 호출 그룹도 사용할 수 있습니다. 요청과 응답은 `github.com/delinoio/mono/protos/delino/ownsand/v1` 패키지에 정의되어 있습니다.

| 메서드                   | 리소스                                     | API 키             |
| ------------------------ | ------------------------------------------ | ------------------ |
| `client.Sandboxes()`     | 샌드박스                                   | 사용 가능          |
| `client.WarmPools()`     | 웜 풀                                      | 사용 가능          |
| `client.Snapshots()`     | 스냅샷 및 템플릿                           | 사용 가능          |
| `client.Devices()`       | 기기 및 에이전트 버전 정책                 | 읽기 전용          |
| `client.Billing()`       | 결제 상태                                  | `GetStatus`만 가능 |
| `client.Organizations()` | 조직                                       | 불가(사용자 전용)  |
| `client.APIKeys()`       | 조직 API 키                                | 불가(사용자 전용)  |
| `client.DataPath()`      | 사용자 지정 데이터 경로 시그널링 및 릴레이 | 사용 가능          |

다음 예제는 기기 목록의 모든 페이지를 조회합니다.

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

## 오류 {#errors}

API 오류는 Connect 오류입니다. `connectrpc.com/connect`의 `connect.CodeOf`로 오류 코드를 확인하세요.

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

- 매개변수가 잘못된 경우 `github.com/delinoio/mono/go/ownsand/validate`의 `validate.IsValidationError(err)`가 true를 반환합니다. 이 경우 SDK는 요청을 보내지 않았습니다.
- `DataPathError`가 발생하면 명령을 다시 실행하기 전에 먼저 확인하세요. `OutcomeUnknown`이 true이면 SDK는 명령이 종료되었는지 알 수 없습니다.
- 오류 메시지에 대한 설명은 [문제 해결](/ko/guide/ownsand/troubleshooting)을 참고하세요.

## 다음 단계

- [명령 및 파일](/ko/guide/ownsand/commands-and-files): 명령 동작 방식과 제한 사항.
- [네트워킹](/ko/guide/ownsand/networking): 직접 연결과 릴레이.
