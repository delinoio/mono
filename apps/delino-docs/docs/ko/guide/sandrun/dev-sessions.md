# 개발 세션

개발 세션은 한 사람이 쓰는 샌드박스입니다. 작업 파일을 샌드박스에 복사하고 다른 시스템에서 빌드와 테스트를 실행한 다음 결과를 다운로드합니다. 예를 들어 Linux 컴퓨터에서 macOS 빌드를 테스트할 수 있습니다.

개발 세션은 [CLI](/ko/guide/sandrun/cli), 코딩 에이전트용 [MCP 서버](/ko/guide/sandrun/mcp) 또는 [Go SDK](/ko/guide/sandrun/go-sdk)로 사용합니다. 콘솔에서는 세션 목록을 보고 세션을 일시 중지, 재개, 삭제할 수 있지만, 명령어, 출력, 파일은 볼 수 없습니다.

SandRun 개발 세션은 호환성을 위해 계속 지원됩니다. 새로운 개발 워크플로에는 [OwnSand 샌드박스](/ko/guide/ownsand/sandboxes)를 직접 사용하거나 [SandCrew 세션](/ko/guide/sandcrew) 또는 [SandFlow 워크플로](/ko/guide/sandflow)를 사용하세요.

## 시작하기 전에

- 관리자가 워크로드 유형이 **개발 세션**인 러너 프로필을 만들어야 합니다. 프로필의 이미지에는 프로젝트에 필요한 도구가 있어야 합니다. [러너 프로필](/ko/guide/sandrun/profiles)과 [러너 이미지](/ko/guide/sandrun/images)를 참고하세요.
- Delino CLI와 개인 API 키가 필요합니다. [빠른 시작](/ko/guide/sandrun/quickstart)에서 두 가지를 모두 설명합니다.
- `sync`를 사용하려면 컴퓨터에 `git`이 있고, 디렉터리가 Git 저장소 안에 있어야 합니다.

예제에서는 워크스페이스 경로가 `/Users/Shared/work`인 `macos-dev` 프로필을 사용합니다.

## 세션 만들기

```sh
delino sandrun session profiles
delino sandrun session create --label "fix login" --wait 10m macos-dev
```

`session profiles`는 프로필 목록을 시스템, 리소스, 워크스페이스 경로, 시간 제한과 함께 표시합니다. `session create`는 세션을 `dev_session_id`, 상태와 함께 출력합니다.

- `--wait`가 없으면 명령어가 바로 끝나고, 이때 세션은 대개 아직 대기열에 있습니다.
- `--wait`가 있으면 세션이 실행되거나 종료될 때, 또는 지정한 시간이 지났을 때 명령어가 끝납니다. 그때까지 세션이 실행 중이 아니면 종료 코드는 `1`입니다. 아직 대기 중인 세션은 대기열에 그대로 남습니다. 다시 기다리려면 `delino sandrun session wait --timeout 10m <session-id>`를 실행하세요.
- 레이블은 표시용이며 최대 100자입니다.
- 연결이 끊긴 경우처럼 다시 시도할 때 세션이 하나 더 생기지 않게 하려면, 첫 시도와 모든 재시도에 같은 UUID v7을 `--client-request-id`로 전달하세요. ID, 프로필, 레이블이 같은 재시도는 처음 만든 세션을 반환합니다. 같은 ID를 다른 프로필이나 레이블과 함께 사용하면 SandRun이 거부합니다.

세션의 상태는 다음과 같습니다.

| 상태            | 의미                                                                                                                                  |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| `queued`        | 세션이 기기에 여유가 생기기를 기다리는 중입니다.                                                                                      |
| `starting`      | SandRun이 샌드박스를 준비하는 중입니다.                                                                                               |
| `running`       | 명령어를 실행하고 파일을 복사할 수 있습니다.                                                                                          |
| `pausing`       | SandRun이 세션을 일시 중지하는 중입니다.                                                                                              |
| `paused`        | 세션이 일시 중지되었습니다. 파일과 프로세스는 유지되지만 명령어를 실행하거나 파일을 복사할 수 없습니다.                               |
| `resume-queued` | 재개를 요청한 세션이 기기에서 다시 실행될 수 있을 때까지 기다리는 중입니다.                                                           |
| `resuming`      | 세션이 다시 실행되는 중입니다.                                                                                                        |
| `ended`         | 사용자가 세션을 삭제했거나 세션이 시간 제한에 도달했습니다.                                                                           |
| `canceled`      | 시작 전에 세션이 삭제되었거나 프로필이 삭제되었습니다.                                                                                |
| `expired`       | 세션이 최대 대기열 대기 시간보다 오래 기다렸습니다.                                                                                   |
| `failed`        | 샌드박스가 시작되지 못했거나, 프로필을 실행할 수 있는 기기가 없거나, 일시 중지된 세션을 복원하지 못했거나, 샌드박스가 유실되었습니다. |

`delino sandrun session get <session-id>`는 상태를 `REQUEST_STATE_RUNNING` 형식으로 표시합니다. 종료된 세션은 `end_reason`에 종료 사유가 나옵니다. 모든 사유는 [대기열과 러너](/ko/guide/sandrun/queue)에서 설명합니다.

## 세션에 파일 복사하기

저장소를 열고 다음 명령어를 실행하세요.

```sh
delino sandrun session sync <session-id>
```

다른 디렉터리를 복사하려면 세션 ID 뒤에 디렉터리 경로를 추가하세요. 디렉터리의 내용은 프로필의 워크스페이스 경로에 복사됩니다. 세션마다 로컬 디렉터리를 하나만 사용하세요. 두 번째 디렉터리를 복사하면 `sync`가 첫 번째 디렉터리에서 복사한 파일을 삭제합니다.

SandRun은 Git이 추적하는 파일과, 추적하지 않지만 무시하지도 않는 파일을 복사합니다. 다음 `sync`부터는 변경 사항만 전송합니다.

| 항목                                    | sync 동작                                                              |
| --------------------------------------- | ---------------------------------------------------------------------- |
| 변경된 파일과 새 파일                   | 복사합니다. 먼저 커밋하지 않아도 됩니다.                               |
| 로컬에서 삭제한 파일                    | 워크스페이스에서도 삭제합니다.                                         |
| `.env`, `node_modules` 등 무시되는 파일 | 복사하지 않습니다.                                                     |
| `.git` 디렉터리                         | 복사하지 않으므로, 워크스페이스의 Git 명령어는 저장소를 찾지 못합니다. |
| 서브모듈과 중첩된 저장소                | 경고를 표시하고 건너뜁니다. 세션 안의 스크립트가 다운로드해야 합니다.  |
| 명령어가 워크스페이스에 만든 파일       | 그대로 둡니다(예: 빌드 결과물).                                        |
| 복사한 후 명령어가 변경한 파일          | 로컬 파일을 변경하기 전에는 복원하지 않습니다.                         |
| 심볼릭 링크                             | 링크를 만듭니다.                                                       |
| 실행 권한                               | 유지합니다.                                                            |

`sync` 한 번에 복사할 수 있는 크기는 변경된 파일 하나당 최대 100 MiB, 변경된 파일 전체 최대 2 GiB입니다. 너무 큰 파일이 있으면 `sync`는 아무것도 복사하지 않고 그 파일을 알려 줍니다.

macOS 게스트는 대소문자만 다른 이름을 구분하지 않습니다. 게스트에서 두 경로의 이름이 같아지면 `sync`는 아무것도 복사하지 않고 멈춥니다.

한 세션에서는 `sync`를 한 번에 하나만 실행할 수 있습니다. `sync`를 중단한 후 다음 실행에서 잠금이 있다는 메시지가 나오면 `delino sandrun session sync --force <session-id>`를 실행하세요. 다른 `sync`가 실행 중이 아닐 때만 이렇게 하세요.

## 명령어 실행하기

`--` 뒤에 명령어를 입력하세요.

```sh
delino sandrun session exec <session-id> -- make test
```

명령어는 워크스페이스에서 시작됩니다. 출력은 터미널에 표시되고, CLI는 그 명령어의 종료 코드로 종료됩니다.

| 플래그              | 효과                                                                                                                |
| ------------------- | ------------------------------------------------------------------------------------------------------------------- |
| `--cwd <directory>` | 다른 디렉터리에서 명령어를 시작합니다. 절대 경로나 워크스페이스 안의 경로를 지정합니다.                             |
| `--env KEY=VALUE`   | 환경 변수를 설정합니다. 이 플래그는 여러 번 사용할 수 있습니다.                                                     |
| `--timeout 10m`     | 지정한 시간이 지나면 명령어를 중지합니다. 이때 CLI는 종료 코드 `124`로 종료됩니다. 기본적으로 시간 제한은 없습니다. |

SandRun은 셸을 거치지 않고 프로그램을 직접 시작합니다. 파이프나 변수, 여러 명령어를 쓰려면 셸을 시작하세요.

```sh
delino sandrun session exec <session-id> -- sh -c 'cd web && npm ci && npm test 2>&1 | tail -n 50'
```

참고 사항:

- Linux와 macOS 게스트에서 명령어는 `root`로 실행됩니다.
- 명령어는 표준 입력을 받지 않습니다. 입력을 묻는 프로그램은 작동하지 않으므로 `--yes` 같은 비대화형 옵션을 사용하세요.
- **경고:** 같은 컴퓨터를 쓰는 다른 사용자가 프로세스 목록에서 `--env` 값을 볼 수 있습니다. [MCP 서버](/ko/guide/sandrun/mcp)는 이런 위험 없이 변수를 전달할 수 있습니다.
- 명령어, 변수, 디렉터리를 합쳐 최대 256 KiB입니다.

### 오래 실행되는 명령어

명령어는 터미널과 무관하게 실행됩니다. Ctrl-C를 누르거나 연결이 끊겨도 명령어는 샌드박스에서 계속 실행됩니다. Ctrl-C를 누르면 CLI가 출력에 다시 연결하는 명령어를 알려 줍니다.

```text
error: interrupted. Detached from the output stream after the command started. Continue with: delino sandrun session attach <session-id> <exec-id> --stdout-offset 5120 --stderr-offset 0
```

`attach`는 지정한 위치부터 출력을 표시하고 그 명령어의 종료 코드로 종료됩니다. 샌드박스는 명령어가 종료된 후 10분까지 표준 출력과 표준 오류를 각각 마지막 8 MiB씩 보관합니다. 출력의 일부가 더 이상 남아 있지 않으면 CLI는 경고를 출력하고 종료 코드 `255`로 종료됩니다.

명령어를 중지하려면 `--timeout`을 사용하거나, 다른 `exec`로 프로세스를 중지하거나, 세션을 삭제하세요.

## 결과 다운로드하기

```sh
delino sandrun session download <session-id> dist ./dist-macos
```

첫 번째 경로는 게스트의 경로로, 절대 경로나 워크스페이스 안의 경로입니다. 두 번째 경로는 내 컴퓨터의 경로입니다. 파일이나 디렉터리를 다운로드할 수 있습니다. 게스트 디렉터리의 내용이 로컬 디렉터리의 내용이 됩니다.

**경고:** 로컬 경로가 이미 있으면 다운로드한 내용으로 바뀝니다. 로컬 디렉터리는 합쳐지지 않고 통째로 바뀝니다.

디렉터리를 다운로드하면 SandRun은 작업 파일과 Git 기록을 유지하고 게스트의 Git 설정과 훅을 제거합니다. Git 디렉터리를 변경할 때는 명령이 경고를 표시합니다. 게스트의 원격 저장소 URL과 브랜치 추적 설정은 제거됩니다. Git 설정이나 훅 경로를 직접 다운로드할 수는 없습니다.

크기 제한은 파일 하나당 500 MiB, 전체 2 GiB입니다. 더 많이 다운로드하려면 세션에서 파일을 압축하거나 나누세요.

## 세션 일시 중지하고 재개하기

```sh
delino sandrun session pause <session-id>
```

일시 중지해도 세션의 파일과 실행 중인 명령어는 그대로 유지됩니다. 세션을 재개하면 명령어가 이어서 실행됩니다.

```sh
delino sandrun session resume <session-id>
delino sandrun session wait --timeout 10m <session-id>
```

콘솔에서는 **개발 세션** 페이지에서 **일시 중지** 또는 **재개**를 선택하세요. 세션 소유자만 세션을 일시 중지하고 재개할 수 있습니다.

- 두 명령어 모두 바로 끝납니다. 세션은 상태가 `paused`일 때 재개할 수 있습니다.
- 재개한 세션은 프로필의 우선순위와 최대 대기열 대기 시간에 따라 대기열에서 기다립니다. 샌드박스가 있는 기기에서만 다시 실행될 수 있습니다.
- 그 전에 최대 대기열 대기 시간이 지나면 세션은 다시 `paused` 상태가 되며, `resume`을 다시 실행할 수 있습니다. 세션이 `paused` 상태인 동안에는 `wait`가 끝나지 않으므로 `--timeout`을 지정하세요.
- 세션이 일시 중지된 동안 **유휴 TTL**은 흐르지 않지만 **최대 TTL**은 계속 흐릅니다.
- 일시 중지된 세션도 사용자별 세션 한도에 포함됩니다. 기기 에이전트의 기본 설정에서는 기기의 vCPU와 메모리도 계속 차지하며, 기기나 에이전트가 다시 시작되면 사라집니다. [OwnSand의 일시 중지 및 재개](/ko/guide/ownsand/sandboxes#pause)를 참조하세요.

## 세션 삭제하기

```sh
delino sandrun session delete <session-id>
```

세션의 모든 파일이 삭제되고 실행 중인 명령어도 모두 중지됩니다. 콘솔의 **개발 세션** 페이지에서 **삭제**를 선택할 수도 있습니다.

세션을 직접 삭제하지 않으면, 프로필의 다음 제한 중 하나에 도달할 때 OwnSand가 삭제합니다.

- **유휴 TTL**: 이 시간 동안 실행 중인 명령어가 없고 아무도 파일을 복사하지 않은 경우
- **최대 TTL**: 샌드박스를 만든 후 이 시간이 지난 경우. 명령어가 실행 중이거나 세션이 일시 중지되어 있어도 적용됩니다. 프로필에 최대 TTL이 없을 수도 있습니다.

터미널을 닫아도 세션은 종료되지 않습니다. 내 세션을 확인하려면 `delino sandrun session list`를 실행하세요. 세션의 시간 제한은 늘릴 수 없습니다.

## 세션을 사용할 수 있는 사용자

| 작업                              | 세션 소유자 | 조직 소유자와 관리자 | 기타 멤버 |
| --------------------------------- | ----------- | -------------------- | --------- |
| 명령어 실행, 파일 복사와 다운로드 | 예          | 아니요               | 아니요    |
| 세션 일시 중지와 재개             | 예          | 아니요               | 아니요    |
| 세션, 레이블, 상태, 소유자 확인   | 예          | 예                   | 예        |
| 세션 삭제                         | 예          | 예                   | 아니요    |

`delino sandrun session list --all`은 모든 멤버의 세션을 표시합니다. 관리자는 **설정**에서 사용자별 세션 수를 제한할 수 있습니다. 한도에 도달하면 `session create`가 `the per-user dev session limit of the organization is reached` 메시지와 함께 실패합니다.

## 예제: Mac에서 Linux 빌드 테스트하기

다음 Bash 스크립트는 세션을 만들고 테스트를 실행한 후 보고서를 다운로드하며, 종료 시 항상 세션을 삭제합니다. `jq`가 필요합니다.

```bash
#!/usr/bin/env bash
set -euo pipefail

session=$(delino sandrun session create --output json --label "$(whoami) tests" linux-dev | jq -r .dev_session_id)
trap 'delino sandrun session delete "$session" >/dev/null' EXIT

delino sandrun session wait --timeout 15m "$session" >/dev/null
delino sandrun session sync "$session"

status=0
delino sandrun session exec --timeout 30m "$session" -- make test || status=$?
delino sandrun session download "$session" reports ./reports-linux
exit "$status"
```

## 다음 단계

- [MCP 서버](/ko/guide/sandrun/mcp)는 코딩 에이전트에 같은 기능을 제공합니다.
- [CLI 레퍼런스](/ko/guide/sandrun/cli)에는 모든 종료 코드와 JSON 출력이 있습니다.
