# 명령줄

`byoa` 명령을 사용하면 컴퓨터에 설치된 코딩 에이전트를 확인하고, 로그인하고, 실행할 수 있습니다. 이 페이지에서는 터미널에서 사용하는 방법을 설명합니다. 애플리케이션에서 `byoa`를 사용하려면 [Tauri 통합](/ko/guide/byoa/tauri)을 참조하세요.

## 설치

[`byoa@0.1.0` 릴리스](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0)에서 플랫폼에 맞는 실행 파일을 다운로드하세요. Homebrew, npm 또는 기타 패키지 관리자용 패키지는 제공되지 않습니다.

| 플랫폼               | 파일                     |
| -------------------- | ------------------------ |
| Linux, `amd64`       | `byoa-linux-amd64`       |
| Linux, `arm64`       | `byoa-linux-arm64`       |
| macOS, Intel         | `byoa-darwin-amd64`      |
| macOS, Apple silicon | `byoa-darwin-arm64`      |
| Windows, `amd64`     | `byoa-windows-amd64.exe` |
| Windows, `arm64`     | `byoa-windows-arm64.exe` |

macOS 또는 Linux에서는 다음 단계를 따르세요.

1. 실행 파일과 `SHA256SUMS`를 다운로드하세요. 다음은 `amd64` Linux의 예입니다.

   ```sh
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-linux-amd64
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/SHA256SUMS
   ```

2. 다운로드한 파일을 검증하세요. Linux에서는 다음 명령을 실행하세요.

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

   macOS에서는 다음 명령을 실행하세요.

   ```sh
   shasum -a 256 --check --ignore-missing SHA256SUMS
   ```

   명령을 실행하면 파일 이름과 `OK`가 출력됩니다.

3. `PATH`에 포함된 디렉터리에 설치하세요.

   ```sh
   mkdir -p ~/.local/bin
   install -m 0755 byoa-linux-amd64 ~/.local/bin/byoa
   ```

4. 설치를 확인하세요.

   ```sh
   byoa version
   ```

   명령을 실행하면 `0.1.0`이 출력됩니다.

Windows에서는 파일 이름을 `byoa.exe`로 변경하고 `PATH`에 포함된 디렉터리로 이동하세요. macOS용 파일은 서명과 공증을 마쳤습니다. Windows용 파일은 서명되지 않았으므로 처음 실행하기 전에 Windows에서 경고가 표시될 수 있습니다.

`byoa`를 업데이트하려면 최신 릴리스의 파일로 교체하세요. 제거하려면 파일을 삭제하세요. `byoa`는 설정이나 데이터를 저장하지 않습니다.

## 에이전트 확인

```sh
byoa status
```

지원되는 에이전트마다 한 줄씩 출력됩니다.

```text
AGENT        VERSION  STATE
codex        0.179.0  ready (user@example.com, plus)
claude-code  2.1.352  logged out, run: claude auth login
grok         1.0.116  ready (API key)
antigravity  -        not installed
opencode     1.19.6   ready
```

| 상태                                | 의미 및 다음 단계                                                                                           |
| ----------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| `ready`                             | 에이전트를 실행할 수 있습니다. 에이전트가 계정, 요금제 또는 `API key` 정보를 제공하면 상태 뒤에 표시됩니다. |
| `logged out`                        | `byoa login` 또는 해당 줄에 표시된 명령으로 로그인하세요.                                                   |
| `not installed`                     | `byoa`가 프로그램을 찾지 못했습니다. [에이전트를 설치하세요](/ko/guide/byoa/agents#install).                |
| `too old, needs <version> or later` | 에이전트를 업데이트하세요.                                                                                  |
| `login state unknown`               | 에이전트가 응답하지 않았습니다. 에이전트를 직접 실행하여 이유를 확인하세요.                                 |

OpenCode에는 로그인이 필요 없는 모델이 있으므로 항상 `ready` 상태입니다.

스크립트에서는 `byoa status --json`을 사용하세요. [프로토콜의 필드](/ko/guide/byoa/protocol#agent-status)가 포함된 JSON 객체 하나가 출력됩니다.

## 로그인

`byoa`는 에이전트의 로그인 절차를 시작합니다. 인증 정보는 에이전트가 저장하며 `byoa`는 이를 읽지 않습니다.

```sh
byoa login codex
byoa login --device-code codex
byoa login grok
byoa login antigravity
```

- Codex의 경우 명령을 실행하면 페이지 주소가 출력됩니다. 해당 페이지를 열고 이 컴퓨터에서 로그인을 완료하세요. `--device-code`를 사용하면 페이지 주소와 코드가 출력되며 다른 컴퓨터의 브라우저를 사용할 수 있습니다.
- Grok은 로그인할 때 항상 코드를 사용합니다.
- Antigravity의 경우 에이전트가 브라우저를 엽니다. 명령을 실행한 터미널에도 페이지 주소가 출력됩니다.
- Claude Code와 OpenCode의 경우 `byoa`에서 로그인 절차를 시작할 수 없습니다. 대신 에이전트의 로그인 명령인 `claude auth login` 또는 `opencode auth login`이 출력됩니다.

명령은 로그인이 완료될 때까지 기다린 후 `Codex is logged in.`과 같은 메시지를 출력합니다. 중지하려면 Ctrl+C를 누르세요.

Codex, Grok 또는 Antigravity에서 로그아웃하려면 다음과 같이 실행하세요.

```sh
byoa logout codex
```

**경고:** 로그아웃은 `byoa`에만 적용되는 것이 아니라 설치된 에이전트에 적용됩니다. 따라서 터미널과 다른 모든 애플리케이션에서도 해당 에이전트가 로그아웃됩니다.

## 프롬프트 실행 {#run-a-prompt}

프로젝트 디렉터리로 이동한 다음 프롬프트를 인수로 전달하세요.

```sh
cd ~/projects/my-app
byoa run --agent claude-code "Run the tests and explain the failures"
```

`--agent`를 지정하지 않으면 `byoa`는 Codex를 사용합니다. 답변은 stdout으로, 작업, 질문 및 세션 ID는 stderr로 출력됩니다.

```text
Claude Code, claude-sonnet
I will run the tests.
Run: npm test
Claude Code asks for permission: npm test
Reason: This command requires approval
  1) Allow once
  2) Always allow this action in this run
  3) Reject
Select an option: 1
All tests pass.
Session: 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10
```

옵션 번호를 입력하고 Enter를 누르세요. 옵션은 에이전트가 제공하므로 에이전트에 따라 다를 수 있습니다.

실행을 중지하려면 Ctrl+C를 누르세요. 에이전트가 이미 변경한 내용은 파일에 그대로 남습니다.

### 대화 이어가기

이전 실행의 세션 ID를 전달하세요. 같은 에이전트와 같은 디렉터리를 사용하세요.

```sh
byoa run --agent claude-code --session 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10 "Now fix the first failure"
```

`--model`을 추가하지 않으면 실행할 때마다 에이전트의 기본 모델을 사용합니다. 이전 실행의 모델을 사용하지 않습니다.

### 스크립트에서 사용

파일이나 파이프에서 프롬프트를 읽으려면 프롬프트로 `-`를 사용하세요.

```sh
byoa run --dir ~/projects/my-app - < prompt.txt > answer.txt
```

stdin 또는 stderr가 터미널이 아니거나 stdin으로 프롬프트를 받는 경우 `byoa`는 질문할 수 없습니다. 이 경우 모든 권한 요청을 거부하고 다음 메시지를 출력합니다.

```text
Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.
```

작업이 거부되어도 에이전트가 해당 작업 없이 계속 진행할 수 있으므로 종료 코드가 0일 수 있습니다. 답변을 확인하세요.

에이전트가 질문 없이 작업을 수행하도록 하려면 `--auto-approve`를 추가하세요.

**경고:** `--auto-approve`를 사용하면 에이전트가 사용자 계정으로 실행할 수 있는 모든 명령을 실행하고 변경할 수 있는 모든 파일을 변경할 수 있습니다. Codex의 경우 Codex 샌드박스도 비활성화됩니다. 중요한 데이터가 없는 가상 머신이나 컨테이너에서만 사용하세요.

실행에 실패하거나 모델이 요청을 거부하거나 에이전트가 자체 한도에 도달하여 중지되면 종료 코드 1로 실행이 끝납니다. [모든 종료 코드](/ko/guide/byoa/command-reference#exit-codes)를 참조하세요.

## 다음 단계

- [지원되는 에이전트](/ko/guide/byoa/agents)에서는 에이전트 간의 차이점을 설명합니다.
- [명령어 참조](/ko/guide/byoa/command-reference)에서는 모든 플래그를 확인할 수 있습니다.
