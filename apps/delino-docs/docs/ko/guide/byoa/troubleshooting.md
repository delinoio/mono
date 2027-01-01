# 문제 해결

표시된 메시지나 오류 코드를 찾아 원인과 해결 방법을 확인하세요.

## 먼저 확인할 사항

1. 터미널에서 `byoa status`를 실행하세요. `byoa`가 각 에이전트를 찾았는지, 에이전트의 버전과 로그인 상태가 어떤지 표시됩니다.
2. `claude` 또는 `codex`와 같이 에이전트 자체를 실행하고 짧은 프롬프트를 보내세요. 이 작업이 실패하면 에이전트에 문제가 있는 것입니다.
3. 애플리케이션에서는 [플러그인 로그](/ko/guide/byoa/tauri#logs)를 확인하세요.

터미널에서는 에이전트가 작동하지만 애플리케이션에서는 작동하지 않는다면 애플리케이션이 다른 `PATH`를 사용할 가능성이 큽니다. [에이전트 상태가 "Not installed"로 표시됨](#not-found-in-application)을 참조하세요.

## 애플리케이션에 표시되는 메시지

### BYOA is not installed(BYOA가 설치되지 않음)

플러그인이 `byoa` 실행 파일을 찾지 못했습니다. 로그에 `byoa_command_not_found` 이벤트가 기록됩니다.

- `command_path`를 설정한 경우 경로가 절대 경로인지, 파일이 존재하는지, 실행 권한이 있는지 확인하세요. 플러그인은 다른 위치를 검색하지 않습니다.
- `tauri.conf.json`의 `externalBin`에 사이드카 이름이 지정되어 있고 Rust 코드에서도 같은 이름을 사용하는지 확인하세요. Windows에서는 `.exe`를 포함해야 합니다.
- `command_path`를 설정하지 않았다면 [플러그인이 검색하는 디렉터리](/ko/guide/byoa/tauri#search)에 `byoa`를 설치하세요.

### BYOA needs an update(BYOA 업데이트 필요)

`byoa`와 `@delino/byoa-react`가 서로 다른 메이저 버전의 프로토콜을 사용합니다. `byoa`, 플러그인 및 npm 패키지를 최신 릴리스로 업데이트하세요. 애플리케이션과 함께 `byoa`를 배포하는 경우 `command_path`가 이전에 설치된 파일이 아닌 배포한 파일을 가리키는지 확인하세요.

### BYOA stopped(BYOA가 중지됨)

`byoa`가 시작되지 않았거나 종료되었습니다. **Check again**을 선택하여 다시 시작하세요. 메시지가 다시 표시되면 다음 원인을 확인하세요.

- **허용된 디렉터리가 존재하지 않습니다.** 이 경우 `byoa serve`는 `permitted directory: the directory does not exist` 메시지를 표시하고 즉시 종료됩니다. 디렉터리를 만들거나 존재하는 디렉터리만 허용하세요.
- **허용된 디렉터리의 경로가 절대 경로가 아닙니다.** `permitted directory: the path is not absolute` 메시지가 표시됩니다.
- **Windows가 허용된 디렉터리의 경로에 대한 액세스를 거부합니다.** `byoa` 0.3.0 이상은 Windows가 알려 주는 최종 경로를 확인합니다. 네트워크 공유에서는 Windows 계정에 UNC 경로의 상위 폴더에 대한 목록 보기 및 읽기 권한이 필요할 수 있습니다. `permitted directory: Windows denied access while resolving the final directory path` 메시지가 표시됩니다. 이 권한을 받을 수 없으면 해당 디렉터리 자체를 공유하고 그 공유 경로를 사용하세요.
- **권한이 누락되었습니다.** 창의 기능 설정에 `byoa:default`를 추가하세요. 기능 설정에서 창의 레이블을 확인하세요.
- **플러그인이 등록되지 않았습니다.** 빌더에 `tauri_plugin_byoa::init`을 추가하세요.
- **실행 파일이 다른 플랫폼용입니다.** [빌드 대상에 맞는 파일](/ko/guide/byoa/distribution#files)을 확인하세요.

로그에 `byoa`의 메시지가 기록됩니다. 터미널에서 같은 명령(`byoa serve --stdio --allow-dir <directory>`)을 실행해 볼 수도 있습니다.

### 에이전트 상태가 "Not installed"로 표시됨 {#not-found-in-application}

프로그램이 [`byoa`가 검색하는 위치](/ko/guide/byoa/agents#search)에 없습니다. macOS의 데스크톱 애플리케이션은 셸의 `PATH`를 상속하지 않습니다.

- 터미널에서 `command -v codex`를 실행하되, 사용하는 에이전트의 프로그램 이름을 지정하세요. 디렉터리가 목록에 없으면 공식 설치 프로그램으로 에이전트를 설치하거나 `agent_path`로 경로를 설정하세요.
- `agent_path` 또는 `--agent-path`로 설정하는 경로는 절대 경로여야 합니다. 경로가 잘못되면 `byoa`는 "not installed"로 표시하고 다른 위치를 검색하지 않습니다.

### Version ... is too old(버전이 너무 오래됨)

[에이전트 업데이트 명령](/ko/guide/byoa/agents#install)을 실행하고 **Check again**을 선택하세요. 에이전트가 두 곳에 설치되어 있으면 `byoa`는 `PATH`에서 처음 찾은 에이전트를 사용합니다. 해당 에이전트를 업데이트하거나 `agent_path`로 다른 에이전트를 선택하세요.

### 로그인했는데도 "Not logged in"으로 표시됨

- **Check again**을 선택하세요. 목록은 자동으로 갱신되지 않습니다.
- 동일한 위치에 설치된 에이전트에 동일한 운영 체제 사용자 계정으로 로그인했는지 확인하세요.
- 데스크톱에서 실행한 애플리케이션에서는 API 키나 별도의 구성 디렉터리 등 셸에 설정된 환경 변수를 사용할 수 없습니다.

### The login state is unknown(로그인 상태를 알 수 없음)

에이전트가 로그인 상태 조회에 제시간에 응답하지 않았거나 `byoa`가 읽을 수 없는 응답을 반환했습니다. 에이전트 자체를 실행하고 초기 설정을 완료하세요. 그런 다음 **Check again**을 선택하세요.

### "Open login page"를 선택해도 아무 반응이 없음

Tauri 창에서는 `window.open`이 작동하지 않습니다. `ByoaProvider`에 `openUrl`을 전달하고(예: `@tauri-apps/plugin-opener`의 함수) `opener:default` 권한을 추가하세요. BYOA는 `https` 페이지만 엽니다.

### 컴포넌트에 스타일이 적용되지 않음

`@delino/byoa-react/styles.css`를 가져오세요. `Agent`, `Login`, `Setup`, `Run`에 속한 컴포넌트는 스타일이 없는 컴포넌트이므로 원래 스타일이 적용되지 않습니다.

## 오류 코드 {#error-codes}

TypeScript에서 오류 코드는 `ErrorCode` 열거형의 값입니다. 프로토콜에서는 `ERROR_CODE_` 접두사가 붙습니다.

| 코드                       | 원인                                                                                                                                                                                                                         | 해결 방법                                                                                                                   |
| -------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| `INTERNAL`                 | BYOA의 결함입니다.                                                                                                                                                                                                           | 로그를 첨부하여 [문제를 신고하세요](https://github.com/delinoio/mono/issues/new).                                           |
| `INVALID_REQUEST`          | 필드 값이 잘못되었습니다. 프롬프트가 비어 있거나, 디렉터리가 존재하지 않거나, 경로가 상대 경로이거나, 알 수 없는 모델이거나, 세션에서 이미 실행이 진행 중인 경우입니다. 프로토콜에서는 줄 형식이 잘못된 경우에도 발생합니다. | 프롬프트, 디렉터리 및 모델을 확인하세요. 진행 중인 실행이 끝날 때까지 기다리세요.                                           |
| `UNSUPPORTED_REQUEST`      | 이 버전의 `byoa`가 요청을 인식하지 못합니다.                                                                                                                                                                                 | `byoa`를 업데이트하세요.                                                                                                    |
| `UNSUPPORTED_PROTOCOL`     | 이 버전의 `byoa`가 해당 프로토콜 메이저 버전을 지원하지 않습니다.                                                                                                                                                            | 서로 호환되는 버전의 `byoa`와 클라이언트를 사용하세요.                                                                      |
| `UNSUPPORTED_FEATURE`      | 에이전트가 해당 로그인 방식이나 로그아웃을 지원하지 않거나, 이 버전의 `byoa`가 에이전트를 인식하지 못합니다.                                                                                                                 | `loginMethods`에 있는 방식을 사용하세요. Claude Code와 OpenCode에는 각 에이전트의 자체 명령으로 로그인하세요.               |
| `NOT_FOUND`                | 세션, 실행, 권한 요청 또는 옵션이 존재하지 않습니다.                                                                                                                                                                         | 세션의 경우 첫 실행에 사용한 에이전트와 디렉터리를 사용하거나 새 세션을 시작하세요. 이미 종료된 권한 요청이라면 무시하세요. |
| `LOGIN_IN_PROGRESS`        | 이 연결에서 동일한 에이전트의 로그인 또는 로그아웃이 진행 중입니다.                                                                                                                                                          | 진행 중인 작업을 완료하거나 취소하세요.                                                                                     |
| `CANCELLED`                | 사용자나 애플리케이션이 요청을 취소했습니다.                                                                                                                                                                                 | 조치가 필요하지 않습니다.                                                                                                   |
| `AGENT_NOT_INSTALLED`      | `byoa`가 프로그램을 찾지 못했습니다.                                                                                                                                                                                         | [에이전트를 설치하세요](/ko/guide/byoa/agents#install).                                                                     |
| `AGENT_INCOMPATIBLE`       | 프로그램이 최소 버전보다 오래되었거나, `byoa`가 권한을 요청하도록 설정할 수 없는 버전의 OpenCode입니다.                                                                                                                      | 에이전트를 업데이트하세요. OpenCode의 새 메이저 버전을 사용하는 경우 `byoa`를 업데이트하세요.                               |
| `LOGIN_REQUIRED`           | 에이전트에 로그인하지 않았거나 로그인이 만료되었습니다.                                                                                                                                                                      | 다시 로그인하세요.                                                                                                          |
| `LOGIN_FAILED`             | 공급업체가 로그인을 거부했거나 사용자가 제한 시간 내에 로그인을 완료하지 않았습니다.                                                                                                                                         | 다시 시도하세요. 다시 실패하면 에이전트 자체에서 로그인하여 메시지를 확인하세요.                                            |
| `USAGE_LIMIT_REACHED`      | 요금제 또는 API 계정의 사용량을 모두 소진했습니다.                                                                                                                                                                           | `retryTime`이 설정되어 있으면 해당 시각까지 기다리거나 다른 에이전트를 사용하세요.                                          |
| `DIRECTORY_NOT_ALLOWED`    | 정책에서 작업 디렉터리를 허용하지 않습니다. 심볼릭 링크가 다른 디렉터리를 가리킬 수 있습니다. `byoa` 0.3.0 이상에서는 허용된 디렉터리 밖의 존재하지 않는 디렉터리나 파일에도 이 코드가 반환됩니다.                           | `allow_directory`로 디렉터리를 허용하고 새 연결을 여세요.                                                                   |
| `AUTO_APPROVE_NOT_ALLOWED` | 정책에서 자동 승인을 허용하지 않습니다.                                                                                                                                                                                      | 자동 승인 없이 실행을 시작하거나 `allow_auto_approve()`를 호출하세요.                                                       |
| `AGENT_FAILED`             | 에이전트 프로세스에 오류가 발생했거나, 프로세스가 종료되었거나, `byoa`가 읽을 수 없는 데이터를 전송했습니다.                                                                                                                 | [에이전트 실행 실패](#agent-failed)를 참조하세요.                                                                           |

코드가 없는 `ByoaError`는 응답을 받기 전에 `byoa`와의 연결이 종료되었음을 의미합니다.

## 에이전트 실행 실패 {#agent-failed}

에이전트의 오류 출력에는 프롬프트와 경로가 포함될 수 있으므로 `byoa`는 이를 폐기합니다. `byoa`의 메시지에는 실패한 단계만 표시됩니다.

| 메시지                                                                                                               | 원인                                                                                                                             |
| -------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------- |
| `<program> did not start`                                                                                            | 운영 체제가 프로그램을 시작하지 못했습니다. 프로그램의 권한을 확인하고 npm으로 설치한 경우 `node`를 사용할 수 있는지 확인하세요. |
| `the agent did not answer <step> in time`                                                                            | 프로그램이 시작되었지만 응답하지 않았습니다. 예를 들어 초기 설정을 기다리는 중일 수 있습니다.                                    |
| `the agent rejected <step> with error <number>`                                                                      | 에이전트가 오류를 반환했습니다. Grok, Antigravity 및 OpenCode는 사용량 한도에 도달한 경우에도 이 방식으로 알립니다.              |
| `the agent process ended during <step>`                                                                              | 프로그램이 중지되었습니다. 예를 들어 충돌이나 업데이트 후에 중지될 수 있습니다.                                                  |
| `claude ended without a result`                                                                                      | Claude Code가 턴을 마치기 전에 중지되었습니다. 설정 파일이 잘못되었을 수 있습니다.                                               |
| `codex could not complete the turn`, `claude could not complete the turn`                                            | 네트워크 문제 등의 이유로 모델 요청이 실패했습니다.                                                                              |
| `the agent ended the turn before it was complete`                                                                    | 에이전트가 결과를 반환하지 않고 턴을 종료했습니다.                                                                               |
| `OPENCODE_CONFIG_CONTENT is not a valid JSON configuration`, `OPENCODE_PERMISSION is not a valid JSON configuration` | 이 환경 변수를 수정하거나 삭제하세요.                                                                                            |

원인을 찾으려면 같은 디렉터리에서 같은 프롬프트로 에이전트 자체를 실행하세요.

BYOA는 실행을 자동으로 재시도하지 않습니다. 에이전트가 일부 파일을 변경했을 수 있으므로 다시 실행하기 전에 파일을 확인하세요.

## 명령줄 메시지

| 메시지                                                                                    | 해결 방법                                                                                                                             |
| ----------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| `Claude Code has its own login; run: claude auth login`                                   | 메시지에 표시된 명령을 실행하세요. OpenCode에도 비슷한 메시지가 있습니다.                                                             |
| `unknown agent "<name>"`                                                                  | `codex`, `claude-code`, `grok`, `antigravity` 또는 `opencode`를 사용하세요.                                                           |
| `must be <agent>=<path> with a known agent`                                               | `--agent-path`의 값을 수정하세요. 예: `claude-code=/usr/local/bin/claude`.                                                            |
| `agy does not support this login method`                                                  | `--device-code` 없이 `byoa login antigravity`를 실행하세요.                                                                           |
| `log out with the claude command`                                                         | `claude auth logout`을 실행하세요.                                                                                                    |
| `opencode does not support a logout`                                                      | `opencode auth logout`을 실행하세요.                                                                                                  |
| `Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.`        | 터미널에서 프롬프트를 인수로 지정하여 `byoa`를 실행하거나 [자동 승인](/ko/guide/byoa/runs#automatic-approval)에 관한 경고를 읽으세요. |
| `the agent asks for permission and gives no option to reject it, so byoa stopped the run` | 권한 요청에 응답할 수 있도록 터미널에서 `byoa`를 실행하세요.                                                                          |
| `serve needs --stdio and takes no argument`                                               | `byoa serve --stdio`를 실행하세요.                                                                                                    |

## 빌드 실패

- **Cargo가 `tauri` 버전을 선택하지 못합니다.** 플러그인에는 정확히 `tauri` `3.0.0-alpha.7` 버전이 필요합니다. `Cargo.toml`에 이 버전을 지정하세요. Tauri 2는 작동하지 않습니다.
- **npm이 `@tauri-apps/api`의 버전 충돌을 보고합니다.** `@tauri-apps/api@3.0.0-alpha.4`를 설치하세요. `latest` 버전은 Tauri 2용입니다.
- **빌드 중 `binaries/`의 리소스 경로가 존재하지 않는다는 오류가 발생합니다.** 빌드 대상에 맞는 `byoa` 파일을 받으세요. 파일 이름은 대상 이름으로 끝나야 합니다.
- **Rust가 지원되지 않는 에디션 또는 버전이라는 오류를 표시합니다.** Rust를 1.95 이상으로 업데이트하세요.
- **TypeScript가 `@delino/byoa-react`를 찾지 못합니다.** `moduleResolution`을 `bundler` 또는 `nodenext`로 설정하세요.

## 도움 받기

[GitHub 이슈를 등록하세요](https://github.com/delinoio/mono/issues/new). `byoa version`의 출력, 에이전트 이름과 버전, 운영 체제, 오류 코드 및 로그를 포함하세요. 계정 이름과 개인 정보는 삭제하세요.
