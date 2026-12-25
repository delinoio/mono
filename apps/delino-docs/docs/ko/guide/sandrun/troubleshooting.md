# 문제 해결

현재 표시되는 상태나 메시지를 찾으세요. [SandRun 콘솔](https://sandrun.delino.io)의 **요청** 및 **러너** 페이지에서 실패한 작업의 **종료 사유**를 확인할 수 있습니다. 모든 상태와 사유에 대한 설명은 [대기열 및 러너](/ko/guide/sandrun/queue)를 참조하세요.

## 설정

| 메시지 또는 문제                                                                                | 원인 및 해결 방법                                                                                           |
| ----------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| `invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)`                    | 다른 유형의 키를 입력했습니다. SandRun이 아닌 OwnSand 콘솔에서 키를 만드세요.                               |
| `invalid ownsand_api_key: OwnSand rejected the key`                                             | 키가 올바르지 않거나 해지되었습니다. 새 키를 만드세요.                                                      |
| `invalid ownsand_api_key: the key does not belong to OwnSand organization ...`                  | 조직 ID와 키가 서로 다른 조직에 속합니다.                                                                   |
| `another SandRun organization links this OwnSand organization`                                  | 하나의 OwnSand 조직은 하나의 SandRun 조직에만 연결할 수 있습니다. 먼저 다른 연결을 해제하세요.              |
| **작업 배정이 중지됨**                                                                          | OwnSand에서 저장된 API 키를 거부했습니다. [키를 교체하세요](/ko/guide/sandrun/ownsand-link).                |
| **디바이스 풀**에 **디바이스 없음** 표시                                                        | OwnSand 조직에 디바이스가 없습니다. [디바이스를 추가하세요](/ko/guide/ownsand/quickstart).                  |
| `invalid state: unknown, expired, already used or created by another user or organization; ...` | GitHub 설치 링크를 생성한 지 10분이 넘었거나 이미 사용한 링크입니다. **GitHub 연결**을 다시 선택하세요.     |
| `the installation is on a personal account; ...`                                                | GitHub 조직에 앱을 설치하세요.                                                                              |
| `the installation is linked to another SandRun organization`                                    | 먼저 다른 SandRun 조직에서 연결을 해제하세요.                                                               |
| `invalid source.ownsand_template_id: the linked OwnSand organization has no such template`      | 템플릿 ID가 올바르지 않거나 템플릿이 다른 OwnSand 조직에 있습니다. 스냅샷 ID가 아닌 템플릿 ID를 입력하세요. |
| `a runner profile names this agent integration; delete the profile first`                       | 먼저 해당 에이전트 연동을 사용하는 러너 프로필을 삭제하세요.                                                |

## 요청이 대기열에 계속 남아 있는 경우

1. 콘솔에 **작업 배정이 중지됨**이 표시되면 OwnSand API 키를 교체하세요.
2. **개요** 페이지에서 **디바이스 풀**을 확인하세요. 디바이스가 **온라인** 상태여야 하며, 사용 가능한 vCPU, 메모리 및 디스크 용량이 프로필의 요구 사항을 충족해야 합니다. SandRun에서 만들지 않은 샌드박스도 리소스를 사용합니다.
3. macOS의 경우 Mac에 있는 macOS 샌드박스 수를 확인하세요. 최대 2개까지 허용됩니다. macOS 템플릿을 사용하는 경우 동일한 원본에서 생성된 샌드박스는 하나만 실행할 수 있으며, 템플릿을 만드는 데 사용한 샌드박스도 이 제한에 포함됩니다. [러너 이미지](/ko/guide/sandrun/images)를 참조하세요.
4. 러너가 **생성 중** 상태에 머물러 있으면 OwnSand에서 결제 상태를 확인하세요. 크레딧이나 활성 구독이 없으면 OwnSand에서 새 샌드박스 생성을 거부합니다. [결제 문제](/ko/guide/accounts-billing/non-payment)를 해결하면 요청 처리가 계속됩니다.
5. 다른 요청의 우선순위가 더 높으면 기다리거나 프로필에서 우선순위를 변경하세요. 변경 사항은 새 요청에만 적용됩니다.

## 적합한 디바이스 없음

유휴 상태에서도 해당 프로필을 실행할 수 있는 디바이스가 없습니다. 일반적인 원인은 다음과 같습니다.

- 프로필에 필요한 vCPU 수, 메모리 또는 디스크 용량이 모든 디바이스의 한도를 초과합니다.
- OwnSand에서 디바이스의 한도를 설정하지 않았습니다. 새 디바이스는 관리자가 한도를 설정할 때까지 샌드박스를 실행하지 않습니다.
- 게스트 OS가 macOS이지만 macOS 기본 이미지가 있는 Apple Silicon 탑재 Mac이 없습니다.
- 템플릿이 내보내지 않은 스냅샷에서 생성되었으며, 해당 스냅샷이 있는 디바이스를 조직에서 더 이상 사용할 수 없습니다.
- 템플릿의 아키텍처가 디바이스의 아키텍처와 다릅니다.

## 러너 시작 실패

SandRun에서 세 번 시도했습니다. 콘솔에는 구체적인 원인이 표시되지 않습니다. OwnSand에서 동일한 소스로 샌드박스를 만들고 다음 항목을 확인하세요.

1. 이미지에 [이 작업 유형에 필요한 도구](/ko/guide/sandrun/images)가 모두 있는지 확인하세요. BusyBox만 있는 Linux 기본 이미지에서는 GitHub Actions 작업이나 에이전트 세션을 실행할 수 없습니다.
2. 샌드박스에서 인터넷에 연결할 수 있고 `github.com`, `claude.ai`, `cursor.com` 또는 `cli.devin.ai`에서 다운로드할 수 있는지 확인하세요.
3. 프로필의 디스크 크기가 템플릿의 디스크 크기 이상이고 러너 프로그램을 위한 여유 공간이 있는지 확인하세요.
4. 개발 세션의 경우 작업 공간 경로가 기존 파일의 경로와 일치하지 않는지 확인하세요.
5. OwnSand 템플릿의 경우 해당 템플릿이 여전히 존재하는지 확인하세요.

## GitHub Actions

| 문제                                                                                    | 원인 및 해결 방법                                                                                                                                                                                                     |
| --------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| GitHub에서 작업이 대기열에 있지만 SandRun에 요청이 표시되지 않음                        | 저장소에 앱이 설치되지 않았거나, `runs-on`에 SandRun 레이블 하나와 `self-hosted` 외의 다른 레이블이 있거나, 해당 이름의 프로필이 없거나, 앱 설치 상태가 **활성**이 아닙니다. 문제를 해결한 후 작업을 다시 실행하세요. |
| 러너가 **작업 대기 중** 상태이지만 작업이 대기열에 계속 남아 있음                       | 러너 그룹에서 해당 저장소를 허용하지 않습니다. GitHub 조직 설정에서 그룹을 변경하세요.                                                                                                                                |
| 요청이 **만료됨** 상태이고 작업이 대기열에 계속 남아 있음                               | 요청 대기 시간이 너무 길었습니다. GitHub에서 작업을 취소한 후 다시 실행하거나 프로필의 최대 대기열 대기 시간을 늘리세요.                                                                                              |
| 작업이 중단되고 GitHub에서 러너와의 연결이 끊어졌다고 보고함                            | 러너의 종료 사유를 확인하세요. `MAX_TTL_EXPIRED`인 경우 최대 TTL을 늘리세요. 다른 사유인 경우 디바이스를 확인하세요.                                                                                                  |
| 단계가 `command not found` 오류로 실패함                                                | 이미지에 해당 도구가 없습니다. [템플릿](/ko/guide/sandrun/images)에 추가하거나 작업에서 설치하세요.                                                                                                                   |
| 프로필을 저장할 수 없음: `a previous runner profile still holds this GitHub label; ...` | 이전에 같은 이름을 사용한 프로필의 러너가 아직 실행 중입니다. 러너가 종료될 때까지 기다린 후 다시 시도하세요.                                                                                                         |

## 에이전트 세션

| 문제                                                             | 원인 및 해결 방법                                                                                                                                                                             |
| ---------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 세션에 대한 요청이 표시되지 않음                                 | 연동에 러너 프로필이 없거나, OwnSand 연결이 활성 상태가 아니거나, 인증 정보가 유효하지 않거나, 풀 또는 아웃포스트 이름이 올바르지 않습니다. 해당 항목을 확인하고 인증 정보를 다시 입력하세요. |
| `invalid guest_os: no guest OS is verified for OPENAI_CODEX yet` | 이 버전에서는 OpenAI Codex를 사용할 수 없습니다.                                                                                                                                              |
| Claude Code 요청이 **만료됨** 상태로 종료됨                      | 15분 이내에 준비된 러너가 없었습니다. 리소스 용량을 추가하거나 우선순위를 높이거나 사전 준비할 러너 수를 설정하세요.                                                                          |
| 세션이 시작되지만 저장소를 복제할 수 없음                        | 이미지에 비공개 저장소에 액세스하기 위한 Git 인증 정보가 없습니다. [에이전트 세션](/ko/guide/sandrun/agent-sessions)에서 해당 공급업체의 섹션을 참조하세요.                                   |
| 세션 중 **러너 연결 끊김**                                       | 샌드박스가 시간 제한에 도달했거나 에이전트 프로그램이 중지되었습니다. 러너의 종료 사유를 확인하세요.                                                                                          |
| 연동을 삭제할 수 없음                                            | 러너 프로필에서 해당 연동을 아직 사용 중이거나 활성 세션이 남아 있습니다.                                                                                                                     |

## CLI 및 개발 세션

| 메시지                                                                             | 원인 및 해결 방법                                                                                                        |
| ---------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| `not signed in: run 'sandrun login' or set SANDRUN_API_KEY`                        | 이 터미널에 `SANDRUN_API_KEY` 변수가 설정되어 있지 않습니다.                                                             |
| `logto: the tenant endpoint and the application ID are required ...`               | 이 버전에서는 `sandrun login`을 사용할 수 없습니다. API 키를 사용하세요. [CLI 참조](/ko/guide/sandrun/cli)를 참조하세요. |
| `unauthenticated: invalid personal API key`                                        | 키가 올바르지 않거나 만료 또는 해지되었습니다. 새 키를 만드세요.                                                         |
| `permission_denied: a personal API key is accepted only on DevSessionService RPCs` | 이 명령을 실행하려면 로그인해야 합니다. 콘솔을 사용하세요.                                                               |
| `not_found: organization not found`                                                | 키가 다른 조직에 속하거나 더 이상 해당 조직의 구성원이 아닙니다. `--org`와 `SANDRUN_ORG`를 확인하세요.                   |
| `this command needs an organization: ...`                                          | `sandrun org use <organization-id>`를 실행하세요.                                                                        |
| `no dev session profile is named "..."`                                            | `sandrun session profiles`에 표시되는 이름을 사용하세요. 다른 작업 유형의 프로필은 여기에 표시되지 않습니다.             |
| `the per-user dev session limit of the organization is reached`                    | 필요하지 않은 세션을 삭제하거나 관리자에게 한도를 늘려 달라고 요청하세요.                                                |
| `the dev session is not RUNNING`                                                   | 세션이 대기 중이거나 시작 중이거나 이미 종료되었습니다. `sandrun session get <session-id>`를 실행하세요.                 |
| `only the session owner can run commands and transfer files`                       | 다른 구성원의 세션을 사용할 수 없습니다. 자신의 세션을 만드세요.                                                         |
| `the command could not start (program-not-found): ...`                             | 프로그램이 이미지에 없거나 `PATH`에 포함되어 있지 않습니다. 셸 명령에는 `sh -c`를 사용하세요.                            |
| `rate limit exceeded; retry in ... s`                                              | API 키를 사용한 시도가 너무 많이 실패했습니다. 키를 확인하고 기다리세요.                                                 |

## 동기화 및 다운로드

| 메시지                                                                   | 원인 및 해결 방법                                                                                                   |
| ------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------- |
| `the local directory is not in a Git working tree`                       | `sync`는 Git 저장소에서만 작동합니다. 새 디렉터리라면 `git init`을 실행하세요. 파일을 커밋할 필요는 없습니다.       |
| `sandrun: sync needs git on the local machine`                           | Git을 설치하고 `PATH`에 포함되어 있는지 확인하세요.                                                                 |
| `another sync runs in this dev session (the sync lock exists); ...`      | 다른 `sync`가 완료될 때까지 기다리세요. 실행 중인 동기화가 없다면 `--force`를 추가하세요.                           |
| `sync limit exceeded (at most 100 MiB per file and 2 GiB in total): ...` | 파일을 `.gitignore`에 추가하거나 세션에서 명령을 실행하여 다운로드하세요.                                           |
| `paths differ only in case, and the guest file system ignores case: ...` | 파일 중 하나의 이름을 변경하세요. macOS에서는 두 파일을 모두 저장할 수 없습니다.                                    |
| 작업 공간에 파일이 없음                                                  | Git에서 무시하는 파일이거나 하위 모듈에 있는 파일입니다. `git status --ignored`로 무시된 파일을 확인할 수 있습니다. |
| `the guest path ... does not exist`                                      | 상대 경로는 작업 공간 경로를 기준으로 합니다. `sandrun session exec <session-id> -- ls`로 파일을 확인하세요.        |

## MCP 서버

| 문제                                             | 원인 및 해결 방법                                                                                                                                                                  |
| ------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 에이전트가 `sandrun`을 찾지 못함                 | `command`에 프로그램의 전체 경로를 지정하세요.                                                                                                                                     |
| 도구가 `unauthenticated: not signed in`을 반환함 | 에이전트가 서버에 `SANDRUN_API_KEY`를 전달하지 않았습니다. [구성](/ko/guide/sandrun/mcp)에서 `env` 또는 `env_vars`를 확인하고 해당 변수가 설정된 터미널에서 에이전트를 시작하세요. |
| `exec`가 `missing_env`에 변수 이름을 반환함      | 서버 환경에 `--pass-env`로 지정한 변수가 설정되어 있지 않습니다.                                                                                                                   |
| `transfer_status`가 `not_found`를 반환함         | 서버가 다시 시작되었거나 전송을 시작한 지 너무 오래되었습니다. `sync` 또는 `download`를 다시 시작하세요.                                                                           |

## 도움 받기

문제가 지속되면 [GitHub의 Delino 저장소](https://github.com/delinoio/mono/issues)에 이슈를 등록하세요. CLI 버전, 요청 또는 러너 ID, 문제 발생 시각을 알려 주세요. **러너** 페이지와 `sandrun session get`에서 ID를 확인할 수 있습니다. 키나 비밀 정보가 포함된 출력은 첨부하지 마세요.
