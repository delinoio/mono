# 명령어 참조

`delino-gateway`는 하나의 실행 파일로 서버와 관리 도구 역할을 모두 합니다. `init`과 `service.create`의 `ExpiresAt` 필드는 0.3.0 버전에서 추가되었습니다. `setup`, `whoami`, `logout` 명령어, `--save`와 `--token` 옵션, 가격 검토 작업, `CachedUSD`, `CacheWriteUSD`, `Tiers`, `Clear` 필드를 사용하려면 0.4.0 이상 버전이 필요합니다. `actions` 명령어와 계정·풀 작업을 사용하려면 0.5.0 이상 버전이 필요합니다. `account`, `skill` 명령어를 사용하려면 0.6.0 이상 버전이 필요합니다. `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID`를 사용하려면 0.7.0 이상 버전이 필요합니다.

## 명령어

| 명령어                                                                 | 기능                                                                                                             |
| ---------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                 | 서버를 시작합니다. [설정](/ko/guide/gateway/settings)을 읽습니다.                                                |
| `delino-gateway bootstrap <email>`                                     | 새 설치 환경의 소유자를 만듭니다. 한 번만 실행할 수 있습니다. 데이터베이스에 직접 연결합니다.                    |
| `delino-gateway init [<directory>]`                                    | [Docker Compose 설치 환경](/ko/guide/gateway/docker-compose)을 만듭니다.                                         |
| `delino-gateway login <email>`                                         | 로그인하고 개인 세션을 출력합니다.                                                                               |
| `delino-gateway whoami`                                                | [저장된 로그인 정보](#saved-login)를 확인하고 해당 계정과 워크스페이스를 표시합니다.                             |
| `delino-gateway logout`                                                | 세션을 종료하고 저장된 로그인 정보를 삭제합니다.                                                                 |
| `delino-gateway rpc <action> [--input <file>]`                         | [관리 작업](#actions) 하나를 실행합니다.                                                                         |
| `delino-gateway actions [<action>]`                                    | 관리 작업의 목록을 표시하거나 작업 하나의 입력 스키마와 예시를 표시합니다.                                       |
| `delino-gateway setup <client> --model <alias>`                        | [Claude Code, Codex 또는 OpenCode](/ko/guide/gateway/applications#coding-agents)가 별칭을 사용하도록 설정합니다. |
| `delino-gateway account connect <service> --name <name> --pool <pool>` | [본인 계정](/ko/guide/gateway/account-pools#connect) 하나를 연결합니다.                                          |
| `delino-gateway account list`                                          | 계정의 상태와 다음 단계를 표시합니다.                                                                            |
| `delino-gateway account status [<name>]`                               | 플랜, 사용량 기간, 모든 다음 단계를 표시합니다.                                                                  |
| `delino-gateway account reconnect <name>`                              | 계정의 키를 교체합니다.                                                                                          |
| `delino-gateway account remove <name>`                                 | 게이트웨이에서 계정을 삭제합니다.                                                                                |
| `delino-gateway account help`                                          | `account` 명령어의 모든 옵션을 출력합니다.                                                                       |
| `delino mcp [--allow <level>]`                                         | AI 에이전트용 [MCP 서버](/ko/guide/gateway/ai-agents)를 실행합니다.                                              |
| `delino mcp install <client>`                                          | Claude Code, Codex 또는 OpenCode에 MCP 서버를 등록합니다.                                                        |
| `delino-gateway skill`                                                 | [에이전트 스킬](/ko/guide/gateway/ai-agents#skill)을 출력합니다.                                                 |
| `delino-gateway skill install <client>`                                | 클라이언트 하나에 에이전트 스킬을 설치합니다.                                                                    |
| `delino-gateway cloud login`                                           | [Gateway Cloud](/ko/guide/gateway/cloud)에 로그인하고 액세스 토큰을 출력합니다.                                  |
| `delino-gateway cloud whoami`                                          | 저장된 Gateway Cloud 로그인 정보를 확인합니다.                                                                   |
| `delino-gateway cloud logout`                                          | 저장된 Gateway Cloud 로그인 정보를 폐기하고 삭제합니다.                                                          |
| `delino-gateway cloud rpc <action> [--input <file>]`                   | Gateway Cloud에서 관리 작업을 실행합니다.                                                                        |
| `delino-gateway cloud register <name>`                                 | Hybrid용으로 설치 환경을 등록합니다.                                                                             |
| `delino-gateway cloud list`                                            | 내 설치 환경 목록을 표시합니다.                                                                                  |
| `delino-gateway cloud get <id> [<before-unix>]`                        | 설치 환경의 정책, 상태, 사용량을 표시합니다.                                                                     |
| `delino-gateway cloud publish <id> <expected-version> --input <file>`  | 정책을 게시합니다.                                                                                               |
| `delino-gateway cloud rotate <id>`                                     | 설치 환경의 자격 증명을 교체합니다.                                                                              |
| `delino-gateway cloud revoke <id>`                                     | 등록을 영구적으로 종료합니다.                                                                                    |
| `delino-gateway version`                                               | 버전을 출력합니다.                                                                                               |
| `delino-gateway help`                                                  | 명령어 목록을 출력합니다.                                                                                        |

`delino-gateway` 명령어 뒤에 `-h`, `--help` 또는 `--version`을 붙이면 도움말이나 버전만 출력하고 명령어는 실행하지 않습니다. `delino mcp`는 `-h`와 `--help`만 지원하며 `--version`은 지원하지 않습니다.

`<client>`는 `claude-code`, `codex` 또는 `opencode`입니다. Gateway Cloud에서는 `setup`, `account`, `delino mcp`, `delino mcp install`에 `--cloud`를 추가하세요.

## 옵션

| 옵션               | 기본값                                                                       | 설명                                                                                                                                                                                                                        |
| ------------------ | ---------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--input <file>`   | `{}`                                                                         | 최대 64 MiB 크기의 JSON 객체 하나가 담긴 파일입니다. `-`를 지정하면 표준 입력에서 읽습니다. `rpc`, `cloud rpc`, `cloud publish`에서만 사용할 수 있습니다. 게이트웨이는 이 파일을 전달하는 [요청](#api)의 크기도 제한합니다. |
| `--save`           | 꺼짐                                                                         | 로그인 정보를 저장합니다. `login`과 `cloud login`에서만 사용할 수 있습니다.                                                                                                                                                 |
| `--token`          | 꺼짐                                                                         | 표준 입력에서 서비스 계정 토큰을 읽습니다. `login`과 `cloud login`에서 `--save`와 함께만 사용할 수 있습니다.                                                                                                                |
| `--cloud`          | 꺼짐                                                                         | Gateway Cloud와 해당 로그인 정보를 사용합니다. `setup`, `account`, `delino mcp`, `delino mcp install`에서만 사용할 수 있습니다.                                                                                             |
| `--dry-run`        | 꺼짐                                                                         | 변경 내용을 표시만 하고 아무것도 쓰지 않습니다. `init`, `setup`, `delino mcp install`, `skill install`에서만 사용할 수 있습니다.                                                                                            |
| `--undo`           | 꺼짐                                                                         | 이전 상태를 복원합니다. `setup`, `delino mcp install`, `skill install`에서만 사용할 수 있습니다.                                                                                                                            |
| `--json`           | 꺼짐                                                                         | 결과와 오류를 JSON으로 출력합니다. `delino-gateway` 명령어에서만 사용할 수 있습니다. `delino mcp install`은 `--output json`을 사용하며, `delino mcp`는 JSON 출력을 지원하지 않습니다.                                       |
| `--url <url>`      | `DELINO_GATEWAY_URL`, 저장된 로그인 정보의 서버 또는 `http://127.0.0.1:8080` | 게이트웨이 주소입니다. `cloud` 명령어와 `--cloud`를 사용할 때의 기본값은 `https://gateway.api.delino.io`입니다.                                                                                                             |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE` 또는 저장된 로그인 정보의 워크스페이스            | 작업을 실행할 워크스페이스입니다. `cloud` 명령어는 이 변수를 사용하지 않습니다.                                                                                                                                             |

주소는 HTTPS를 사용해야 합니다. HTTP는 `127.0.0.1`과 같은 루프백 IP 주소에서만 사용할 수 있습니다. `localhost`라는 이름은 허용되지 않습니다.

## 환경 변수

| 변수                                   | 설명                                                                                                                                                                     |
| -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `DELINO_GATEWAY_URL`                   | `login`, `rpc`와 그 밖의 관리 명령어에 사용할 자체 설치 환경의 주소입니다.                                                                                               |
| `DELINO_GATEWAY_TOKEN`                 | `rpc`, `actions`, `account`, `delino mcp` 같은 명령어에 사용할 개인 세션 또는 서비스 계정의 토큰입니다. 설정하지 않으면 [저장된 로그인 정보](#saved-login)를 사용합니다. |
| `DELINO_GATEWAY_WORKSPACE`             | 이 명령어들에 사용할 워크스페이스 ID입니다.                                                                                                                              |
| `DELINO_GATEWAY_PASSWORD`              | `bootstrap`과 `login`에 사용할 비밀번호입니다. 설정하지 않으면 파이프로 비밀번호를 전달하세요.                                                                           |
| `DELINO_GATEWAY_KEY`                   | `setup`에 사용할 가상 키입니다.                                                                                                                                          |
| `DELINO_GATEWAY_PROVIDER_KEY`          | `account connect`와 `account reconnect`에 사용할 제공업체 키입니다.                                                                                                      |
| `DELINO_GATEWAY_CLOUD_TOKEN`           | `cloud` 명령어와 `--cloud`에 사용할 액세스 토큰 또는 서비스 토큰입니다.                                                                                                  |
| `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` | Gateway Cloud에서 사용하는 조직의 ID입니다. CLI는 Gateway Cloud에 보내는 요청에 이 ID를 포함합니다.                                                                      |
| `DELINO_GATEWAY_LOGTO_ENDPOINT`        | `cloud login`에 사용할 로그인 엔드포인트입니다.                                                                                                                          |
| `DELINO_GATEWAY_LOGTO_APP_ID`          | `cloud login`에 사용할 애플리케이션 ID입니다.                                                                                                                            |
| `DELINO_GATEWAY_LOGIN_STORE`           | `keychain`(기본값) 또는 `file`입니다. [로그인 정보](#saved-login)를 저장할 위치입니다.                                                                                   |
| `NO_COLOR`                             | 아무 값이나 지정하면 오류 메시지의 색상이 꺼집니다.                                                                                                                      |

명령어는 터미널에서 비밀번호 입력을 요청하지 않습니다. `--save`를 지정한 경우에만 로그인 정보를 저장합니다.

## 로그인 정보 저장 {#saved-login}

`--save`를 지정하면 이후 명령어에서 환경 변수 없이도 저장된 로그인 정보와 그 서버, 워크스페이스를 사용합니다.

```bash
read -rs -p 'Password: ' password
printf '%s\n' "$password" |
  delino-gateway login <email> --save --url https://gateway.example.org
unset password
delino-gateway whoami
delino-gateway rpc policy.get
```

개인 세션은 12시간 후에 종료됩니다. AI 에이전트나 다른 프로그램에는 [서비스 계정](/ko/guide/gateway/access#service-accounts)의 토큰을 저장하세요. 명령어는 표준 입력에서 토큰을 읽습니다.

```sh
delino-gateway login --token --save --url https://gateway.example.org < <token-file>
```

- CLI는 운영 체제의 키체인에 로그인 정보를 보관합니다. 사용할 수 있는 키체인이 없으면 사용자 설정 디렉터리(예: `~/.config`)의 `delino-gateway/logins.json`에 토큰을 암호화하지 않고 저장하고 그 사실을 알립니다. 이 파일은 본인만 읽을 수 있습니다.
- 예약 작업처럼 키체인이 잠긴 컴퓨터에서 실행한다면 로그인할 때 `DELINO_GATEWAY_LOGIN_STORE=file`을 설정하세요.
- CLI는 토큰을 저장할 때 사용한 URL로만 토큰을 전송합니다. `DELINO_GATEWAY_TOKEN`이 저장된 로그인 정보보다 우선합니다.
- `whoami`는 로그인 정보를 확인하고 서버, 계정, 워크스페이스, 만료일을 표시합니다. 토큰은 절대 표시하지 않습니다.
- `logout`은 서버에서 세션을 종료하고 저장된 로그인 정보를 삭제합니다. 서비스 계정 토큰은 폐기하지 않습니다.
- `cloud login`, `cloud whoami`, `cloud logout`은 [Gateway Cloud](/ko/guide/gateway/cloud#sign-in)에서 같은 작업을 수행합니다.

## 터미널에서 세션 유지 {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

세션은 12시간 후에 만료됩니다. `login`은 첫 번째 워크스페이스를 선택합니다. 모든 워크스페이스 목록을 보려면 `delino-gateway rpc identity.list`를 사용하세요. 프로그램에는 [서비스 계정](/ko/guide/gateway/access#service-accounts)의 토큰을 사용하세요.

## 출력 및 종료 상태

- 결과는 표준 출력으로, 오류는 표준 오류로 보냅니다.
- `--json`을 지정하지 않으면 출력은 작업의 `Request ID`로 시작하며 한 줄에 필드 하나씩 표시됩니다. 목록이 비어 있으면 `No results.`가 출력됩니다.
- 입력이 잘못되면 오류에 `message`와 `field`가 포함되며 대부분 `hint`도 포함됩니다. `field`는 `/Routes/0/Provider`처럼 입력 안의 경로를 나타냅니다.
- 종료 상태는 성공하면 0, 오류가 나면 항상 1입니다.
- 각 호출의 제한 시간은 2분입니다. 명령어는 호출을 재시도하지 않습니다.

변경 중에 연결이 끊기면 변경 요청을 다시 보내기 전에 현재 상태나 [감사 로그](/ko/guide/gateway/access#audit)를 확인하세요.

## 관리 작업 {#actions}

필드를 JSON 객체 하나로 보내세요. 필드 이름은 대문자로 시작합니다. 목록 조회 작업은 워크스페이스의 모든 항목을 반환합니다. 페이지 나누기는 지원하지 않습니다.

**권한** 열에는 워크스페이스에서 필요한 [권한](/ko/guide/gateway/access#roles)이 표시됩니다.

게이트웨이는 자신의 작업을 직접 설명할 수 있습니다. 두 명령어 모두 [저장된 로그인 정보](#saved-login) 또는 `DELINO_GATEWAY_TOKEN`을 사용합니다. 첫 번째 명령어는 모든 작업을 권한과 함께 표시하고, 두 번째 명령어는 작업 하나의 입력 스키마와 예시를 표시합니다.

```bash
delino-gateway actions
delino-gateway actions alias.set
```

`--json`을 지정하면 시크릿이 들어가는 필드, 작업의 사용 가능 여부, 파괴적 작업인지 여부도 표시됩니다.

### 제공업체 및 모델

| 작업                | 권한          | 입력                                                                                                                                                                                       |
| ------------------- | ------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `catalog.search`    | `view`        | `Query`                                                                                                                                                                                    |
| `provider.list`     | `view`        | 없음                                                                                                                                                                                       |
| `provider.set`      | `manage_keys` | [제공업체 필드](/ko/guide/gateway/providers#fields), `CreateOnly`                                                                                                                          |
| `provider.delete`   | `manage_keys` | `Name`                                                                                                                                                                                     |
| `credential.list`   | `view`        | 없음                                                                                                                                                                                       |
| `credential.set`    | `manage_keys` | `Name`, `Provider`, `Secret` 또는 `Ref`, [제한 사항](/ko/guide/gateway/providers#restrict). [본인 계정](/ko/guide/gateway/account-pools#plan)에는 `OwnAccount`, `Plan`, `ExpiresAt`도 사용 |
| `credential.revoke` | `manage_keys` | `Name`                                                                                                                                                                                     |
| `account.connect`   | `manage_keys` | `Service`, `Name`, `Pool`, `Secret` 또는 `Ref`, `OwnAccount`, `Tier`, `Plan`, `ExpiresAt`                                                                                                  |
| `account.usage`     | `view`        | 없음                                                                                                                                                                                       |
| `pool.list`         | `view`        | 없음                                                                                                                                                                                       |
| `pool.set`          | `manage_keys` | `Name`, `Strategy`, `Members`, `Models`                                                                                                                                                    |
| `pool.delete`       | `manage_keys` | `Name`                                                                                                                                                                                     |
| `model.sync`        | `manage_keys` | `Provider`, `Key`                                                                                                                                                                          |
| `model.list`        | `view`        | `Provider`                                                                                                                                                                                 |
| `model.status`      | `view`        | `Provider`                                                                                                                                                                                 |
| `model.set`         | `manage`      | `Provider`, `ID`, `InputUSD`, `OutputUSD`, `CachedUSD`, `CacheWriteUSD`, `Tiers`, `Context`, `Features`, `RetiresAt`, `Deprecated`, `Replacement`, `Clear`                                 |
| `model.review`      | `view`        | `Provider`, `All`. 대기 중인 [가격 변경](/ko/guide/gateway/providers#price-review)을 표시                                                                                                  |
| `model.resolve`     | `manage`      | `Provider`, `ID`, `Proposal`, `Decision`: `accept` 또는 `keep`                                                                                                                             |
| `model.compare`     | `view`        | `Models`: `Provider`와 `ID`가 포함된 객체 2~32개의 목록                                                                                                                                    |
| `model.retirements` | `view`        | `Days`(0~3650), `Provider`                                                                                                                                                                 |

### 별칭, 정책 및 구성

| 작업                   | 권한                     | 입력                                                                                                            |
| ---------------------- | ------------------------ | --------------------------------------------------------------------------------------------------------------- |
| `alias.list`           | `view`                   | 없음                                                                                                            |
| `alias.set`            | `manage`                 | `Name`, `Routes`, `Rules`, `Strategy`, `LocalOnly`                                                              |
| `alias.delete`         | `manage`                 | `Name`                                                                                                          |
| `simulate`, `estimate` | `use`                    | `Key`, `Model`, `Text` 또는 `Body`, `Path`, `MaxTokens`, `IP`, `Task`, `Session`, `Run`, `Customer`, `Priority` |
| `policy.get`           | `view`                   | `Key`, `Customer`                                                                                               |
| `policy.set`           | `manage`                 | `Key` 또는 `Customer`, `Access`, `Limits`, `Guard`, `Priorities`, `TrustedCustomer`                             |
| `config.get`           | `view`                   | 없음                                                                                                            |
| `config.preview`       | `manage`                 | `YAML`                                                                                                          |
| `config.apply`         | `manage`와 `manage_keys` | `YAML`, `Confirmation`                                                                                          |
| `config.history`       | `view`                   | 없음                                                                                                            |
| `config.rollback`      | `manage`와 `manage_keys` | `Version`, `Confirmation`                                                                                       |
| `config.import`        | `manage`                 | `YAML`                                                                                                          |
| `cache.invalidate`     | `manage`                 | 없음                                                                                                            |
| `backup.create`        | `view`와 `manage_keys`   | `Password`                                                                                                      |
| `backup.restore`       | `manage`와 `manage_keys` | `Password`, `Archive`, `Confirmation`, `SourceWorkspace`, `GrantMappings`                                       |

### 가상 키 및 실행

| 작업                      | 권한             | 입력                                                                                  |
| ------------------------- | ---------------- | ------------------------------------------------------------------------------------- |
| `key.list`                | `view`           | 없음                                                                                  |
| `key.issue`               | `manage`와 `use` | `Name`, `Owner`, `Models`, `Providers`, `Requests`, `Tokens`, `MicroUSD`, `ExpiresAt` |
| `key.update`              | `manage`         | `KeyID`와 변경할 필드                                                                 |
| `key.rotate`              | `manage`와 `use` | `KeyID`, `OverlapSeconds`                                                             |
| `key.schedule`            | `manage`와 `use` | `KeyID`, `At`, `Destination`, `OverlapSeconds`                                        |
| `key.cancel`              | `manage`         | `KeyID`                                                                               |
| `key.derive`              | `manage`와 `use` | `KeyID`, `ExpiresAt`, `Name`, `RunID`, 그리고 `key.issue`의 한도                      |
| `key.revoke`              | `manage`         | `KeyID`, `VersionID`                                                                  |
| `run.start`               | `use`            | `KeyID`, `ParentID`, `Runtime`, `Requests`, `Tokens`, `MicroUSD`                      |
| `run.list`                | `view`           | 없음                                                                                  |
| `run.get`                 | `view`           | `RunID`                                                                               |
| `tool.record`             | `use`            | `RunID`, `RequestID`, `CallID`, `Name`, `DurationMS`, `Outcome`, `Rule`               |
| `run.stop`, `run.confirm` | `manage`         | `RunID`                                                                               |

### 요청, 사용량 및 모니터링

| 작업                                         | 권한     | 입력                                                                        |
| -------------------------------------------- | -------- | --------------------------------------------------------------------------- |
| `request.list`                               | `view`   | 없음                                                                        |
| `request.get`                                | `view`   | `ID`                                                                        |
| `playground`                                 | `use`    | `Token`, `Models`, `Text`, `Confirm`                                        |
| `shadow.compare`                             | `view`   | `From`, `To`                                                                |
| `video.cancel`                               | `manage` | `ID`, `Key`, `RunID`                                                        |
| `usage.get`, `usage.list`                    | `view`   | `From`, `To`, `GroupBy` 및 [필터](/ko/guide/gateway/usage#group)            |
| `usage.reconcile`                            | `manage` | `ID`, `ChargeUSD`, `Input`, `Output`                                        |
| `billing.get`                                | `view`   | `Account`, `Provider`, `From`, `To`, `Currency`                             |
| `billing.set`                                | `manage` | `billing.get`의 필드와 `MicroUSD`                                           |
| `budget.alerts`, `status.get`, `monitor.get` | `view`   | 없음                                                                        |
| `monitor.configure`                          | `manage` | `Rules`, `Publish`                                                          |
| `monitor.replay`                             | `manage` | `ID`                                                                        |
| `audit.list`                                 | `manage` | 없음. 워크스페이스를 지정하지 않으면 설치 환경 소유자만 사용할 수 있습니다. |

### 계정 및 접근 권한

이 작업에는 워크스페이스가 필요하지 않습니다. 게이트웨이는 입력에 지정한 조직이나 팀에서 내 역할을 확인합니다.

| 작업                            | 사용 대상                                        | 입력                                                |
| ------------------------------- | ------------------------------------------------ | --------------------------------------------------- |
| `login`                         | 모든 사용자                                      | `Email`, `Password`                                 |
| `accept`, `reset`               | 일회용 토큰 소지자                               | `Token`, `Password`                                 |
| `oidc.login`                    | 연결된 계정이 있는 사용자                        | `Token`                                             |
| `oidc.link`                     | 본인 계정                                        | `Token`                                             |
| `identity.list`, `session.list` | 본인 계정                                        | 없음                                                |
| `action.describe`               | 로그인한 모든 사용자                             | `Action`                                            |
| `session.revoke`                | 본인 계정                                        | `ID`                                                |
| `organization.create`           | 설치 환경 소유자                                 | `Name`                                              |
| `team.create`                   | 조직에서 `manage` 권한이 있는 사용자             | `Name`, `Organization`                              |
| `workspace.create`              | 팀에서 `manage` 권한이 있는 사용자               | `Name`, `Team`                                      |
| `invite`                        | 해당 범위에서 `manage_roles` 권한이 있는 사용자  | `Email`, `Scope`, `Role`                            |
| `role.bind`                     | 해당 범위에서 `manage_roles` 권한이 있는 사용자  | `User`, `Scope`, `Role`                             |
| `role.remove`                   | 해당 범위에서 `manage_roles` 권한이 있는 사용자  | `User`, `Scope`                                     |
| `team.transfer`                 | 두 팀 모두에서 `manage_roles` 권한이 있는 사용자 | `User`, `Scope`, `Team`, `Role`                     |
| `service.create`                | 해당 범위에서 `manage_roles` 권한이 있는 사용자  | `Name`, `Scope`, `Role`, `Permissions`, `ExpiresAt` |
| `service.revoke`                | 생성자 또는 `manage_roles` 권한이 있는 사용자    | `ID`                                                |
| `recover`                       | 설치 환경 소유자                                 | `User`                                              |
| `hybrid.status`                 | 설치 환경 소유자                                 | 없음                                                |
| `hybrid.replay`                 | 설치 환경 소유자                                 | `ID`                                                |

서비스 계정은 `identity.list`와 `action.describe`를 사용할 수 있지만 이 표의 다른 작업은 사용할 수 없습니다.

## 관리 API 직접 호출 {#api}

콘솔과 CLI는 같은 API를 사용합니다. 프로그램에서 HTTP와 JSON을 사용해 이 API를 호출할 수 있습니다.

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson`은 입력 객체를 담은 JSON 문자열입니다. 메시지 크기는 최대 16 MiB입니다. `backup.restore` 메시지는 압축하지 않았고 로그인한 호출자가 보낸 경우 최대 64 MiB입니다.
- 성공 응답에는 `requestId`와 `resultJson`이 포함됩니다. `resultJson`을 JSON으로 디코딩하세요.
- 오류 응답의 `code`에는 [Connect](https://connectrpc.com/docs/protocol/#error-codes) 코드가, `message`에는 게이트웨이 코드가 들어 있습니다. `X-Request-ID` 헤더에는 요청 ID가 들어 있습니다.
- 입력이 잘못되면 오류의 세부 정보에 설명과 `field`가 포함되며 대부분 `hint`도 포함됩니다.

| `code`                | `message`                 | 설명                                                                              |
| --------------------- | ------------------------- | --------------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | 알 수 없는 작업이나 필드 또는 허용되지 않는 값입니다.                             |
| `unauthenticated`     | `authentication_required` | 토큰이 없거나 잘못되었거나 만료되었습니다.                                        |
| `permission_denied`   | `permission_denied`       | 역할에 이 작업의 권한이 없거나 객체가 다른 범위에 속합니다.                       |
| `already_exists`      | `conflict`                | 객체가 이미 존재하거나 현재 상태에서는 변경할 수 없습니다.                        |
| `failed_precondition` | `preview_required`        | 확인 정보가 현재 상태와 일치하지 않습니다.                                        |
| `resource_exhausted`  | `request_too_large`       | 요청이 크기 제한을 넘었습니다. 아무것도 변경되지 않았습니다.                      |
| `resource_exhausted`  | `archive_too_large`       | `backup.create`가 크기 제한에 맞는 아카이브를 반환할 수 없습니다.                 |
| `resource_exhausted`  | `rate_limited`            | 비밀번호, 초대 또는 복구 시도 횟수가 너무 많습니다. `Retry-After`만큼 기다리세요. |
| `not_found`           | `resource_unavailable`    | 객체가 존재하지 않습니다.                                                         |
| `unavailable`         | `provider_unavailable`    | 제공업체의 모델 목록을 읽을 수 없습니다.                                          |
| `unavailable`         | `state_unavailable`       | 데이터베이스를 사용할 수 없습니다. 변경 사항이 저장되었을 수도 있습니다.          |
