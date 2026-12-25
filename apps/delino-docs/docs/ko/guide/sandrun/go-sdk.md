# Go SDK

Go 패키지 `github.com/delinoio/mono/go/sandrun`을 사용하면 Go 프로그램에서 [개발 세션](/ko/guide/sandrun/dev-sessions)을 이용할 수 있습니다. 세션 생성, 대기, 파일 복사, 명령 실행, 결과 다운로드 등 CLI와 동일한 기능을 제공합니다.

이 버전에서는 SandRun용 npm 패키지를 제공하지 않습니다.

## 설치

Go 1.26.1 이상이 필요합니다.

```sh
go get github.com/delinoio/mono/go/sandrun
```

이 패키지에는 버전 태그가 없습니다. `go get`은 최신 커밋을 선택하고 `go.mod`에 정확한 버전을 기록합니다. 예를 들어 `v0.0.0-20261225032732-2846e2f89c48`과 같은 형식입니다. `go get`을 다시 실행할 때까지 빌드에 사용되는 버전은 변경되지 않습니다. 새 커밋에는 호환되지 않는 변경 사항이 포함될 수 있으므로 업데이트 후 프로그램을 테스트하세요.

`Sync`를 사용하려면 프로그램을 실행하는 컴퓨터에 `git`도 설치되어 있어야 합니다.

## 인증 정보

`APIKey`에 [개인 API 키](/ko/guide/sandrun/organization)를 설정하세요. 이 키는 하나의 조직에 속한 개발 세션에서 사용할 수 있습니다. 러너 프로필 서비스와 같은 클라이언트의 다른 서비스에서는 이 키를 거부하고 `permission_denied`를 반환합니다.

## 예제

이 프로그램은 `linux-dev` 프로필로 세션을 생성하고 현재 디렉터리를 복사한 다음 테스트를 실행하고 `dist` 디렉터리를 다운로드합니다. 키와 조직 ID는 환경 변수에서 읽습니다.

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

가져올 패키지를 추가한 후 `go mod tidy`를 실행하세요.

## 함수

| 함수                                                    | 용도                                                                                                                              |
| ------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| `sandrun.New(Options)`                                  | 클라이언트를 생성합니다. `APIKey`를 설정하세요. `Logger`에는 디버그 메시지용 `slog` 로거를 지정할 수 있습니다.                    |
| `client.DevSessions()`                                  | `CreateDevSession`, `DeleteDevSession` 등 개발 세션에 대한 모든 호출을 지원하는 자동 생성 클라이언트를 반환합니다.                |
| `client.AllDevSessionProfiles`, `client.AllDevSessions` | 목록의 모든 페이지를 순회합니다.                                                                                                  |
| `client.WaitDevSession`                                 | 세션이 실행되거나 종료될 때까지 기다립니다. `Interval`을 설정하지 않으면 2초마다 상태를 확인합니다. 컨텍스트에 기한을 설정하세요. |
| `client.Sync`                                           | Git 작업 트리를 워크스페이스에 복사합니다.                                                                                        |
| `client.Exec`                                           | 명령을 실행하고 출력을 `OnEvent`로 전달한 다음 결과를 반환합니다.                                                                 |
| `client.AttachExec`                                     | 지정한 위치부터 명령 출력을 이어서 읽습니다.                                                                                      |
| `client.Download`                                       | 파일이나 디렉터리를 로컬 경로에 복사하고 해당 경로의 기존 항목을 대체합니다.                                                      |

[패키지 문서](https://pkg.go.dev/github.com/delinoio/mono/go/sandrun)에서 모든 타입과 필드를 확인할 수 있습니다.

## 결과 및 오류

- `Exec`는 결과를 제공할 수 없는 경우에만 오류를 반환합니다. 명령이 실패해도 오류를 반환하지 않습니다. 결과의 `Kind`와 `ExitCode`를 확인하세요.
- 출력의 일부가 유실되면 `ExecResult.Incomplete`가 true입니다.
- 연결이 끊어지면 `Exec`가 다시 연결하고 올바른 위치부터 출력을 이어서 읽습니다. 이어서 읽을 수 없는 경우 `AttachExec`에 사용할 `ExecID`와 위치 정보가 포함된 `*sandrun.ExecStreamError`를 반환합니다. 세션에서는 명령이 여전히 실행 중일 수 있습니다.
- 서버에서 반환하는 오류에는 코드가 있습니다. `connect.CodeOf(err)`로 코드를 확인하세요. 예를 들어 실행 중이 아닌 세션의 오류 코드는 `connect.CodeFailedPrecondition`입니다.
- `sandrun.ErrSyncLocked`와 `sandrun.ErrNotGitWorkTree`로 `Sync`에서 자주 발생하는 오류를 식별할 수 있습니다. `*sandrun.LimitError`에는 크기 제한을 초과한 파일 목록이 포함됩니다.

컨텍스트가 종료되면 `Exec`는 출력 읽기를 중단하지만 세션에서는 명령이 계속 실행됩니다. 명령을 중지하려면 `Timeout`을 설정하거나 세션을 삭제하세요.

## 다음 단계

- [개발 세션](/ko/guide/sandrun/dev-sessions)에서 파일 및 명령에 적용되는 규칙과 제한 사항을 설명합니다.
