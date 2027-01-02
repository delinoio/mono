# CLI 레퍼런스

`delino sandrun` 명령어로 터미널이나 스크립트에서 개발 세션을 사용합니다. Delino CLI에는 코딩 에이전트용 [MCP 서버](/ko/guide/sandrun/mcp)도 포함되어 있습니다.

## 설치와 업데이트

[Delino CLI 릴리스](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)에서 시스템에 맞는 파일을 다운로드하세요. 이 파일에는 [OwnSand](/ko/guide/ownsand/cli), [SandCrew](/ko/guide/sandcrew), [SandFlow](/ko/guide/sandflow) 명령도 포함되어 있습니다.

| 시스템  | 파일                                                   |
| ------- | ------------------------------------------------------ |
| Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
| macOS   | `delino-darwin-amd64`, `delino-darwin-arm64`           |
| Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

각 릴리스에는 `SHA256SUMS`도 있습니다. Linux에서는 다운로드한 파일이 있는 디렉터리에서 다음 명령어로 파일을 검증하세요.

```sh
sha256sum --ignore-missing -c SHA256SUMS
```

macOS에서는 `shasum -a 256 --ignore-missing -c SHA256SUMS`를 사용하세요.

그런 다음 파일을 설치하세요. Linux와 macOS에서는 다음 명령어를 사용합니다.

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
```

CLI는 자동으로 업데이트되지 않습니다. 업데이트하려면 최신 릴리스의 파일을 설치하세요. 제거하려면 파일과 구성 디렉터리를 삭제하세요.

## 인증

CLI를 사용하려면 `SANDRUN_API_KEY` 환경 변수에 [개인 API 키](/ko/guide/sandrun/organization)를 설정해야 합니다. 컴퓨터의 다른 사용자가 명령줄을 볼 수 있으므로 키를 지정하는 플래그는 없습니다.

개인 API 키는 `delino sandrun session`과 `delino mcp`에서만 사용할 수 있습니다. 데이터를 읽거나 변경하는 다른 명령어는 모두 `delino login`으로 로그인해야 합니다. 로그인에 필요한 애플리케이션 ID를 Delino가 이 버전에서 공개하지 않으므로, `delino login`은 다음 오류와 함께 중단됩니다.

```text
error: logto: the tenant endpoint and the application ID are required (DELINO_LOGTO_ENDPOINT and DELINO_LOGTO_APP_ID)
```

다음 작업에는 [콘솔](https://console.delino.io/products/sandrun)을 사용하세요.

| 명령어                        | 콘솔 페이지                          |
| ----------------------------- | ------------------------------------ |
| `org list`                    | 조직 전환 메뉴와 **설정** → **멤버** |
| `org-settings`                | **SandRun** → **설정**               |
| `github`                      | **연동**                             |
| `profile`                     | **러너 프로필**                      |
| `request`, `runner`, `status` | **요청**, **러너**, **개요**         |
| `api-key`                     | **API 키**                           |

## 조직 선택

**OwnSand** → **설정**에서 조직 ID를 복사하세요. SandRun도 같은 ID를 사용합니다. URL의 조직 이름은 ID가 아닌 슬러그입니다.

CLI는 다음 중 가장 먼저 찾은 값을 사용합니다.

1. `--org <organization-id>` 플래그
2. `SANDRUN_ORG` 환경 변수
3. `delino sandrun org use <organization-id>`로 저장한 ID

API 키를 사용할 때는 키를 만든 조직을 지정하세요. 다른 조직을 지정하면 CLI에 `not_found: organization not found`가 표시됩니다.

## 전역 플래그

| 플래그                | 효과                                                                        |
| --------------------- | --------------------------------------------------------------------------- |
| `--org <id>`          | 조직을 선택합니다.                                                          |
| `--output text\|json` | 출력 형식을 선택합니다. 기본값은 `text`입니다.                              |
| `--no-color`          | 색상 표시를 끕니다.                                                         |
| `--verbose`           | 디버그 로그를 표준 오류로 출력합니다.                                       |
| `--api-url <url>`     | 다른 API 주소를 사용합니다. 기본값은 `https://sandrun.api.delino.io`입니다. |

전역 플래그는 명령어 앞이나 뒤에 지정할 수 있습니다. `--` 구분 기호가 있는 명령어에서는 구분 기호 앞에 지정하세요.

## 세션 명령어

| 명령어                                                                      | 기능                                                                     |
| --------------------------------------------------------------------------- | ------------------------------------------------------------------------ |
| `delino sandrun session profiles`                                           | 개발 세션용 러너 프로필 목록을 표시합니다.                               |
| `delino sandrun session create [flags] <profile-name>`                      | 세션을 만들고 정보를 출력합니다.                                         |
| `delino sandrun session wait [flags] <session-id>`                          | 세션이 실행되거나 종료될 때까지 기다립니다.                              |
| `delino sandrun session list [flags]`                                       | 아직 종료되지 않은 내 세션 목록을 표시합니다.                            |
| `delino sandrun session get <session-id>`                                   | 세션 하나의 정보를 출력합니다.                                           |
| `delino sandrun session sync [flags] <session-id> [<local-dir>]`            | Git 작업 트리를 워크스페이스에 복사합니다. 기본값은 현재 디렉터리입니다. |
| `delino sandrun session exec [flags] <session-id> -- <command> [arguments]` | 명령어를 실행합니다.                                                     |
| `delino sandrun session attach [flags] <session-id> <exec-id>`              | `exec`로 시작한 명령어의 출력과 결과를 표시합니다.                       |
| `delino sandrun session download <session-id> <guest-path> <local-path>`    | 파일이나 디렉터리를 내 컴퓨터로 복사합니다.                              |
| `delino sandrun session pause <session-id>`                                 | 세션을 일시 중지합니다.                                                  |
| `delino sandrun session resume <session-id>`                                | 일시 중지된 세션을 대기열에 넣어 다시 실행합니다.                        |
| `delino sandrun session delete <session-id>`                                | 세션을 삭제하거나 대기 중인 세션을 취소합니다.                           |

| 명령어   | 플래그                       | 기본값       | 효과                                                  |
| -------- | ---------------------------- | ------------ | ----------------------------------------------------- |
| `create` | `--label <text>`             | —            | 표시 이름(최대 100자)                                 |
| `create` | `--client-request-id <uuid>` | —            | 재시도 시 같은 세션이 반환되게 하는 UUID v7           |
| `create` | `--wait <duration>`          | 대기 안 함   | 세션이 실행되거나 종료될 때까지 기다립니다.           |
| `wait`   | `--timeout <duration>`       | 제한 없음    | 지정한 시간이 지나면 대기를 중지합니다.               |
| `list`   | `--all`                      | 꺼짐         | 다른 멤버의 세션도 포함합니다.                        |
| `list`   | `--include-ended`            | 꺼짐         | 종료된 세션도 포함합니다.                             |
| `sync`   | `--force`                    | 꺼짐         | 중단된 `sync`의 잠금을 해제합니다.                    |
| `exec`   | `--cwd <directory>`          | 워크스페이스 | 명령어를 실행할 디렉터리                              |
| `exec`   | `--env KEY=VALUE`            | —            | 환경 변수입니다. 플래그를 여러 번 지정할 수 있습니다. |
| `exec`   | `--timeout <duration>`       | 제한 없음    | 지정한 시간이 지나면 명령어를 중지합니다.             |
| `attach` | `--stdout-offset <bytes>`    | `0`          | 표준 출력에서 표시할 첫 번째 바이트 위치              |
| `attach` | `--stderr-offset <bytes>`    | `0`          | 표준 오류에서 표시할 첫 번째 바이트 위치              |

시간은 `30s`, `10m`, `2h`, `1h30m`처럼 숫자에 단위를 붙여 지정합니다. 일 단위는 `2d`처럼 정수로 지정하세요.

명령어 사용 방법은 [개발 세션](/ko/guide/sandrun/dev-sessions)에서 설명합니다.

## 기타 명령어

| 명령어                                              | 기능                                                                                                                       |
| --------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| `delino mcp [--service <name>] [--pass-env <name>]` | [MCP 서버](/ko/guide/sandrun/mcp)를 시작합니다.                                                                            |
| `delino mcp install claude-code\|codex\|opencode`   | 선택한 클라이언트에 Delino MCP 서버를 등록합니다.                                                                          |
| `delino sandrun org use <organization-id>`          | 기본 조직을 저장합니다. API 키를 사용하면 CLI가 ID를 확인하지 않고 저장합니다.                                             |
| `delino sandrun version`                            | 버전을 출력합니다.                                                                                                         |
| `delino sandrun help`                               | 모든 명령어 목록을 표시합니다. 한 명령어의 플래그를 보려면 `delino sandrun session exec --help`처럼 `--help`를 사용하세요. |

## 환경 변수

| 변수                | 용도                                                          |
| ------------------- | ------------------------------------------------------------- |
| `SANDRUN_API_KEY`   | 개인 API 키                                                   |
| `SANDRUN_ORG`       | 조직 ID                                                       |
| `SANDRUN_API_URL`   | API 주소(`--api-url`과 동일)                                  |
| `DELINO_CONFIG_DIR` | 기본 경로 대신 사용할 Delino 공용 구성 디렉터리를 지정합니다. |
| `NO_COLOR`          | 색상 표시를 끕니다.                                           |

CLI는 기본적으로 선택한 조직을 Linux에서는 `~/.config/delino/sandrun/config.json`, macOS에서는 `~/Library/Application Support/delino/sandrun/config.json`, Windows에서는 `%AppData%\delino\sandrun\config.json`에 저장합니다. `DELINO_CONFIG_DIR`를 설정하면 `$DELINO_CONFIG_DIR/sandrun/config.json`에 저장합니다. CLI는 API 키를 저장하지 않습니다.

## 종료 코드

| 코드  | 의미                                                         |
| ----- | ------------------------------------------------------------ |
| `0`   | 성공                                                         |
| `1`   | 작업에 실패했거나 대기가 끝났을 때 세션이 실행 중이 아니었음 |
| `2`   | 명령줄이 올바르지 않음                                       |
| `130` | 사용자가 `exec` 또는 `attach`를 중단함                       |

텍스트 형식에서 `session exec`와 `session attach`는 실행한 명령어의 종료 코드 또는 다음 코드 중 하나로 종료됩니다.

| 코드      | 의미                                                        |
| --------- | ----------------------------------------------------------- |
| `124`     | `--timeout`으로 지정한 시간이 지나 명령어가 중지되었습니다. |
| `125`     | 명령어가 끝나기 전에 세션이 종료되었습니다.                 |
| `127`     | 프로그램이 없는 등의 이유로 명령어가 시작되지 못했습니다.   |
| `128` + n | 시그널 n에 의해 명령어가 종료되었습니다.                    |
| `255`     | 연결에 실패했거나 출력의 일부가 유실되었습니다.             |

명령어가 직접 이 코드를 반환할 수도 있습니다. 스크립트에서 정확한 결과를 알려면 JSON 형식을 사용하세요.

## JSON 출력

`--output json`을 지정하면 각 명령어는 JSON을 표준 출력으로 내보냅니다. 오류는 텍스트 형식으로 표준 오류에 출력됩니다.

목록에는 배열이 담긴 필드가 하나 있습니다.

```sh
delino sandrun session list --output json | jq -r '.dev_sessions[] | "\(.dev_session_id) \(.state)"'
```

`session exec`와 `session attach`는 한 줄에 객체 하나를 출력합니다. 이 형식에서는 `stream_error`가 발생했거나 출력의 일부가 유실되면 CLI가 `255`로 종료됩니다. 그 밖의 경우에는 최종 결과를 받은 뒤 `0`으로 종료됩니다. 명령어의 결과는 `exit_code`에서 확인하세요.

```text
{"event":"started","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6"}
{"data":"ok\n","event":"stdout","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","offset":0}
{"event":"exited","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","exit_code":0,"incomplete":false,"stderr_offset":0,"stdout_offset":3,"timed_out":false}
```

| 이벤트             | 의미                                                                                          |
| ------------------ | --------------------------------------------------------------------------------------------- |
| `started`          | 명령어가 시작되었습니다.                                                                      |
| `stdout`, `stderr` | `data`에 출력의 일부가, `offset`에 그 위치가 들어 있습니다.                                   |
| `output_truncated` | 출력의 일부가 더 이상 남아 있지 않습니다.                                                     |
| `exited`           | 명령어가 종료되었습니다. `exit_code` 또는 `signal`과 함께 `timed_out`이 있습니다.             |
| `failed`           | 명령어가 시작되지 못했습니다. `reason`과 `message`가 원인을 알려 줍니다.                      |
| `sandbox_ended`    | 명령어가 끝나기 전에 세션이 종료되었습니다.                                                   |
| `stream_error`     | 연결에 실패했지만 명령어는 계속 실행 중일 수 있습니다. 오프셋을 지정해 `attach`를 사용하세요. |
