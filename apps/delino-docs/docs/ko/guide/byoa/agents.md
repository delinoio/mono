# 지원 에이전트

BYOA로 5가지 코딩 에이전트를 실행할 수 있습니다. 이 페이지에서는 각 에이전트의 요구 사항, 사용자 로그인 방법, 권한을 요청하는 시점, 알아야 할 공급업체 약관을 설명합니다.

## 개요

| 에이전트        | `byoa`에서 사용하는 이름 | 프로그램   | 최소 버전 | BYOA에서 시작하는 로그인 | BYOA에서 로그아웃 |
| --------------- | ------------------------ | ---------- | --------- | ------------------------ | ----------------- |
| Codex           | `codex`                  | `codex`    | 0.160.0   | 브라우저 또는 기기 코드  | 가능              |
| Claude Code     | `claude-code`            | `claude`   | 2.1.300   | 없음                     | 불가능            |
| Grok Build      | `grok`                   | `grok`     | 1.0.116   | 기기 코드                | 가능              |
| Antigravity CLI | `antigravity`            | `agy`      | 1.6.4     | 브라우저                 | 가능              |
| OpenCode        | `opencode`               | `opencode` | 1.19.0    | 없음                     | 불가능            |

5가지 에이전트 모두 권한 요청과 세션 이어가기를 지원합니다. BYOA는 프로그램의 버전을 확인할 수 없는 경우에도 에이전트 실행을 차단하지 않습니다.

BYOA는 에이전트의 기존 로그인 상태를 사용하며 별도의 프로필을 만들지 않습니다. 따라서 BYOA에서 로그인하면 터미널에서도 로그인되고, 그 반대도 마찬가지입니다.

## 설치 {#install}

BYOA는 에이전트를 직접 설치하거나 업데이트하지 않습니다. React 컴포넌트가 사용자에게 표시하는 명령어는 다음과 같습니다.

| 에이전트        | macOS 및 Linux                                                 | Windows(PowerShell)                                     | 업데이트           |
| --------------- | -------------------------------------------------------------- | ------------------------------------------------------- | ------------------ |
| Codex           | `curl -fsSL https://chatgpt.com/codex/install.sh \| sh`        | `irm https://chatgpt.com/codex/install.ps1 \| iex`      | `codex update`     |
| Claude Code     | `curl -fsSL https://claude.ai/install.sh \| bash`              | `irm https://claude.ai/install.ps1 \| iex`              | `claude update`    |
| Grok Build      | `curl -fsSL https://x.ai/cli/install.sh \| bash`               | `irm https://x.ai/cli/install.ps1 \| iex`               | `grok update`      |
| Antigravity CLI | `curl -fsSL https://antigravity.google/cli/install.sh \| bash` | `irm https://antigravity.google/cli/install.ps1 \| iex` | `agy update`       |
| OpenCode        | `curl -fsSL https://opencode.ai/install \| bash`               | `npm install -g opencode-ai`                            | `opencode upgrade` |

## BYOA가 에이전트를 찾는 방법 {#search}

`byoa`는 다음 순서로 검색하여 처음 찾은 프로그램을 사용합니다.

1. `--agent-path` 또는 Tauri 애플리케이션의 `agent_path`로 지정한 경로입니다. 지정하는 경로는 절대 경로여야 합니다. 해당 경로에서 프로그램을 실행할 수 없으면 에이전트가 설치되지 않은 것으로 간주하며, `byoa`는 다른 위치를 검색하지 않습니다.
2. `PATH`에 있는 디렉터리입니다. `byoa`는 현재 디렉터리에 있는 프로그램을 무시합니다.
3. 일반적인 설치 디렉터리입니다. macOS의 데스크톱 애플리케이션은 셸의 `PATH`를 상속받지 않으므로 이 단계가 중요합니다.

일반적인 설치 디렉터리는 다음과 같습니다.

- 홈 디렉터리: `.local/bin`, `.grok/bin`, `.opencode/bin`, `.bun/bin`, `.volta/bin`, `.npm-global/bin`, `.local/share/mise/shims`, `.asdf/shims`, fnm의 기본 버전, nvm에 설치된 버전(최신 버전부터 검색).
- macOS 및 Linux: `/opt/homebrew/bin`, `/usr/local/bin`, `/home/linuxbrew/.linuxbrew/bin`.
- Windows: `%APPDATA%\npm`, `%LOCALAPPDATA%\Microsoft\WinGet\Links`, `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin`, `%LOCALAPPDATA%\agy\bin`.

## 에이전트가 권한을 요청하는 시점 {#permissions}

어떤 작업에 권한 요청이 필요한지는 에이전트가 결정합니다. 사용자의 에이전트 설정에 자동 모드가 선택되어 있어도 BYOA는 각 에이전트를 권한 요청 모드로 시작합니다. 이 모드에서도 각 에이전트는 파일 읽기와 같은 일부 작업을 권한 요청 없이 수행합니다.

| 에이전트        | 권한 요청 모드로 실행                                                                                                                                                                   | 자동 승인 모드로 실행                                                                                       |
| --------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| Codex           | 읽기 작업으로 알려진 명령어를 제외한 모든 명령어를 실행하기 전에 권한을 요청합니다. 명령어는 Codex 샌드박스에서 실행되며, 작업 디렉터리에 쓸 수 있지만 네트워크에는 접근할 수 없습니다. | 권한을 요청하지 않으며 샌드박스 없이 모든 권한을 갖습니다.                                                  |
| Claude Code     | `default` 권한 모드를 사용합니다. 사용자 설정의 허용 및 거부 규칙은 계속 적용됩니다.                                                                                                    | 같은 모드를 유지합니다. BYOA가 각 요청에 **Allow once**로 응답합니다. 사용자의 거부 규칙은 계속 적용됩니다. |
| Grok Build      | `default` 권한 모드를 사용합니다. Grok은 `ls`, `git status`, `mkdir`, `touch` 등 미리 정해진 목록의 명령어를 권한 요청 없이 실행합니다.                                                 | 같은 모드를 유지하며 BYOA가 각 요청에 응답합니다.                                                           |
| Antigravity CLI | `default` 세션 모드를 사용합니다.                                                                                                                                                       | 같은 모드를 유지하며 BYOA가 각 요청에 응답합니다.                                                           |
| OpenCode        | 읽기, 검색 및 일부 내부 도구를 제외한 모든 작업을 수행하기 전에 권한을 요청합니다. `.env` 파일을 읽을 때도 권한을 요청합니다.                                                           | 사용자가 설정한 OpenCode 규칙을 사용하며 BYOA가 나머지 요청에 응답합니다.                                   |

[실행 및 권한](/ko/guide/byoa/runs)에서는 애플리케이션이 권한 요청을 표시하고 응답하는 방법을 설명합니다.

## 에이전트별 차이점

### Codex

- API 키를 사용하는 계정은 `API key`로 표시됩니다. OpenAI 로그인이 필요 없는 모델 제공업체는 준비 완료 상태로 표시됩니다.
- 요금제의 사용량을 모두 소진한 경우 오류에 사용 한도가 초기화되는 시점이 포함될 수 있습니다.

### Claude Code

- 세션은 세션을 시작한 디렉터리에 속합니다. 다른 디렉터리에서 실행하면 해당 세션을 이어갈 수 없습니다.
- 권한 요청에 대한 "항상" 응답은 현재 실행에만 유효합니다. BYOA는 Claude Code 설정 파일을 변경하지 않습니다.
- BYOA가 `AskUserQuestion` 도구를 비활성화하므로 Claude Code는 사용자에게 선택지가 있는 질문을 할 수 없습니다.
- 사용 한도에 도달하면 오류에 한도가 초기화되는 시점이 포함될 수 있습니다.

### Grok Build

- Grok은 작업이 거부되면 턴을 종료합니다. 이때 실행 결과는 "작업 거부"가 됩니다.
- BYOA는 사용 한도 초과와 다른 실패를 구분할 수 없습니다. 이때 실행은 에이전트의 일반 오류로 실패합니다.

### Antigravity CLI

- 에이전트가 로그인을 위해 직접 브라우저를 엽니다.
- BYOA는 사용 한도 초과와 다른 실패를 구분할 수 없습니다.

### OpenCode {#opencode}

- OpenCode에는 로그인이 필요 없는 모델이 있으므로 항상 준비 완료 상태로 표시됩니다. 다른 제공업체는 `opencode auth login`으로 추가하세요.
- 권한 요청 모드로 실행할 때는 BYOA가 OpenCode의 일반 권한 규칙을 설정합니다. 사용자가 일반 규칙에서 거부한 작업도 권한 요청 대상으로 바뀝니다. 개별 OpenCode 에이전트의 규칙은 계속 적용됩니다.
- BYOA는 OpenCode 1과 OpenCode 2에서 권한을 요청하도록 설정할 수 있습니다. 다른 메이저 버전에서는 호환성 문제로 권한 요청 모드 실행이 실패합니다.
- OpenCode 2에서는 BYOA가 `OPENCODE_CONFIG_CONTENT` 환경 변수에 규칙을 추가합니다. 기존 값이 유효한 JSON이 아니면 실행이 실패합니다. OpenCode 1에서는 `byoa` 0.2.5 이하가 `OPENCODE_PERMISSION` 변수의 값을 대체합니다. 이후 버전은 기존 값에 BYOA의 규칙을 추가하고 그 값의 `allow`를 `ask`로 바꾸며, 값이 유효하지 않으면 실행이 실패합니다.
- BYOA는 사용 한도 초과와 다른 실패를 구분할 수 없습니다.

## 공급업체 약관 {#vendor-terms}

에이전트 공급업체와 계약을 맺는 주체는 사용자이며, 에이전트를 실행하는 애플리케이션은 해당 공급업체의 약관을 준수해야 합니다. 제품을 출시하기 전에 최신 약관을 읽어 보세요. 이 섹션은 약관을 요약한 것으로 법률 자문이 아닙니다.

### Claude Code

Anthropic은 [법률 및 규정 준수](https://code.claude.com/docs/en/legal-and-compliance)에서 관련 규칙을 공개합니다. BYOA 0.1.0 출시 시점에는 다음 사항이 포함되어 있었습니다.

- Anthropic은 서드 파티 개발자가 자신의 애플리케이션에서 Claude.ai 로그인을 제공하거나, 사용자의 요금제 자격 증명으로 요청을 전달하거나, 해당 자격 증명을 취급하는 것을 허용하지 않습니다. 따라서 BYOA는 Claude 로그인을 시작하거나 표시하거나 완료하지 않습니다. 대신 `claude auth login` 명령어를 표시하고 사용자가 터미널에서 직접 실행하도록 합니다.
- 사용자는 수정하지 않은 Claude Code 프로그램에 자신의 구독으로 로그인할 수 있습니다.
- Claude Code를 사전 설치하거나 실행하는 제품은 Anthropic의 상업용 약관에 동의해야 하며, 프로그램이나 로그인 방법을 변경해서는 안 되고, 사용자의 사용량에 대한 요금을 대신 지불하거나 그 사용량을 재판매해서는 안 됩니다. 예외를 적용하려면 Anthropic과의 합의가 필요합니다.
- 제품이 Claude Code를 실행한다는 사실을 일반 텍스트로 명시할 수 있습니다. Claude Code의 이름이나 로고를 제품명, 기능명 또는 회사명의 일부로 사용하지 마세요.

BYOA를 이용해 자체 Claude Code 로그인 버튼을 만들지 마세요.

### Antigravity CLI

[Antigravity 약관](https://antigravity.google/terms) 제6조는 공식 프로그램 외부의 서드 파티 소프트웨어에서 Antigravity 자격 증명을 사용하는 것을 금지합니다. 단, 수정하지 않은 프로그램을 Agent Client Protocol과 같은 지원 인터페이스로 실행하는 서드 파티 사용자 인터페이스는 허용합니다. BYOA는 이 프로토콜과 수정하지 않은 프로그램을 사용합니다.

### 기타 에이전트

OpenAI, xAI, OpenCode 프로젝트 및 사용자가 설정한 모델 제공업체의 약관을 읽어 보세요. BYOA는 항상 수정하지 않은 프로그램을 실행하며 에이전트 이름을 로고 없이 일반 텍스트로 표시합니다.

## 다음 단계

- [명령줄](/ko/guide/byoa/command-line)에서는 에이전트에 로그인하고 실행하는 방법을 설명합니다.
- [보안 및 데이터](/ko/guide/byoa/security)에서는 에이전트가 접근할 수 있는 대상을 설명합니다.
