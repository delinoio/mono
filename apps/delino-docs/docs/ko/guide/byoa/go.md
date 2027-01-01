# Go 패키지

Go 프로그램에서는 `byoa` 명령어 없이 에이전트를 직접 실행할 수 있습니다. 패키지는 `github.com/delinoio/mono` 모듈에 있습니다.

| 패키지                                           | 내용                                                                  |
| ------------------------------------------------ | --------------------------------------------------------------------- |
| `github.com/delinoio/mono/go/byoa/agent`         | `Driver` 인터페이스, 단일 실행을 나타내는 `Execution` 타입, 오류 타입 |
| `github.com/delinoio/mono/go/byoa/codex`         | Codex 드라이버                                                        |
| `github.com/delinoio/mono/go/byoa/claude`        | Claude Code 드라이버                                                  |
| `github.com/delinoio/mono/go/byoa/acp`           | Grok Build, Antigravity CLI, OpenCode 드라이버                        |
| `github.com/delinoio/mono/go/byoa/serve`         | 프로토콜 서버 및 서버 정책                                            |
| `github.com/delinoio/mono/protos/delino/byoa/v1` | 메시지 정의(패키지 이름은 `byoav1`)                                   |

## 설치

이 모듈에는 Go에서 사용할 수 있는 버전 태그가 없으므로 릴리스에 해당하는 커밋을 사용하세요. 다음은 `byoa@0.3.0`의 커밋입니다.

```sh
go get github.com/delinoio/mono/go/byoa/claude@f47a754bd2b1e132e4176856b0690074a22e1ef8
```

Go 1.26.1 이상이 필요합니다. 이후 커밋에서 패키지가 예고 없이 변경될 수 있으므로 업데이트하기 전에 변경 사항을 확인하세요.

## 에이전트 실행

다음 프로그램은 현재 디렉터리에서 Claude Code로 프롬프트 하나를 실행하고, 답변을 출력하며, 모든 권한 요청을 거부합니다.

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

- `claude.New`의 첫 번째 인수는 실행 파일의 절대 경로입니다. 비어 있으면 드라이버가 [프로그램을 검색합니다](/ko/guide/byoa/agents#search).
- 다른 드라이버로는 `codex.New`, `acp.NewGrok`, `acp.NewAntigravity`, `acp.NewOpenCode`가 있습니다. 모두 동일한 인수를 받습니다.
- 이벤트 처리 함수는 이벤트를 순서대로 한 번에 하나씩 받습니다. 이 함수에서는 `Execution`의 메서드를 호출하면 안 되므로 예제에서는 별도의 고루틴에서 응답합니다.
- 실행을 중지하려면 컨텍스트를 취소하세요. 그러면 `Run`이 `context.Canceled`를 반환합니다.
- 드라이버가 더 이상 필요하지 않으면 드라이버의 `Close`를 호출하세요. 에이전트의 프로세스가 종료됩니다.

## RunRequest

| 필드                        | 의미                                                                                               |
| --------------------------- | -------------------------------------------------------------------------------------------------- |
| `Prompt`                    | 프롬프트입니다.                                                                                    |
| `Directory`                 | 심볼릭 링크가 없는 절대 경로입니다. 사용자가 제공한 경로에는 `filepath.EvalSymlinks`를 사용하세요. |
| `AutoApprove`               | 에이전트가 사용자에게 묻지 않고 작업을 수행합니다.                                                 |
| `AllowCodexPersistentRules` | Codex 명령어 접두사를 영구적으로 승인하는 옵션을 제공합니다. 기본값은 `false`입니다.               |
| `SessionID`                 | 세션을 이어서 실행합니다. 비어 있으면 새 세션을 시작합니다.                                        |
| `Model`                     | 에이전트의 모델입니다. 비어 있으면 기본 모델을 선택합니다.                                         |

**경고:** 드라이버는 정책을 확인하지 않습니다. 허용할 디렉터리는 프로그램에서 직접 결정해야 합니다. 외부에서 받은 세션 ID와 모델은 에이전트의 인수로 사용되므로, 세션 ID는 `agent.ValidSessionID`로, 모델은 `agent.ValidIdentifier`로 검증하세요.

## 상태 및 로그인

- `driver.Status(ctx)`는 [에이전트 상태](/ko/guide/byoa/protocol#agent-status)를 반환합니다.
- `driver.Login(ctx, method, progress)`는 에이전트 로그인을 시작하고 완료될 때까지 기다립니다. `progress` 함수는 사용자에게 표시할 페이지나 코드를 받습니다. Claude Code와 OpenCode는 사용자가 에이전트에서 직접 로그인하므로 해당 드라이버는 오류를 반환합니다.
- `driver.Logout(ctx)`는 모든 프로그램에서 해당 에이전트를 로그아웃합니다.

## 오류

드라이버 오류는 `Code`, `Message`, `RetryTime` 필드가 있는 `*agent.Error` 타입입니다. `agent.ProtoError(err)`는 각 오류를 프로토콜의 오류 메시지 타입으로 변환하고 알 수 없는 오류의 텍스트는 숨깁니다. [전체 오류 코드](/ko/guide/byoa/troubleshooting#error-codes)를 참고하세요.

## 다음 단계

- [실행 및 권한](/ko/guide/byoa/runs)에서는 실행 방식을 설명합니다.
- [프로토콜 및 전송 계층](/ko/guide/byoa/protocol)에서는 이벤트를 설명합니다.
