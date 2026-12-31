# Go SDK

Go 패키지 `github.com/delinoio/mono/go/sandrun`으로 Go 프로그램에서 [개발 세션](/ko/guide/sandrun/dev-sessions)을 사용합니다. CLI처럼 세션을 만들고, 기다리고, 파일을 복사하고, 명령을 실행하고, 결과를 다운로드할 수 있습니다.

이 버전에는 SandRun용 npm 패키지가 없습니다.

## 설치

Go 1.26.1 이상이 필요합니다.

```sh
go get github.com/delinoio/mono/go/sandrun
```

이 패키지에는 버전 태그가 없습니다. `go get`은 최신 커밋을 선택하고 `go.mod`에 정확한 버전을 기록합니다(예: `v0.0.0-20261225032732-2846e2f89c48`). `go get`을 다시 실행하기 전에는 빌드가 바뀌지 않습니다. 새 커밋에는 호환되지 않는 변경 사항이 있을 수 있으므로 업데이트한 후 프로그램을 테스트하세요.

`Sync`를 사용하려면 프로그램을 실행하는 컴퓨터에 `git`도 있어야 합니다.

## 자격 증명

`APIKey`에 [개인 API 키](/ko/guide/sandrun/organization)를 설정하세요. 이 키는 한 조직의 개발 세션에만 쓸 수 있습니다. 러너 프로필 같은 클라이언트의 다른 서비스는 `permission_denied`로 이 키를 거부합니다.

## 예제

이 프로그램은 `linux-dev` 프로필로 세션을 만들고, 현재 디렉터리를 복사하고, 테스트를 실행한 다음 `dist` 디렉터리를 다운로드합니다. 키와 조직 ID는 환경 변수에서 읽습니다.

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

import를 추가한 후 `go mod tidy`를 실행하세요.

## 함수

| 함수                                                    | 용도                                                                                                                              |
| ------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| `sandrun.New(Options)`                                  | 클라이언트를 만듭니다. `APIKey`를 설정하세요. `Logger`에는 디버그 메시지용 `slog` 로거를 지정할 수 있습니다.                      |
| `client.DevSessions()`                                  | `CreateDevSession`, `DeleteDevSession` 등 개발 세션의 모든 호출을 갖춘 자동 생성 클라이언트를 반환합니다.                         |
| `client.AllDevSessionProfiles`, `client.AllDevSessions` | 목록의 모든 페이지를 순회합니다.                                                                                                  |
| `client.WaitDevSession`                                 | 세션이 실행되거나 종료될 때까지 기다립니다. `Interval`을 설정하지 않으면 2초마다 상태를 확인합니다. 컨텍스트에 기한을 설정하세요. |
| `client.Sync`                                           | Git 작업 트리를 워크스페이스에 복사합니다.                                                                                        |
| `client.Exec`                                           | 명령을 실행하고 출력을 `OnEvent`로 전달한 다음 결과를 반환합니다.                                                                 |
| `client.AttachExec`                                     | 지정한 위치부터 명령 출력을 이어서 읽습니다.                                                                                      |
| `client.Download`                                       | 파일이나 디렉터리를 로컬 경로에 복사하고 그 경로의 기존 항목을 대체합니다.                                                        |

[패키지 문서](https://pkg.go.dev/github.com/delinoio/mono/go/sandrun)에 모든 타입과 필드가 있습니다.

## 결과와 오류

- `Exec`는 결과를 얻지 못했을 때만 오류를 반환합니다. 명령이 실패해도 오류가 나지 않으므로 결과의 `Kind`와 `ExitCode`를 확인하세요.
- 출력의 일부가 유실되면 `ExecResult.Incomplete`가 true입니다.
- 연결이 끊어지면 `Exec`가 다시 연결하고 올바른 위치부터 출력을 이어서 읽습니다. 이어서 읽을 수 없으면 `AttachExec`에 쓸 `ExecID`와 위치가 담긴 `*sandrun.ExecStreamError`를 반환합니다. 세션에서는 명령이 여전히 실행 중일 수 있습니다.
- 서버가 보내는 오류에는 코드가 있습니다. `connect.CodeOf(err)`로 코드를 확인하세요. 예를 들어 실행 중이 아닌 세션의 오류 코드는 `connect.CodeFailedPrecondition`입니다.
- `sandrun.ErrSyncLocked`와 `sandrun.ErrNotGitWorkTree`로 `Sync`에서 자주 발생하는 오류를 식별할 수 있습니다. `*sandrun.LimitError`에는 너무 큰 파일의 목록이 있습니다.
- 결과가 불확실한 `CreateDevSession`을 다시 시도하려면 첫 호출부터 `ClientRequestId`에 UUID v7을 설정하고, 같은 프로필, 레이블과 함께 다시 사용하세요. 재시도는 세션을 새로 만들지 않고 처음 만든 세션을 반환합니다.

컨텍스트가 끝나면 `Exec`는 읽기를 멈추지만 세션에서는 명령이 계속 실행됩니다. 명령을 중지하려면 `Timeout`을 설정하거나 세션을 삭제하세요.

## 다음 단계

- [개발 세션](/ko/guide/sandrun/dev-sessions)에서 파일과 명령에 적용되는 규칙과 제한을 설명합니다.
