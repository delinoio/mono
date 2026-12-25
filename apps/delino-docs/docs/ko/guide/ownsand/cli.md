# 명령줄 도구

`ownsand`를 사용하면 터미널, 스크립트 또는 CI 작업에서 샌드박스를 만들고 사용할 수 있습니다.

## 설치 {#install}

1. 최신 [OwnSand CLI 릴리스](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)에서 시스템에 맞는 파일과 `SHA256SUMS`를 다운로드합니다.

   | 시스템  | 파일                                                     |
   | ------- | -------------------------------------------------------- |
   | Linux   | `ownsand-linux-amd64`, `ownsand-linux-arm64`             |
   | macOS   | `ownsand-darwin-arm64`, `ownsand-darwin-amd64`           |
   | Windows | `ownsand-windows-amd64.exe`, `ownsand-windows-arm64.exe` |

2. 파일의 해시를 `SHA256SUMS`의 해당 항목과 비교합니다. Linux에서는 `sha256sum --check --ignore-missing SHA256SUMS`를 실행합니다. macOS에서는 `shasum -a 256 <file>`을 실행합니다.
3. 파일 이름을 `ownsand`로 지정하여 `PATH`에 포함된 디렉터리에 넣습니다. Linux와 macOS에서는 다음을 실행합니다.

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-<system>-<architecture> /usr/local/bin/ownsand
   ```

4. `ownsand help`를 실행합니다. 명령어 목록이 출력됩니다.

CLI는 자동으로 업데이트되지 않으며 버전을 출력하는 명령어도 없습니다. 업데이트하려면 새 버전의 파일을 설치하세요.

## 로그인 {#sign-in}

CLI는 조직의 [API 키](/ko/guide/ownsand/organizations#api-keys)를 사용합니다.

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
ownsand device list
```

마지막 명령어는 조직의 기기 목록을 표시합니다. PowerShell 7에서는 다음을 실행합니다.

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
ownsand device list
```

일부 명령어는 사용자가 직접 로그인해야 하며, API 키를 사용하면 `permission_denied` 오류와 함께 요청이 거부됩니다. 아래 표에서는 이러한 명령어를 **사용자**로 표시합니다. CLI에는 사용자 로그인을 위한 `ownsand login` 명령어가 있지만, `OWNSAND_LOGTO_ENDPOINT`와 `OWNSAND_LOGTO_APP_ID` 설정이 필요하며 Delino는 이 버전에서 해당 설정값을 공개하지 않습니다. 이러한 작업에는 콘솔을 사용하세요.

## 명령어 {#commands}

모든 명령어에서 `--help`를 사용할 수 있습니다. ID는 CLI와 콘솔에 표시되는 전체 ID를 사용합니다.

### 샌드박스 및 파일

| 명령어                                           | 플래그                                                                          |
| ------------------------------------------------ | ------------------------------------------------------------------------------- |
| `ownsand sandbox create`                         | [생성 옵션](/ko/guide/ownsand/sandboxes#options) 참고. `--wait`(기본값: `true`) |
| `ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`         |
| `ownsand sandbox get <sandbox-id>`               |                                                                                 |
| `ownsand sandbox pause <sandbox-id>`             |                                                                                 |
| `ownsand sandbox resume <sandbox-id>`            |                                                                                 |
| `ownsand sandbox delete <sandbox-id>`            |                                                                                 |
| `ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                       |
| `ownsand file read <sandbox-id> <path>`          | `--to`(기본값: 표준 출력)                                                       |
| `ownsand file write <sandbox-id> <path>`         | `--from`(기본값: 표준 입력), `--mode`(기본값: `0644`)                           |

`sandbox list`의 `--state`에 사용할 수 있는 값은 `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` 또는 `unreachable`입니다. `exec`와 `file`에 관한 설명은 [명령어 및 파일](/ko/guide/ownsand/commands-and-files)을 참고하세요.

### 스냅샷 및 템플릿

| 명령어                                  | 플래그                                                 |
| --------------------------------------- | ------------------------------------------------------ |
| `ownsand snapshot create <sandbox-id>`  |                                                        |
| `ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `ownsand snapshot get <snapshot-id>`    |                                                        |
| `ownsand snapshot export <snapshot-id>` |                                                        |
| `ownsand snapshot delete <snapshot-id>` |                                                        |
| `ownsand template create`               | `--snapshot`(필수), `--name`(필수)                     |
| `ownsand template list`                 | `--page-size`, `--page-token`                          |
| `ownsand template delete <template-id>` |                                                        |

### 기기

| 명령어                                       | 접근 방식 | 플래그                                                                                                                       |
| -------------------------------------------- | --------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `ownsand device list`                        | API 키    | `--state`(`online`, `offline` 또는 `removed`), `--page-size`, `--page-token`                                                 |
| `ownsand device get <device-id>`             | API 키    |                                                                                                                              |
| `ownsand device set-limits <device-id>`      | 사용자    | `--vcpu`, `--memory`(MiB), `--disk`(GiB)는 필수입니다. `--vcpu-overcommit`(100~400, 25 단위)을 생략하면 현재 값이 유지됩니다 |
| `ownsand device remove <device-id>`          | 사용자    |                                                                                                                              |
| `ownsand enrollment-token create`            | 사용자    | `--ttl`(기본값: `1h`, 최대 `24h`)                                                                                            |
| `ownsand enrollment-token list`              | 사용자    | `--page-size`, `--page-token`                                                                                                |
| `ownsand enrollment-token revoke <token-id>` | 사용자    |                                                                                                                              |
| `ownsand agent-version get`                  | API 키    |                                                                                                                              |
| `ownsand agent-version set`                  | 사용자    | `--mode`(`follow-default`, `pin` 또는 `hold`), `--version`(`pin`에서만 사용)                                                 |

`device get --format json`은 기기의 하이퍼바이저 검사 결과와 세부 정보를 표시합니다.

### 조직

| 명령어                                             | 접근 방식 | 플래그                                              |
| -------------------------------------------------- | --------- | --------------------------------------------------- |
| `ownsand billing status`                           | API 키    | API 키를 사용하면 잔액과 사용량이 표시되지 않습니다 |
| `ownsand org list`                                 | 사용자    | `--page-size`, `--page-token`                       |
| `ownsand org create`                               | 사용자    | `--name`(필수)                                      |
| `ownsand org get`                                  | 사용자    |                                                     |
| `ownsand org transfer <user-id>`                   | 사용자    |                                                     |
| `ownsand org delete`                               | 사용자    |                                                     |
| `ownsand member list`                              | 사용자    | `--page-size`, `--page-token`                       |
| `ownsand member invite`                            | 사용자    | `--role`(`member` 또는 `admin`, 기본값: `member`)   |
| `ownsand member invitations`                       | 사용자    | `--page-size`, `--page-token`                       |
| `ownsand member revoke-invitation <invitation-id>` | 사용자    |                                                     |
| `ownsand member accept`                            | 사용자    | `--secret-file`(기본값: 표준 입력)                  |
| `ownsand member set-role <user-id>`                | 사용자    | `--role`(필수)                                      |
| `ownsand member remove <user-id>`                  | 사용자    |                                                     |
| `ownsand api-key create`                           | 사용자    | `--name`(필수)                                      |
| `ownsand api-key list`                             | 사용자    | `--page-size`, `--page-token`                       |
| `ownsand api-key revoke <api-key-id>`              | 사용자    |                                                     |
| `ownsand login`, `ownsand logout`                  |           | [로그인](#sign-in) 참고                             |

**경고:** `delete`, `remove`, `revoke` 명령어는 확인을 요청하지 않습니다.

## 전역 플래그 및 변수 {#global-flags}

| 플래그                | 변수                | 기본값                          | 설명                                                                                                            |
| --------------------- | ------------------- | ------------------------------- | --------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | 없음                            | API 키. 해당 플래그는 없습니다                                                                                  |
| `--org <id>`          | `OWNSAND_ORG`       | 없음                            | 조직 ID                                                                                                         |
| `--format text\|json` |                     | `text`                          | 출력 형식                                                                                                       |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` 또는 `relay`. [직접 연결 및 릴레이](/ko/guide/ownsand/commands-and-files#transport) 참고 |
| `--verbose`           |                     | 꺼짐                            | 진단 정보를 표준 오류에 기록                                                                                    |
| `--no-color`          | `NO_COLOR`          | 색상 켜짐                       | 색상 끄기                                                                                                       |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | OwnSand API 주소                                                                                                |

플래그는 해당 변수보다 우선합니다. `--verbose`로 출력되는 진단 정보에는 인증 정보, 명령어, 출력 또는 파일 내용이 포함되지 않습니다.

## 스크립트에서의 출력 {#scripts}

- `--format json`을 사용하면 CLI는 JSON 객체 하나를 출력합니다. 필드 이름은 `sandbox_id` 형식이고 상태는 `SANDBOX_STATE_RUNNING` 형식이며, `memory_mib`와 같은 큰 정수는 문자열로 표시됩니다.
- 목록에는 최대 50개의 항목이 포함되며, `--page-size`를 사용하면 최대 200개까지 포함됩니다. 항목이 더 있으면 JSON에 `next_page_token` 필드가 포함됩니다. 텍스트 형식에서는 CLI가 `More results: pass --page-token <token>`을 출력합니다. 이 값을 `--page-token`에 전달하세요.
- 결과는 표준 출력으로 전송됩니다. 메시지와 오류는 표준 오류로 전송됩니다.

다음 예시에서는 목록의 첫 페이지에서 `owner=ci` 라벨이 있는 실행 중인 샌드박스를 모두 삭제합니다.

```bash
ownsand sandbox list --state running --page-size 200 --format json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do ownsand sandbox delete "$id" </dev/null; done
```

### 종료 상태

| 상태  | 의미                                                                  |
| ----- | --------------------------------------------------------------------- |
| `0`   | 성공                                                                  |
| `1`   | 작업에 실패했습니다. 표준 오류의 메시지에서 원인을 확인할 수 있습니다 |
| `2`   | 명령어나 플래그가 잘못되었습니다. CLI가 요청을 보내지 않았습니다      |
| `130` | Ctrl+C를 눌렀습니다                                                   |

`sandbox exec`에는 [별도의 종료 상태](/ko/guide/ownsand/commands-and-files#exit-status)가 있습니다.

## 다음 단계

- [샌드박스](/ko/guide/ownsand/sandboxes): 생성 옵션 및 상태.
- [문제 해결](/ko/guide/ownsand/troubleshooting): 오류 메시지.
