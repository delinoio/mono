# 문제 해결

화면에 보이는 상태나 메시지를 찾으세요. [SandRun 콘솔](https://sandrun.delino.io)의 **요청**과 **러너** 페이지에서 실패한 작업의 **종료 사유**를 볼 수 있습니다. 모든 상태와 사유는 [대기열과 러너](/ko/guide/sandrun/queue)에서 설명합니다.

## 설정

| 메시지 또는 문제                                                                                | 원인 및 해결 방법                                                                                           |
| ----------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| `invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)`                    | 다른 유형의 키를 입력했습니다. 키는 SandRun이 아니라 OwnSand 콘솔에서 만드세요.                             |
| `invalid ownsand_api_key: OwnSand rejected the key`                                             | 키가 올바르지 않거나 폐기되었습니다. 새 키를 만드세요.                                                      |
| `invalid ownsand_api_key: the key does not belong to OwnSand organization ...`                  | 조직 ID와 키가 서로 다른 조직의 것입니다.                                                                   |
| `another SandRun organization links this OwnSand organization`                                  | OwnSand 조직 하나는 SandRun 조직 하나에만 연결할 수 있습니다. 다른 연결을 먼저 해제하세요.                  |
| **요청 배정이 중단되었습니다**                                                                  | 저장된 API 키를 OwnSand가 거부했습니다. [키를 교체하세요](/ko/guide/sandrun/ownsand-link).                  |
| **기기 풀**에 **기기 없음** 표시                                                                | OwnSand 조직에 기기가 없습니다. [기기를 추가하세요](/ko/guide/ownsand/quickstart).                          |
| `invalid state: unknown, expired, already used or created by another user or organization; ...` | GitHub 설치 링크를 만든 지 10분이 넘었거나 이미 사용한 링크입니다. **GitHub 연결**을 다시 선택하세요.       |
| `the installation is on a personal account; ...`                                                | GitHub 조직에 앱을 설치하세요.                                                                              |
| `the installation is linked to another SandRun organization`                                    | 먼저 다른 SandRun 조직에서 연결을 해제하세요.                                                               |
| `invalid source.ownsand_template_id: the linked OwnSand organization has no such template`      | 템플릿 ID가 올바르지 않거나 템플릿이 다른 OwnSand 조직에 있습니다. 스냅샷 ID가 아닌 템플릿 ID를 입력하세요. |
| `a runner profile names this agent integration; delete the profile first`                       | 먼저 이 연동의 러너 프로필을 삭제하세요.                                                                    |

## 요청이 대기열에 계속 남아 있는 경우

1. 콘솔에 **요청 배정이 중단되었습니다** 메시지가 표시되면 OwnSand API 키를 교체하세요.
2. **개요** 페이지에서 **기기 풀**을 확인하세요. **온라인** 상태이고 프로필에 필요한 만큼 vCPU, 메모리, 디스크 여유가 있는 기기가 있어야 합니다. SandRun이 만들지 않은 샌드박스도 리소스를 사용합니다.
3. macOS라면 Mac에 있는 macOS 샌드박스 수를 세어 보세요. 최대 두 개입니다. macOS 템플릿을 사용하면 원본이 같은 샌드박스는 하나만 실행할 수 있고, 템플릿을 만든 샌드박스도 여기에 들어갑니다. [러너 이미지](/ko/guide/sandrun/images)를 참조하세요.
4. 러너가 **생성 중** 상태에 머물러 있으면 OwnSand에서 결제 상태를 확인하세요. 크레딧이나 활성 구독이 없으면 OwnSand가 새 샌드박스를 거부합니다. [결제 문제](/ko/guide/accounts-billing/non-payment)를 해결하면 요청이 계속 진행됩니다.
5. 다른 요청의 우선순위가 더 높으면 기다리거나 프로필에서 우선순위를 변경하세요. 변경 사항은 새 요청에만 적용됩니다.

## 조건을 충족하는 기기 없음

비어 있더라도 프로필을 실행할 수 있는 기기가 없습니다. 흔한 원인은 다음과 같습니다.

- 프로필에 필요한 vCPU, 메모리, 디스크가 모든 기기의 한도를 넘습니다.
- OwnSand에서 기기의 한도를 설정하지 않았습니다. 새 기기는 관리자가 한도를 설정할 때까지 샌드박스를 실행하지 않습니다.
- 게스트 OS가 macOS이지만 macOS 기본 이미지가 있는 Apple Silicon 탑재 Mac이 없습니다.
- 템플릿이 내보내지 않은 스냅샷으로 만들어졌고, 그 스냅샷이 있는 기기를 조직에서 더 이상 사용할 수 없습니다.
- 템플릿의 아키텍처가 기기의 아키텍처와 다릅니다.

## 러너 시작 실패

SandRun이 세 번 시도했습니다. 콘솔은 자세한 원인을 보여 주지 않습니다. OwnSand에서 같은 소스로 샌드박스를 만들고 다음을 확인하세요.

1. 이미지에 [이 작업 유형에 필요한 도구](/ko/guide/sandrun/images)가 모두 있는지 확인하세요. BusyBox만 있는 Linux 기본 이미지에서는 GitHub Actions 작업이나 에이전트 세션을 실행할 수 없습니다.
2. 샌드박스가 인터넷에 연결할 수 있고 `github.com`, `claude.ai`, `cursor.com` 또는 `cli.devin.ai`에서 다운로드할 수 있는지 확인하세요.
3. 프로필의 디스크 크기가 템플릿의 디스크 크기 이상이고 러너 프로그램을 위한 여유 공간이 있는지 확인하세요.
4. 개발 세션이라면 작업 공간 경로가 기존 파일의 경로가 아닌지 확인하세요.
5. OwnSand 템플릿이라면 템플릿이 아직 있는지 확인하세요.

## GitHub Actions

| 문제                                                                                    | 원인 및 해결 방법                                                                                                                                                                                                   |
| --------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| GitHub에서 작업이 대기열에 있지만 SandRun에 요청이 표시되지 않음                        | 저장소에 앱이 설치되지 않았거나, `runs-on`에 SandRun 레이블 하나와 `self-hosted` 외의 다른 레이블이 있거나, 이 이름의 프로필이 없거나, 앱 설치 상태가 **활성**이 아닙니다. 원인을 해결한 후 작업을 다시 실행하세요. |
| 러너가 **작업 대기 중** 상태이지만 작업이 대기열에 계속 남아 있음                       | 러너 그룹이 저장소를 허용하지 않습니다. GitHub 조직 설정에서 그룹을 변경하세요.                                                                                                                                     |
| 요청이 **만료됨** 상태이고 작업이 대기열에 계속 남아 있음                               | 요청이 너무 오래 기다렸습니다. GitHub에서 작업을 취소한 후 다시 실행하거나 프로필의 최대 대기열 대기 시간을 늘리세요.                                                                                               |
| 작업이 중단되고 GitHub가 러너를 잃었다고 알림                                           | 러너의 종료 사유를 확인하세요. `MAX_TTL_EXPIRED`이면 최대 TTL을 늘리세요. 다른 사유이면 기기를 확인하세요.                                                                                                          |
| 단계가 `command not found` 오류로 실패함                                                | 이미지에 도구가 없습니다. [템플릿](/ko/guide/sandrun/images)에 추가하거나 작업에서 설치하세요.                                                                                                                      |
| 프로필을 저장할 수 없음: `a previous runner profile still holds this GitHub label; ...` | 이 이름을 쓰던 이전 프로필의 러너가 아직 작업 중입니다. 러너가 종료될 때까지 기다린 후 다시 시도하세요.                                                                                                             |

## 에이전트 세션

| 문제                                                             | 원인 및 해결 방법                                                                                                                                                                   |
| ---------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 세션의 요청이 표시되지 않음                                      | 연동에 러너 프로필이 없거나, OwnSand 연결이 활성 상태가 아니거나, 자격 증명이 유효하지 않거나, 풀 또는 Outpost 이름이 올바르지 않습니다. 모두 확인하고 자격 증명을 다시 입력하세요. |
| `invalid guest_os: no guest OS is verified for OPENAI_CODEX yet` | 이 버전에서는 OpenAI Codex를 사용할 수 없습니다.                                                                                                                                    |
| Claude Code 요청이 **만료됨** 상태로 종료됨                      | 15분 안에 준비된 러너가 없었습니다. 용량을 늘리거나, 우선순위를 높이거나, 대기 샌드박스 수를 설정하세요.                                                                            |
| 세션이 시작되지만 저장소를 복제할 수 없음                        | 이미지에 비공개 저장소용 Git 자격 증명이 없습니다. [에이전트 세션](/ko/guide/sandrun/agent-sessions)에서 사용하는 공급업체의 섹션을 참조하세요.                                     |
| 세션 중 **러너 소실**                                            | 샌드박스가 시간 제한에 도달했거나 에이전트 프로그램이 중지되었습니다. 러너의 종료 사유를 확인하세요.                                                                                |
| 연동을 삭제할 수 없음                                            | 러너 프로필이 아직 연동을 사용하고 있거나, 아직 활성 상태인 세션이 있습니다.                                                                                                        |

## CLI와 개발 세션

| 메시지                                                                             | 원인 및 해결 방법                                                                                                                                                                                                    |
| ---------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'sandrun login' or set SANDRUN_API_KEY`                        | 이 터미널에 `SANDRUN_API_KEY` 변수가 설정되어 있지 않습니다.                                                                                                                                                         |
| `logto: the tenant endpoint and the application ID are required ...`               | 이 버전에서는 `sandrun login`을 사용할 수 없습니다. API 키를 사용하세요. [CLI 레퍼런스](/ko/guide/sandrun/cli)를 참조하세요.                                                                                         |
| `unauthenticated: invalid personal API key`                                        | 키가 올바르지 않거나, 만료되었거나, 폐기되었습니다. 새 키를 만드세요.                                                                                                                                                |
| `permission_denied: a personal API key is accepted only on DevSessionService RPCs` | 이 명령에는 로그인이 필요합니다. 콘솔을 사용하세요.                                                                                                                                                                  |
| `not_found: organization not found`                                                | 키가 다른 조직의 것이거나, 내가 더 이상 멤버가 아닙니다. `--org`와 `SANDRUN_ORG`를 확인하세요.                                                                                                                       |
| `this command needs an organization: ...`                                          | `sandrun org use <organization-id>`를 실행하세요.                                                                                                                                                                    |
| `no dev session profile is named "..."`                                            | `sandrun session profiles`에 표시되는 이름을 사용하세요. 다른 작업 유형의 프로필은 여기에 표시되지 않습니다.                                                                                                         |
| `the per-user dev session limit of the organization is reached`                    | 필요하지 않은 세션을 삭제하거나 관리자에게 한도를 늘려 달라고 요청하세요.                                                                                                                                            |
| `the dev session is not RUNNING`                                                   | 세션이 대기 중이거나, 시작 중이거나, 일시 중지되었거나, 이미 종료되었습니다. `sandrun session get <session-id>`를 실행하세요. 일시 중지된 세션을 다시 실행하려면 `sandrun session resume <session-id>`를 실행하세요. |
| `only the session owner can run commands and transfer files`                       | 다른 멤버의 세션은 사용할 수 없습니다. 내 세션을 만드세요.                                                                                                                                                           |
| `the command could not start (program-not-found): ...`                             | 프로그램이 이미지나 `PATH`에 없습니다. 셸 명령에는 `sh -c`를 사용하세요.                                                                                                                                             |
| `rate limit exceeded; retry in ... s`                                              | API 키를 사용한 시도가 너무 많이 실패했습니다. 키를 확인하고 기다린 다음 다시 시도하세요.                                                                                                                            |

## 동기화와 다운로드

| 메시지                                                                   | 원인 및 해결 방법                                                                                                |
| ------------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------- |
| `the local directory is not in a Git working tree`                       | `sync`는 Git 저장소에서만 작동합니다. 새 디렉터리라면 `git init`을 실행하세요. 파일을 커밋하지 않아도 됩니다.    |
| `sandrun: sync needs git on the local machine`                           | Git을 설치하고 `PATH`에 있는지 확인하세요.                                                                       |
| `another sync runs in this dev session (the sync lock exists); ...`      | 다른 `sync`가 끝날 때까지 기다리세요. 실행 중인 것이 없다면 `--force`를 추가하세요.                              |
| `sync limit exceeded (at most 100 MiB per file and 2 GiB in total): ...` | 파일을 `.gitignore`에 추가하거나 세션에서 명령으로 다운로드하세요.                                               |
| `paths differ only in case, and the guest file system ignores case: ...` | 파일 중 하나의 이름을 변경하세요. macOS는 두 파일을 모두 저장할 수 없습니다.                                     |
| 작업 공간에 파일이 없음                                                  | Git이 무시하는 파일이거나 서브모듈에 있는 파일입니다. `git status --ignored`로 무시된 파일을 확인할 수 있습니다. |
| `the guest path ... does not exist`                                      | 상대 경로는 작업 공간 경로에서 시작합니다. `sandrun session exec <session-id> -- ls`로 파일을 확인하세요.        |

## MCP 서버

| 문제                                             | 원인 및 해결 방법                                                                                                                                                                |
| ------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 에이전트가 `sandrun`을 찾지 못함                 | `command`에 프로그램의 전체 경로를 지정하세요.                                                                                                                                   |
| 도구가 `unauthenticated: not signed in`을 반환함 | 에이전트가 서버에 `SANDRUN_API_KEY`를 전달하지 않았습니다. [구성](/ko/guide/sandrun/mcp)에서 `env` 또는 `env_vars`를 확인하고 이 변수가 설정된 터미널에서 에이전트를 시작하세요. |
| `exec`가 `missing_env`에 변수 이름을 반환함      | 서버 환경에 `--pass-env`로 지정한 변수가 설정되어 있지 않습니다.                                                                                                                 |
| `transfer_status`가 `not_found`를 반환함         | 서버가 다시 시작되었거나 전송이 너무 오래되었습니다. `sync` 또는 `download`를 다시 시작하세요.                                                                                   |

## 도움받기

문제가 계속되면 [GitHub의 Delino 저장소](https://github.com/delinoio/mono/issues)에 이슈를 등록하세요. CLI 버전, 요청이나 러너의 ID, 발생 시각을 적어 주세요. **러너** 페이지와 `sandrun session get`에서 ID를 확인할 수 있습니다. 키나 비밀 정보가 있는 출력은 넣지 마세요.
