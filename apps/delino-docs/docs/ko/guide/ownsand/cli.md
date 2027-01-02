# 명령줄 도구

`delino ownsand` 명령으로 터미널, 스크립트 또는 CI 작업에서 샌드박스를 만들고 사용할 수 있습니다.

## 설치 {#install}

1. 최신 [Delino CLI 릴리스](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)에서 시스템에 맞는 파일과 `SHA256SUMS`를 다운로드합니다.

   | 시스템  | 파일                                                   |
   | ------- | ------------------------------------------------------ |
   | Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
   | macOS   | `delino-darwin-arm64`, `delino-darwin-amd64`           |
   | Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

2. 파일의 해시를 `SHA256SUMS`의 해당 항목과 비교합니다. Linux에서는 `sha256sum --check --ignore-missing SHA256SUMS`를 실행합니다. macOS에서는 `shasum -a 256 <file>`을 실행합니다.
3. 파일 이름을 `delino`로 지정하고 `PATH`에 포함된 디렉터리에 넣습니다. Linux와 macOS에서는 다음 명령을 실행합니다.

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
   ```

4. `delino ownsand help`를 실행합니다. 명령 목록이 출력됩니다.

같은 파일에 [SandRun](/ko/guide/sandrun/cli), [SandCrew](/ko/guide/sandcrew), [SandFlow](/ko/guide/sandflow) 명령뿐만 아니라 `delino mcp`, `delino whoami`, `delino version` 같은 공통 명령도 포함되어 있습니다. CLI는 자동으로 업데이트되지 않습니다. 업데이트하려면 새 버전의 파일을 설치하세요.

## 로그인 {#sign-in}

CLI는 조직 또는 개인 [API 키](/ko/guide/ownsand/organizations#api-keys)를 사용합니다.

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
delino ownsand device list
```

마지막 명령은 조직의 기기 목록을 표시합니다. PowerShell 7에서는 다음 명령을 실행합니다.

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
delino ownsand device list
```

일부 명령은 로그인한 사용자만 실행할 수 있으며, API 키를 사용하면 `permission_denied` 오류로 거부됩니다. 아래 표에서는 이러한 명령을 **사용자**로 표시합니다. CLI에는 사용자 로그인을 위한 `delino login` 명령이 있지만, `DELINO_LOGTO_ENDPOINT`와 `DELINO_LOGTO_APP_ID` 설정이 필요하며 Delino는 이 버전에서 해당 설정값을 공개하지 않습니다. 이러한 작업에는 콘솔을 사용하세요.

## 명령 {#commands}

모든 명령에서 `--help`를 사용할 수 있습니다. ID는 CLI와 콘솔에 표시되는 전체 ID를 입력하세요.

### 샌드박스 및 파일

| 명령                                                    | 플래그                                                                         |
| ------------------------------------------------------- | ------------------------------------------------------------------------------ |
| `delino ownsand sandbox create`                         | [생성 옵션](/ko/guide/ownsand/sandboxes#options) 참조. `--wait`(기본값 `true`) |
| `delino ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`        |
| `delino ownsand sandbox get <sandbox-id>`               |                                                                                |
| `delino ownsand sandbox pause <sandbox-id>`             |                                                                                |
| `delino ownsand sandbox resume <sandbox-id>`            |                                                                                |
| `delino ownsand sandbox delete <sandbox-id>`            |                                                                                |
| `delino ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                      |
| `delino ownsand file read <sandbox-id> <path>`          | `--to`(기본값: 표준 출력)                                                      |
| `delino ownsand file write <sandbox-id> <path>`         | `--from`(기본값: 표준 입력), `--mode`(기본값 `0644`)                           |

`sandbox list`의 `--state`에 사용할 수 있는 값은 `queued`, `creating`, `running`, `paused`, `deleting`, `deleted`, `failed`, `unreachable`입니다. [명령 및 파일](/ko/guide/ownsand/commands-and-files)에서 `exec`와 `file`을 설명합니다.

### 웜 풀

| 명령                                        | 플래그                                                                                                                                         |
| ------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand pool create`                | `--name`(필수), `--target-count`(`0`~`50`, 필수) 및 `--priority`, `--max-queue-wait`를 제외한 [생성 옵션](/ko/guide/ownsand/sandboxes#options) |
| `delino ownsand pool list`                  | `--page-size`, `--page-token`                                                                                                                  |
| `delino ownsand pool get <warm-pool-id>`    |                                                                                                                                                |
| `delino ownsand pool update <warm-pool-id>` | `--target-count`, `--idle-ttl`, `--max-ttl`, `--clear-max-ttl`, `--label`, `--clear-labels`                                                    |
| `delino ownsand pool delete <warm-pool-id>` |                                                                                                                                                |

### 스냅샷 및 템플릿

| 명령                                           | 플래그                                                 |
| ---------------------------------------------- | ------------------------------------------------------ |
| `delino ownsand snapshot create <sandbox-id>`  |                                                        |
| `delino ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `delino ownsand snapshot get <snapshot-id>`    |                                                        |
| `delino ownsand snapshot export <snapshot-id>` |                                                        |
| `delino ownsand snapshot delete <snapshot-id>` |                                                        |
| `delino ownsand template create`               | `--snapshot`(필수), `--name`(필수)                     |
| `delino ownsand template list`                 | `--page-size`, `--page-token`                          |
| `delino ownsand template delete <template-id>` |                                                        |

### 기기

| 명령                                                | 접근 권한 | 플래그                                                                                                                       |
| --------------------------------------------------- | --------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand device list`                        | API 키    | `--state`(`online`, `offline` 또는 `removed`), `--page-size`, `--page-token`                                                 |
| `delino ownsand device get <device-id>`             | API 키    |                                                                                                                              |
| `delino ownsand device set-limits <device-id>`      | 사용자    | `--vcpu`, `--memory`(MiB), `--disk`(GiB)는 필수입니다. `--vcpu-overcommit`(100~400, 25 단위)을 생략하면 현재 값이 유지됩니다 |
| `delino ownsand device remove <device-id>`          | 사용자    |                                                                                                                              |
| `delino ownsand enrollment-token create`            | 사용자    | `--ttl`(기본값 `1h`, 최대 `24h`)                                                                                             |
| `delino ownsand enrollment-token list`              | 사용자    | `--page-size`, `--page-token`                                                                                                |
| `delino ownsand enrollment-token revoke <token-id>` | 사용자    |                                                                                                                              |
| `delino ownsand agent-version get`                  | API 키    |                                                                                                                              |
| `delino ownsand agent-version set`                  | 사용자    | `--mode`(`follow-default`, `pin` 또는 `hold`), `--version`(`pin`인 경우에만 사용)                                            |

`device get --output json`은 기기의 하이퍼바이저 검사 결과와 세부 정보를 표시합니다.

### 조직

[Delino Console](https://console.delino.io)의 **설정** → **멤버**에서 팀 멤버를 관리하세요. 소유자만 관리자를 지정하거나 소유권을 이전할 수 있습니다. 관리자는 일반 멤버를 제거할 수 있습니다. 소유자는 모든 제품의 관리자입니다. 조직 관리자를 포함한 다른 멤버에게는 소유자가 **설정** → **권한**에서 제품별로 접근 권한을 부여합니다.

| 명령                                                           | 접근 권한 | 플래그                                                              |
| -------------------------------------------------------------- | --------- | ------------------------------------------------------------------- |
| `delino ownsand billing status`                                | API 키    | API 키를 사용하면 잔액과 사용량이 표시되지 않습니다                 |
| `delino ownsand org list`                                      | 사용자    | `--page-size`, `--page-token`                                       |
| `delino ownsand org get`                                       | 사용자    |                                                                     |
| `delino ownsand api-key create`                                | 사용자    | `--name`(필수). 조직 API 키 전용(소유자 또는 관리자)                |
| `delino ownsand api-key list`                                  | 사용자    | `--page-size`, `--page-token`. 조직 API 키 전용(소유자 또는 관리자) |
| `delino ownsand api-key revoke <api-key-id>`                   | 사용자    | 조직 API 키 전용(소유자 또는 관리자)                                |
| `delino login`, `delino logout`, `delino whoami`, `delino mcp` |           | 공통 CLI 명령. [로그인](#sign-in) 참고                              |

`api-key` 하위 명령은 조직 API 키만 관리합니다. 개인 API 키를 관리하려면 콘솔을 사용하세요.

**경고:** `delete`, `remove`, `revoke` 명령은 실행 전에 확인을 요청하지 않습니다.

## 전역 플래그 및 변수 {#global-flags}

| 플래그                | 변수                | 기본값                          | 설명                                                                                                            |
| --------------------- | ------------------- | ------------------------------- | --------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | 없음                            | API 키. 해당하는 플래그는 없습니다                                                                              |
| `--org <id>`          | `OWNSAND_ORG`       | 없음                            | 조직 ID                                                                                                         |
| `--output text\|json` |                     | `text`                          | 출력 형식                                                                                                       |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` 또는 `relay`. [직접 연결 및 릴레이](/ko/guide/ownsand/commands-and-files#transport) 참조 |
| `--verbose`           |                     | 꺼짐                            | 진단 메시지를 표준 오류로 출력                                                                                  |
| `--no-color`          | `NO_COLOR`          | 색상 켜짐                       | 색상 끄기                                                                                                       |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | OwnSand API 주소                                                                                                |

플래그가 해당 변수보다 우선합니다. `--verbose`의 진단 메시지에는 자격 증명, 명령, 출력, 파일 내용이 포함되지 않습니다.

## 스크립트에서의 출력 {#scripts}

- `--output json`을 사용하면 CLI는 JSON 객체 하나를 출력합니다. 단, `sandbox exec`는 예외로, 이벤트마다 [한 줄에 JSON 객체 하나를 출력](/ko/guide/ownsand/commands-and-files#run-a-command)하며 마지막 줄이 결과(`exited`, `failed`, `sandbox_ended` 또는 `data_path_error`)입니다. 필드 이름은 `sandbox_id` 형식이고 상태는 `SANDBOX_STATE_RUNNING` 형식이며, `memory_mib`와 같은 큰 정수는 문자열로 표시됩니다.
- 목록에는 최대 50개 항목이 표시되며, `--page-size`를 사용하면 최대 200개까지 표시됩니다. 항목이 더 있으면 JSON에 `next_page_token` 필드가 포함됩니다. 텍스트 형식에서는 CLI가 `More results: pass --page-token <token>`을 출력합니다. 이 값을 `--page-token`에 전달하세요.
- 결과는 표준 출력으로, 메시지와 오류는 표준 오류로 출력됩니다.

다음 예시는 목록의 첫 페이지에서 `owner=ci` 라벨이 지정된 실행 중인 샌드박스를 모두 삭제합니다.

```bash
delino ownsand sandbox list --state running --page-size 200 --output json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do delino ownsand sandbox delete "$id" </dev/null; done
```

### 종료 상태

| 상태  | 의미                                                                         |
| ----- | ---------------------------------------------------------------------------- |
| `0`   | 성공                                                                         |
| `1`   | 작업에 실패했습니다. 표준 오류로 출력된 메시지에서 이유를 확인할 수 있습니다 |
| `2`   | 명령 또는 플래그가 잘못되었습니다. CLI가 요청을 보내지 않았습니다            |
| `130` | Ctrl+C를 눌렀습니다                                                          |

`sandbox exec`에는 [별도의 종료 상태](/ko/guide/ownsand/commands-and-files#exit-status)가 있습니다.

## 다음 단계

- [샌드박스](/ko/guide/ownsand/sandboxes): 생성 옵션과 상태.
- [문제 해결](/ko/guide/ownsand/troubleshooting): 오류 메시지.
