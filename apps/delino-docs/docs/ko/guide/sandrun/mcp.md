# MCP 서버

Delino CLI에는 Model Context Protocol(MCP) 서버가 들어 있습니다. 이 서버로 내 컴퓨터의 코딩 에이전트가 [개발 세션](/ko/guide/sandrun/dev-sessions)을 만들고, 파일을 복사하고, 다른 시스템에서 빌드하고 테스트할 수 있습니다. 예를 들어 Linux의 에이전트가 macOS 테스트를 실행할 수 있습니다.

`delino mcp`는 에이전트의 로컬 프로세스로 실행되며 표준 입력과 출력을 사용합니다. 네트워크 포트를 열지 않습니다.

SandRun 개발 세션은 호환성을 위해 계속 지원됩니다. 새로운 개발 워크플로에는 [OwnSand 샌드박스](/ko/guide/ownsand/sandboxes)를 직접 사용하거나 [SandCrew 세션](/ko/guide/sandcrew) 또는 [SandFlow 워크플로](/ko/guide/sandflow)를 사용하세요.

기존 서버 항목을 `delino` 하나로 교체하세요. 접근 범위를 제한하려면 `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` 또는 `--service sandrun`을 사용하세요. 기본적으로 Gateway는 읽기 전용이며 조직을 선택하면 각 Sand 서비스가 활성화됩니다.

클라이언트에는 도구 두 개가 표시됩니다. JavaScript 함수를 `code`로 전달하세요. `search`로 작업을 찾고 `execute`로 호출합니다. 스크립트마다 새 샌드박스를 사용합니다. 승인이 필요한 변경은 별도로 요청하세요.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => (await call('list_profiles')).profiles.map(p => p.name)"}}
```

## 시작하기 전에

1. [빠른 시작](/ko/guide/sandrun/quickstart)의 설명에 따라 CLI를 설치하고 개인 API 키를 만드세요.
2. `delino sandrun session profiles` 목록에 프로젝트에 필요한 도구를 갖춘 프로필이 있는지 확인하세요.
3. 에이전트를 시작할 터미널에서 `SANDRUN_API_KEY`를 설정하세요. Bash에서는 다음과 같이 설정합니다.

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   ```

   zsh와 PowerShell용 명령어는 [빠른 시작](/ko/guide/sandrun/quickstart)에 있습니다.

커밋할 구성 파일에는 키를 적지 마세요.

## Claude Code 구성

프로젝트 루트에 `.mcp.json` 파일을 만드세요. Claude Code가 `${SANDRUN_API_KEY}`를 환경 변수 값으로 바꾸므로 이 파일은 커밋해도 됩니다.

```json
{
  "mcpServers": {
    "delino": {
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${SANDRUN_API_KEY}" }
    }
  }
}
```

Claude Code를 시작하고 서버를 승인하세요. `/mcp`로 서버 상태를 확인할 수 있습니다.

## Codex 구성

`~/.codex/config.toml` 또는 프로젝트의 `.codex/config.toml`에 다음 테이블을 추가하세요. `env_vars`를 설정하면 Codex가 이 변수를 서버에 전달합니다.

```toml
[mcp_servers.delino]
command = "delino"
args = ["mcp", "--org", "<organization-id>"]
env_vars = ["SANDRUN_API_KEY"]
```

Codex는 기본적으로 60초가 지나면 도구 호출을 중단합니다. SandRun 도구는 늦어도 50초 안에 응답하므로 `tool_timeout_sec`를 변경할 필요가 없습니다. Codex에서 `/mcp`로 서버 상태를 확인할 수 있습니다.

## Cursor 구성

프로젝트에 `.cursor/mcp.json`을 만들거나, 모든 프로젝트에 적용하려면 `~/.cursor/mcp.json`을 만드세요.

```json
{
  "mcpServers": {
    "delino": {
      "type": "stdio",
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${env:SANDRUN_API_KEY}" }
    }
  }
}
```

이 변수가 설정된 터미널에서 Cursor를 시작하거나 사용자 계정에 변수를 설정하세요.

## 다른 에이전트 구성

로컬 서버를 시작하는 MCP 클라이언트라면 모두 SandRun을 사용할 수 있습니다. 명령어는 `delino mcp`입니다. `delino sandrun org use`로 조직을 저장했다면 `--org`를 생략할 수 있습니다.

Windows에서 에이전트가 명령어를 찾지 못하면 `delino.exe`의 전체 경로를 사용하세요.

## 옵션

| 옵션                | 효과                                                                                                                                                                              |
| ------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--org <id>`        | 선택한 Sand 서비스의 조직 ID입니다. 생략하면 각 서비스가 자체 조직 변수(`OWNSAND_ORG`, `SANDCREW_ORG`, `SANDFLOW_ORG` 또는 `SANDRUN_ORG`)를 사용한 다음 저장된 조직을 사용합니다. |
| `--service <name>`  | 서버가 노출할 서비스를 하나(`gateway`, `ownsand`, `sandcrew`, `sandflow` 또는 `sandrun`)로 제한합니다. 기본값은 `all`입니다.                                                      |
| `--pass-env <name>` | 서버의 환경 변수를 SandRun 세션에서 실행되는 각 명령에 전달합니다. 이 옵션은 여러 번 사용할 수 있습니다.                                                                          |
| `--verbose`         | 표준 오류에 더 많은 로그를 출력합니다.                                                                                                                                            |

지원되는 클라이언트에 서버를 자동으로 등록하려면 `delino mcp install claude-code`, `delino mcp install codex` 또는 `delino mcp install opencode`를 실행하세요.

빌드에 필요한 시크릿은 `--pass-env`로 전달합니다(예: `--pass-env NPM_TOKEN`). 이 변수는 서버 환경에도 있어야 하므로 구성의 `env` 또는 `env_vars`에 추가하세요. 에이전트는 다른 변수를 선택할 수 없고, 도구 결과에도 값이 들어가지 않습니다. 하지만 명령이 값을 출력하면 에이전트가 그 값을 볼 수 있습니다.

## 도구

모든 도구는 서버에 설정된 조직을 사용합니다. 호출은 최대 50초 동안 기다립니다. 더 오래 걸리는 작업은 계속 진행되고, 에이전트가 상태를 다시 조회합니다.

| 도구              | 인수                                                                                                 | 결과                                                                        |
| ----------------- | ---------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------- |
| `list_profiles`   | —                                                                                                    | 개발 세션 프로필: 이름, 게스트 시스템, 리소스, 워크스페이스 경로, 시간 제한 |
| `create_session`  | `profile`, `label`, `client_request_id`(마지막 두 개는 선택 사항)                                    | 세션 ID와 상태. 대기하지 않습니다.                                          |
| `wait_session`    | `session_id`, `wait_seconds`(선택 사항)                                                              | 세션이 실행되거나 종료된 시점 또는 대기 시간이 지난 시점의 상태             |
| `list_sessions`   | `include_ended`(선택 사항)                                                                           | 내 세션 목록                                                                |
| `get_session`     | `session_id`                                                                                         | 세션 하나의 정보                                                            |
| `delete_session`  | `session_id`                                                                                         | 최종 상태                                                                   |
| `sync`            | `session_id`, `local_path`, `force`, `wait_seconds`(마지막 세 인수는 선택 사항)                      | 복사하고, 삭제하고, 건너뛴 파일 수 또는 `transfer_id`                       |
| `exec`            | `session_id`, `command`, `cwd`, `env`, `timeout_seconds`, `wait_seconds`(마지막 네 인수는 선택 사항) | 종료 코드와 출력 또는 `running: true`와 `exec_id`                           |
| `exec_output`     | `session_id`, `exec_id`, `stdout_offset`, `stderr_offset`, `wait_seconds`(선택 사항)                 | 지정한 위치부터의 출력과 명령이 종료된 경우 종료 코드                       |
| `download`        | `session_id`, `guest_path`, `local_path`, `wait_seconds`(선택 사항)                                  | 로컬 경로, 파일 수, 바이트 수 또는 `transfer_id`                            |
| `transfer_status` | `transfer_id`, `wait_seconds`(선택 사항)                                                             | `sync` 또는 `download`의 진행 상황이나 결과                                 |

- `wait_seconds`는 0~50 사이의 정수입니다. 기본값은 50입니다.
- `command`는 프로그램과 인수의 목록입니다(예: `["npm", "test"]`). 파이프나 변수가 필요하면 에이전트가 셸을 시작합니다(예: `["sh", "-c", "npm test | tail"]`).
- `client_request_id`는 UUID v7입니다. 에이전트가 같은 ID, 프로필, 레이블로 `create_session`을 다시 호출하면 새 세션이 생기지 않고 처음 만든 세션을 받습니다.
- `timeout_seconds`는 지정한 시간이 지나면 명령을 중단합니다. 기본값은 시간 제한 없음입니다.
- `local_path`는 서버가 실행되는 디렉터리를 기준으로 한 경로이며, 이 디렉터리는 보통 프로젝트 루트입니다. 이 인수를 생략하면 `sync`는 이 디렉터리를 사용합니다.
- `exec`는 새 출력의 처음 8 KiB와 마지막 24 KiB를 반환합니다. `omitted` 필드가 나머지 출력의 위치를 알려 주며, `exec_output`으로 읽을 수 있습니다.
- 한 세션에서는 `sync`가 한 번에 하나만 실행됩니다. 실행 중일 때 같은 세션에 `sync`를 다시 호출하면 `force`를 지정해도 `failed_precondition`으로 실패합니다. 오류 메시지에는 실행 중인 `sync`의 `transfer_id`가 있으며, 에이전트는 이 값을 `transfer_status`에 전달할 수 있습니다.

파일과 명령에 적용되는 규칙과 제한은 [개발 세션](/ko/guide/sandrun/dev-sessions)과 같습니다.

## 예시: Linux에서 macOS 테스트 수정하기

Linux 컴퓨터에서 에이전트에 다음과 같이 요청합니다.

```text
The test "keychain" fails on macOS. Use the sandrun tools with the profile macos-dev.
Fix the test, run it there until it passes, and delete the session at the end.
```

에이전트는 다음 단계를 수행합니다.

1. `macos-dev` 프로필로 `create_session`을 호출한 다음, 상태가 `running`이 될 때까지 `wait_session`을 호출합니다.
2. `sync`로 작업 중인 파일을 복사합니다. 먼저 커밋하지 않아도 됩니다.
3. `["make", "test-keychain"]`으로 `exec`를 호출합니다. 결과에 실패 내용이 표시됩니다.

   ```json
   {
     "exec_id": "01a2ab47-c970-7ae1-8fbe-cc6c3912e87e",
     "running": false,
     "exit_code": 2,
     "stdout": { "text": "FAIL keychain\n", "from": 0, "to": 14 },
     "stderr": { "text": "", "from": 0, "to": 0 },
     "next_stdout_offset": 14,
     "next_stderr_offset": 0
   }
   ```

4. 내 컴퓨터의 코드를 수정하고 `sync`를 다시 호출한 다음 테스트를 반복합니다. `sync`는 변경된 파일만 전송합니다.
5. 필요한 경우 `download`로 결과물을 복사합니다.
6. 테스트가 통과하면 `delete_session`을 호출합니다.

이 워크플로를 자주 사용한다면 `CLAUDE.md`나 `AGENTS.md` 같은 프로젝트 지침 파일에 적어 두세요. 프로필과 명령어를 밝히고, 세션을 삭제하라고 에이전트에 지시하세요.

## 에이전트가 중지되면

개발 세션은 MCP 서버에 의존하지 않습니다. 에이전트나 서버가 중지되더라도 누군가 세션을 삭제하거나 시간 제한에 도달할 때까지 세션은 계속 실행됩니다. 새 대화에서 에이전트는 `list_sessions`로 이 세션을 찾을 수 있습니다. MCP 서버에는 세션을 일시 중지하거나 재개하는 도구가 없습니다. [CLI](/ko/guide/sandrun/cli)나 콘솔을 사용하세요.

진행 중인 `sync` 또는 `download`는 서버와 함께 중지됩니다. 다음 `sync`가 빠진 파일을 전송합니다.

## 보안

- 에이전트는 조직에서 내 권한으로 작업하지만, 개발 세션에만 해당합니다. 프로필, 멤버, 연동은 변경할 수 없습니다.
- 에이전트는 `sync`가 고르는 모든 파일을 업로드할 수 있고, 내 사용자 계정이 쓸 수 있는 모든 로컬 경로에 다운로드한 파일을 저장할 수 있습니다.
- 컴퓨터나 에이전트마다 만료일이 있는 API 키를 따로 만드세요. 그러면 다른 키에 영향을 주지 않고 키 하나만 폐기할 수 있습니다.

## 다음 단계

- [개발 세션](/ko/guide/sandrun/dev-sessions)
- [문제 해결](/ko/guide/sandrun/troubleshooting)
