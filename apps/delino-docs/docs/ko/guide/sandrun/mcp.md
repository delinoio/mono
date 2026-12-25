# MCP 서버

SandRun CLI에는 모델 컨텍스트 프로토콜(MCP) 서버가 포함되어 있습니다. 이 서버를 사용하면 컴퓨터에서 실행되는 코딩 에이전트가 [개발 세션](/ko/guide/sandrun/dev-sessions)을 만들고, 파일을 복사하고, 다른 시스템에서 빌드 및 테스트를 수행할 수 있습니다. 예를 들어 Linux에서 실행되는 에이전트가 macOS 테스트를 실행할 수 있습니다.

`sandrun mcp`는 에이전트의 로컬 프로세스로 실행되며 표준 입력과 출력을 사용합니다. 네트워크 포트를 열지 않습니다.

## 시작하기 전에

1. [빠른 시작](/ko/guide/sandrun/quickstart)의 설명에 따라 CLI를 설치하고 개인 API 키를 만듭니다.
2. `sandrun session profiles` 목록에 프로젝트에 필요한 도구가 포함된 프로필이 있는지 확인합니다.
3. 에이전트를 시작할 터미널에서 `SANDRUN_API_KEY`를 설정합니다. Bash에서는 다음과 같이 설정합니다.

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   ```

   zsh 및 PowerShell용 명령어는 [빠른 시작](/ko/guide/sandrun/quickstart)에서 확인할 수 있습니다.

커밋할 구성 파일에 키를 직접 작성하지 마세요.

## Claude Code 구성

프로젝트 루트에 `.mcp.json` 파일을 만듭니다. Claude Code가 `${SANDRUN_API_KEY}`를 환경 변수 값으로 대체하므로 이 파일은 커밋해도 됩니다.

```json
{
  "mcpServers": {
    "sandrun": {
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${SANDRUN_API_KEY}" }
    }
  }
}
```

Claude Code를 시작하고 서버를 승인합니다. `/mcp`로 서버 상태를 확인할 수 있습니다.

## Codex 구성

`~/.codex/config.toml` 또는 프로젝트의 `.codex/config.toml`에 다음 테이블을 추가합니다. `env_vars`는 Codex가 해당 변수를 서버에 전달하도록 허용합니다.

```toml
[mcp_servers.sandrun]
command = "sandrun"
args = ["mcp", "--org", "<organization-id>"]
env_vars = ["SANDRUN_API_KEY"]
```

Codex는 기본적으로 60초가 지나면 도구 호출을 중단합니다. SandRun 도구는 최대 50초 이내에 응답하므로 `tool_timeout_sec`를 변경할 필요가 없습니다. Codex에서 `/mcp`로 서버 상태를 확인할 수 있습니다.

## Cursor 구성

프로젝트에 `.cursor/mcp.json`을 만들거나, 모든 프로젝트에 적용하려면 `~/.cursor/mcp.json`을 만듭니다.

```json
{
  "mcpServers": {
    "sandrun": {
      "type": "stdio",
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${env:SANDRUN_API_KEY}" }
    }
  }
}
```

해당 변수가 설정된 터미널에서 Cursor를 시작하거나 사용자 계정에 변수를 설정합니다.

## 다른 에이전트 구성

로컬 서버를 시작할 수 있는 모든 MCP 클라이언트에서 SandRun을 사용할 수 있습니다. 명령어는 `sandrun mcp`입니다. `sandrun org use`로 조직을 저장했다면 `--org`를 생략할 수 있습니다.

Windows에서 에이전트가 명령어를 찾지 못하면 `sandrun.exe`의 전체 경로를 사용하세요.

## 옵션

| 옵션                | 효과                                                                                                  |
| ------------------- | ----------------------------------------------------------------------------------------------------- |
| `--org <id>`        | SandRun 조직입니다. 기본적으로 `SANDRUN_ORG`를 사용하며, 설정되지 않은 경우 저장된 조직을 사용합니다. |
| `--pass-env <name>` | 서버의 환경 변수를 세션에서 실행되는 각 명령에 전달합니다. 이 옵션은 여러 번 사용할 수 있습니다.      |
| `--verbose`         | 표준 오류에 더 많은 로그를 출력합니다.                                                                |

빌드에 필요한 비밀 정보는 `--pass-env`를 사용하여 전달합니다. 예를 들어 `--pass-env NPM_TOKEN`을 사용합니다. 해당 변수는 서버 환경에도 있어야 하므로 구성의 `env` 또는 `env_vars`에 추가하세요. 에이전트는 다른 변수를 선택할 수 없으며 도구 결과에도 변수 값이 포함되지 않습니다. 하지만 명령이 값을 출력하면 에이전트가 그 값을 볼 수 있습니다.

## 도구

모든 도구는 서버에 설정된 조직을 사용합니다. 각 호출은 최대 50초 동안 대기합니다. 작업에 더 오래 걸리면 작업은 계속 진행되고 에이전트가 상태를 다시 조회합니다.

| 도구              | 인수                                                                                                 | 결과                                                                       |
| ----------------- | ---------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------- |
| `list_profiles`   | —                                                                                                    | 개발 세션 프로필: 이름, 게스트 시스템, 리소스, 작업 공간 경로 및 시간 제한 |
| `create_session`  | `profile`, `label`(선택 사항)                                                                        | 세션 ID와 상태. 대기하지 않습니다.                                         |
| `wait_session`    | `session_id`, `wait_seconds`(선택 사항)                                                              | 세션이 실행되거나 종료된 시점 또는 대기 시간이 지난 시점의 상태            |
| `list_sessions`   | `include_ended`(선택 사항)                                                                           | 내 세션 목록                                                               |
| `get_session`     | `session_id`                                                                                         | 세션 하나의 정보                                                           |
| `delete_session`  | `session_id`                                                                                         | 최종 상태                                                                  |
| `sync`            | `session_id`, `local_path`, `force`, `wait_seconds`(마지막 세 인수는 선택 사항)                      | 복사, 삭제 및 건너뛴 파일 수 또는 `transfer_id`                            |
| `exec`            | `session_id`, `command`, `cwd`, `env`, `timeout_seconds`, `wait_seconds`(마지막 네 인수는 선택 사항) | 종료 코드와 출력 또는 `running: true`와 `exec_id`                          |
| `exec_output`     | `session_id`, `exec_id`, `stdout_offset`, `stderr_offset`, `wait_seconds`(선택 사항)                 | 지정한 위치부터의 출력과 명령이 종료된 경우 종료 코드                      |
| `download`        | `session_id`, `guest_path`, `local_path`, `wait_seconds`(선택 사항)                                  | 로컬 경로와 파일 수 및 바이트 수 또는 `transfer_id`                        |
| `transfer_status` | `transfer_id`, `wait_seconds`(선택 사항)                                                             | `sync` 또는 `download`의 진행 상황이나 결과                                |

- `wait_seconds`는 0~50 사이의 정수입니다. 기본값은 50입니다.
- `command`는 프로그램과 인수로 구성된 목록입니다. 예를 들어 `["npm", "test"]`와 같습니다. 파이프나 변수를 사용하려면 에이전트가 셸을 시작합니다. 예: `["sh", "-c", "npm test | tail"]`.
- `timeout_seconds`는 지정한 시간이 지나면 명령을 중단합니다. 기본값은 시간 제한 없음입니다.
- `local_path`는 서버가 실행되는 디렉터리를 기준으로 한 상대 경로입니다. 일반적으로 이 디렉터리는 프로젝트 루트입니다. `sync`는 이 인수를 생략하면 해당 디렉터리를 사용합니다.
- `exec`는 새 출력의 처음 8KiB와 마지막 24KiB를 반환합니다. `omitted` 필드에 나머지 출력의 위치가 표시되며, `exec_output`으로 해당 부분을 읽을 수 있습니다.

파일과 명령에 적용되는 규칙 및 제한은 [개발 세션](/ko/guide/sandrun/dev-sessions)과 동일합니다.

## 예시: Linux에서 macOS 테스트 수정하기

Linux 컴퓨터에서 에이전트에 다음과 같이 요청합니다.

```text
The test "keychain" fails on macOS. Use the sandrun tools with the profile macos-dev.
Fix the test, run it there until it passes, and delete the session at the end.
```

에이전트는 다음 단계를 수행합니다.

1. `macos-dev` 프로필로 `create_session`을 호출한 다음, 상태가 `running`이 될 때까지 `wait_session`을 호출합니다.
2. `sync`로 작업 중인 파일을 복사합니다. 파일을 커밋할 필요는 없습니다.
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

4. 사용자 컴퓨터에서 코드를 수정하고 `sync`를 다시 호출한 다음 테스트를 반복합니다. `sync`는 변경된 파일만 전송합니다.
5. 필요한 경우 `download`로 결과물을 복사합니다.
6. 테스트가 통과하면 `delete_session`을 호출합니다.

이 워크플로를 자주 사용한다면 `CLAUDE.md` 또는 `AGENTS.md`와 같은 프로젝트 지침 파일에 설명을 추가하세요. 프로필과 명령어를 명시하고 에이전트에 세션을 삭제하도록 지시하세요.

## 에이전트가 중지되면

개발 세션은 MCP 서버에 의존하지 않습니다. 에이전트나 서버가 중지되더라도 누군가 세션을 삭제하거나 시간 제한에 도달할 때까지 세션은 계속 실행됩니다. 새 대화에서 에이전트는 `list_sessions`로 해당 세션을 찾을 수 있습니다.

진행 중인 `sync` 또는 `download`는 서버와 함께 중지됩니다. 다음에 `sync`를 실행하면 누락된 파일이 전송됩니다.

## 보안

- 에이전트는 조직에서 사용자의 권한으로 작업하지만, 개발 세션에 한해서만 가능합니다. 프로필, 구성원 또는 통합 설정은 변경할 수 없습니다.
- 에이전트는 `sync`가 선택한 모든 파일을 업로드할 수 있으며, 사용자 계정에 쓰기 권한이 있는 모든 로컬 경로에 다운로드한 파일을 저장할 수 있습니다.
- 컴퓨터나 에이전트마다 만료일이 설정된 별도의 API 키를 만드세요. 그러면 다른 키에 영향을 주지 않고 특정 키만 해지할 수 있습니다.

## 다음 단계

- [개발 세션](/ko/guide/sandrun/dev-sessions)
- [문제 해결](/ko/guide/sandrun/troubleshooting)
