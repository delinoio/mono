# AI 에이전트로 운영

Claude Code, Codex, OpenCode 같은 AI 에이전트가 게이트웨이를 대신 운영할 수 있습니다. 에이전트는 요청이 실패하는 이유를 찾고, 계정과 비용을 보여 주고, 별칭을 변경하고, 계정 연결을 도와줍니다. 제공업체 키는 에이전트에 절대 전달되지 않습니다.

이 페이지는 게이트웨이를 관리하는 에이전트를 다룹니다. 에이전트의 모델 요청을 게이트웨이로 보내려면 [코딩 에이전트를 연결](/ko/guide/gateway/applications#coding-agents)하세요. 에이전트의 실행 하나를 제한하려면 [에이전트 실행](/ko/guide/gateway/agent-runs)을 사용하세요.

자체 설치 환경이나 [Gateway Cloud](/ko/guide/gateway/cloud)에서 MCP를 사용하려면 [Delino CLI](/ko/guide/getting-started/downloads)를 설치하세요.

## MCP 서버 연결 {#mcp}

`delino mcp`는 MCP(Model Context Protocol)를 사용하는 로컬 서버입니다. [저장된 로그인 정보](/ko/guide/gateway/cli#saved-login)를 사용하며 CLI와 같은 관리 작업을 호출합니다.

기존 서버 항목을 `delino` 하나로 교체하세요. 접근 범위를 제한하려면 `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` 또는 `--service sandrun`을 사용하세요. 기본적으로 게이트웨이는 읽기 전용이며 조직을 선택하면 각 Sand 서비스가 활성화됩니다.

클라이언트에는 도구 두 개가 표시됩니다. JavaScript 함수를 `code`로 전달하세요. `search`로 작업을 찾고 `execute`로 호출합니다. 스크립트마다 새 샌드박스를 사용합니다. 승인이 필요한 변경은 별도로 요청하세요.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => call('gateway_overview')"}}
```

1. 로그인 정보를 저장합니다. 가능하면 [에이전트 전용 서비스 계정](#access)을 사용하세요.
2. 변경 내용을 확인한 다음 서버를 등록합니다.

   ```bash
   delino mcp install claude-code --dry-run
   delino mcp install claude-code
   ```

   다른 클라이언트에는 `codex` 또는 `opencode`를 사용하세요. Gateway Cloud에서는 `--cloud`를 추가합니다.

3. 클라이언트를 다시 시작합니다. 그런 다음 "게이트웨이를 통한 요청이 왜 실패해?"처럼 질문해 보세요.

| 클라이언트  | 변경되는 파일                       |
| ----------- | ----------------------------------- |
| Claude Code | `~/.claude.json`                    |
| Codex       | `~/.codex/config.toml`              |
| OpenCode 2  | `~/.config/opencode/opencode.jsonc` |

- `mcp install`은 Linux와 macOS에서 작동합니다. 자체 항목만 변경하고 백업을 보관하며 파일에 토큰을 기록하지 않습니다. 항목을 제거하려면 `--undo`를 사용하세요.
- 다른 클라이언트에는 `delino` 명령어를 `mcp` 인수와 함께 등록하세요. 서버는 표준 입력과 출력을 사용합니다.
- `--url`과 `--workspace`로 다른 게이트웨이나 워크스페이스를 선택할 수 있습니다. 이 옵션은 항목에 저장됩니다.

## 에이전트의 작업 범위 선택 {#levels}

`--allow`로 서버의 수준을 설정합니다. 수준을 변경하려면 `mcp install`을 다시 실행하세요.

| 수준           | 에이전트가 할 수 있는 작업                                                                                                  |
| -------------- | --------------------------------------------------------------------------------------------------------------------------- |
| `read`(기본값) | 문제와 원인, 계정, 풀, 별칭, 모델, 가격 변경, 사용량, 구성 등 현재 상태를 봅니다.                                           |
| `configure`    | 되돌릴 수 있는 설정도 변경합니다. 풀, 별칭, 가격, 알림 규칙, 정책, 구성이 여기에 해당합니다. 제공업체는 변경할 수 없습니다. |
| `manage`       | 계정을 연결, 다시 연결, 제거하고, 새 가상 키로 코딩 에이전트를 설정하고, 그 밖의 관리 작업도 실행합니다.                    |

`read`로 시작하고, 작업에 필요한 경우에만 더 높은 수준을 선택하세요.

수준은 MCP 서버만 제한합니다. 모든 호출에는 로그인한 계정의 [권한](/ko/guide/gateway/access#roles)이 적용됩니다. 내 사용자 계정으로 명령어를 실행할 수 있는 에이전트는 저장된 로그인 정보를 직접 사용할 수도 있습니다.

## 에이전트 전용 로그인 {#access}

개인 세션은 12시간 후에 끝나며 본인의 모든 권한이 있습니다. 에이전트에는 만료일과 필요한 권한만 지정한 [서비스 계정](/ko/guide/gateway/access#service-accounts)을 만드세요.

```bash
expires="$(date -u -d '+90 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "<workspace-id>" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view"],ExpiresAt:$expires}' |
  delino-gateway rpc service.create --input - --json > service.json
```

macOS에서는 첫 번째 줄에 `date -u -v+90d +%Y-%m-%dT%H:%M:%SZ`를 사용하세요. 그런 다음 에이전트가 실행되는 컴퓨터의 사용자 계정에 토큰을 저장하고 파일을 삭제합니다.

```bash
jq -er '.Token' service.json |
  delino-gateway login --token --save --url https://gateway.example.org
```

| 수준        | 필요한 권한                            |
| ----------- | -------------------------------------- |
| `read`      | `view`                                 |
| `configure` | `view`, `manage`, `manage_keys`        |
| `manage`    | `view`, `use`, `manage`, `manage_keys` |

- 저장한 토큰은 같은 게이트웨이에 저장해 둔 본인의 로그인 정보를 대체합니다. 둘 다 필요하면 컴퓨터의 별도 사용자 계정으로 에이전트를 실행하세요.
- 서비스 계정은 만든 사람을 대신하여 작동합니다. 따라서 [본인 계정](/ko/guide/gateway/account-pools)을 사용하고 연결할 수 있습니다.
- 접근을 중단하려면 `service.revoke`를 사용하세요. 서비스 계정이 자신에게 발급한 가상 키도 함께 중지됩니다.
- Gateway Cloud에서는 [프로그램에 별도의 접근 권한 부여](/ko/guide/gateway/cloud#service-tokens)를 따르세요.

## 승인 {#approvals}

에이전트는 다음 작업을 하려면 먼저 사용자에게 승인을 받아야 합니다.

- 계정 등을 제거하는 작업
- 가상 키를 발급하거나 접근 권한을 부여하는 작업
- 정책, 알림 규칙 또는 구성 전체를 교체하는 작업
- `manage` 수준에 속하는 관리 작업

클라이언트가 대화 상자를 표시할 수 있으면 변경 내용을 보여 주고 사용자에게 묻습니다. 그렇지 않으면 에이전트가 미리보기와 확인 값을 받습니다. 이 값은 해당 변경 건에 한해 10분 이내에 한 번만 사용할 수 있습니다. 에이전트는 먼저 사용자에게 미리보기를 보여 주어야 합니다.

정책을 변경할 때 에이전트는 `execute`를 통해 `set_policy` 작업을 호출합니다. 이 작업은 새 정책과 교체될 정책을 함께 보여 줍니다. 범용 작업인 `run_action`은 `policy.set`을 거부합니다.

**경고:** 대화 상자가 없으면 게이트웨이는 에이전트가 사용자에게 물었는지 확인할 수 없습니다. `execute`에는 클라이언트의 권한 확인 기능을 사용하세요.

다음 작업은 항상 사용자가 직접 합니다.

- 본인 소유의 계정이며 제공업체의 약관이 게이트웨이를 통한 사용을 허용한다고 확인하는 일
- 로그인, 플랜 구매, 약관 동의
- 한도를 높이거나 비용이 드는 요청을 보낼지 결정하는 일

## 키가 대화에 노출되지 않는 방식 {#keys}

에이전트가 계정을 연결할 때 키는 내 브라우저에서 게이트웨이로 전달됩니다. 에이전트는 키를 볼 수 없습니다.

1. 에이전트가 서비스, 이름, 풀을 선택합니다. 내 컴퓨터에서 `127.0.0.1`의 임의 주소로 페이지가 열립니다.
2. 제공업체에서 키를 만들어 페이지에 붙여 넣고 본인 계정 확인을 완료합니다.
3. 게이트웨이가 키를 암호화해 저장합니다. 에이전트는 확인 결과와 다음 단계만 받습니다.

페이지는 한 번만 제출할 수 있으며 10분 후에 닫힙니다. MCP 서버가 실행되는 컴퓨터에서만 열 수 있습니다.

- OpenRouter에서는 에이전트가 로그인 절차를 시작할 수 있습니다. 이 경우 키를 복사하지 않고 새 키를 승인합니다.
- 에이전트가 코딩 에이전트를 설정하면 가상 키는 비공개 파일에 저장됩니다. 에이전트는 키 ID만 받습니다.
- 서버는 시크릿이 포함된 입력을 거부하고 결과에 있는 시크릿을 가립니다.

대화에서 키를 보내지 마세요. 이미 보냈다면 제공업체에서 해당 키를 삭제하고 새 키를 만드세요.

## 에이전트 스킬 설치 {#skill}

스킬은 일반적인 절차, 시크릿에 관한 규칙, 사용자가 직접 해야 하는 작업을 에이전트에 알려 줍니다. CLI만 사용하는 에이전트에도 도움이 됩니다. 첫 번째 명령어는 스킬을 설치하고, 두 번째 명령어는 내용을 출력합니다.

```bash
delino-gateway skill install claude-code
delino-gateway skill
```

스킬을 제거하려면 `--undo`를, 파일을 먼저 확인하려면 `--dry-run`을 사용하세요. 이름이 같은 다른 스킬은 교체하지 않습니다.

설치한 후 클라이언트의 스킬 디렉터리가 바뀌었다면 새 설치는 중단되고 이전 파일이 표시됩니다. 먼저 `skill install`을 `--undo`와 함께 실행해 이전 파일을 제거한 다음 스킬을 다시 설치하세요.

## 다른 프로그램 사용 {#api}

- `delino-gateway actions --json`은 모든 관리 작업을 권한, 입력 스키마, 예시와 함께 반환합니다. 다른 프로그램은 [`action.describe`](/ko/guide/gateway/cli#actions)를 호출할 수 있습니다. `Destructive`는 사람의 승인이 필요한 작업을 나타냅니다. 이 명령어는 [저장된 로그인 정보](/ko/guide/gateway/cli#saved-login) 또는 `DELINO_GATEWAY_TOKEN`을 사용합니다.
- 게이트웨이의 `GET /llms.txt`는 에이전트를 위한 짧은 공개 텍스트입니다. 설치 환경에 관한 데이터는 포함되지 않습니다.

## 다음 단계

- [본인 계정 풀](/ko/guide/gateway/account-pools)에서는 에이전트가 연결할 수 있는 계정을 설명합니다.
- [사용자 및 접근 권한](/ko/guide/gateway/access)에서는 서비스 계정과 감사 로그를 설명합니다.
- [명령어 참조](/ko/guide/gateway/cli)에서는 모든 명령어를 확인할 수 있습니다.
