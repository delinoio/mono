# 문제 해결

표시된 메시지, 상태 또는 코드를 찾아보세요. 각 항목에서 원인과 해결 방법을 설명합니다.

요청이 거부된 이유는 대부분 다음 두 가지 도구로 확인할 수 있습니다.

- 응답의 `X-Delino-Gateway-Code` 헤더에 오류 이름이 표시됩니다. 전체 코드 목록은 [추론 API](/ko/guide/gateway/inference-api#errors)에서 확인할 수 있습니다.
- [시뮬레이션](/ko/guide/gateway/routing#simulate)을 실행하면 각 라우트가 거부된 이유를 확인할 수 있습니다.

## 게이트웨이가 시작되지 않음 {#start}

`serve`는 어떤 문제가 발생하든 `gateway failed. Check the installation settings, database and listener`라는 메시지를 출력합니다. 다음 순서로 원인을 확인하세요.

1. **데이터베이스:** 같은 호스트나 컨테이너에서 `psql "$DATABASE_URL"`로 연결하세요. 역할에 테이블을 만들 권한이 있어야 합니다. 컨테이너에서 `127.0.0.1`은 호스트를 가리키지 않습니다.
2. **설치 키:** 다음 명령의 출력이 `32`여야 합니다.

   ```sh
   printf '%s' "$MASTER_KEY" | openssl base64 -d -A | wc -c
   ```

   데이터베이스 내용을 만들 때 사용한 키와도 같아야 합니다. 다른 키를 사용하면 같은 메시지가 표시됩니다.

3. **수신 대기 주소:** 다른 프로세스가 `ADDR`에 지정된 포트를 사용 중일 수 있습니다.
4. **보관 기간:** `REQUEST_TTL`, `USAGE_TTL`, `AUDIT_TTL`, `IDEMPOTENCY_TTL`은 양수여야 하며 단위는 `h`, `m` 또는 `s`여야 합니다. `30d`는 유효하지 않습니다.
5. **선택 설정:** `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `HYBRID`, `PUBLIC_ORIGIN`, `OPENAI_BILLING`, `STOP_ATTEMPTS`, `TRUSTED_PROXY`, `MODELS_DEV_URL`과 OTLP 엔드포인트를 제거한 다음 하나씩 다시 추가하세요. 게이트웨이가 시작될 때 OIDC 발급자가 응답해야 합니다.

| 메시지                                                                                                   | 원인 및 해결 방법                                                                                                       |
| -------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `incompatible installation state. Use a new database for Delino Gateway`                                 | 이전에 쓰던 다른 제품의 데이터베이스입니다. 빈 데이터베이스를 사용하세요.                                               |
| `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login` | 설정이 잘못되었거나, 비밀번호가 12바이트 미만이거나, 이메일 주소가 유효하지 않거나, 소유자가 이미 존재합니다.           |
| `This Gateway build includes the API and CLI only.`                                                      | 콘솔 없이 빌드된 실행 파일입니다. 릴리스를 사용하거나 [콘솔을 포함해 빌드하세요](/ko/guide/gateway/installation#build). |

게이트웨이가 데이터베이스를 읽을 수 없으면 `GET /readyz`가 503을 반환합니다. [Hybrid](/ko/guide/gateway/cloud#hybrid)를 사용하면 유효한 정책이 없을 때도 503을 반환합니다.

## CLI 오류

| 메시지                                                                        | 원인 및 해결 방법                                                                                                                                                                                                                                                                                                     |
| ----------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `gateway connection failed. Check the URL and action outcome before retrying` | 주소가 잘못되었거나, 서버가 실행 중이 아니거나, 호출에 2분 넘게 걸렸습니다. 변경 작업을 다시 시도하기 전에 변경 사항이 저장되었는지 확인하세요.                                                                                                                                                                       |
| `use HTTPS or a local HTTP URL with a loopback IP address`                    | `http://localhost:8080` 대신 `http://127.0.0.1:8080`을 사용하세요. 다른 호스트에는 HTTPS를 사용하세요.                                                                                                                                                                                                                |
| `pipe a password or set DELINO_GATEWAY_PASSWORD to avoid terminal echo`       | 이 명령은 비밀번호 입력을 요청하지 않습니다. [파이프로 전달하세요](/ko/guide/gateway/cli#session).                                                                                                                                                                                                                    |
| `sign in again or check the service account token`                            | 12시간이 지나 세션이 만료되었거나, `DELINO_GATEWAY_TOKEN`이 비어 있거나, 토큰이 폐기되었습니다.                                                                                                                                                                                                                       |
| `access denied. Check the workspace and role grants`                          | 내 [역할](/ko/guide/gateway/access#roles)이 이 작업을 허용하지 않거나 `DELINO_GATEWAY_WORKSPACE`가 누락되었거나 잘못되었습니다. Hybrid가 활성화된 동안에는 로컬에서 정책을 변경하는 작업도 거부됩니다.                                                                                                                |
| `check the action name and input fields`                                      | 작업이 존재하지 않거나, 필드 이름이나 값이 잘못되었거나, JSON이 존재하지 않는 객체를 참조합니다. 필드 이름은 대문자로 시작합니다. 같은 줄의 `message`, `field`, `hint`가 문제를 설명합니다. `field`는 `/Routes/0/Provider`와 같은 입력 내 경로입니다. `delino-gateway actions <action>`은 허용되는 필드를 표시합니다. |
| `refresh the current state before submitting changes`                         | 객체가 이미 존재하거나 미리보기 이후 구성이 변경되었습니다. 현재 상태를 조회한 다음 다시 시도하세요.                                                                                                                                                                                                                  |
| `input must be one JSON object`                                               | 입력이 비어 있거나 JSON이 아니거나 목록 형식입니다.                                                                                                                                                                                                                                                                   |

0.4.0보다 높은 버전에서는 입력을 수정해 해결할 수 있으면 `invalid_argument` 오류가 필드와 문제를 알려 줍니다. 자주 발생하는 원인은 다음과 같습니다.

- `provider.set`: 기본 URL이 로컬이 아닌 호스트에 HTTP를 사용하거나 쿼리를 포함합니다. 또는 제공업체에 키가 있는 상태에서 기본 URL을 변경했습니다.
- `provider.delete`: 라우트나 제공업체 키가 아직 해당 제공업체를 사용하고 있습니다.
- `alias.set`: 제공업체가 존재하지 않거나, 제공업체에 키가 필요하지만 라우트에 키가 없거나, 제공업체 키가 다른 제공업체에 속하거나, 별칭에 모의 라우트와 실제 라우트가 섞여 있습니다. 제공업체, 키, 모델, 버전이 모두 같은 두 라우트도 허용되지 않습니다.
- `policy.set`: 예산 기간에 `TimeZone`이 없거나 `Reset`이 `HH:MM` 형식이 아닙니다. 또는 `Priorities`에 대기열에서 정의하지 않은 클래스가 포함되어 있습니다.
- `monitor.configure`: 대상이 이 워크스페이스의 `WEBHOOKS`에 없습니다.
- `config.preview`: 문서에 `api_key`처럼 이름이 시크릿을 뜻하는 필드나 알 수 없는 필드가 포함되어 있습니다.

## 애플리케이션에서 오류 발생

### 400 `invalid_request`

게이트웨이는 각 API에 정의된 필드만 허용하고 나머지는 거부합니다. 네이티브 API에 없는 필드와 쿼리 매개변수를 제거하세요. 기본 별칭이 없는 워크스페이스에서 `model` 없이 요청을 보내는 것이 흔한 원인입니다. 0.3.0 이하 버전에서는 [Anthropic SDK](/ko/guide/gateway/applications)의 `client.beta` 메서드를 사용하는 것도 원인이 됩니다.

### 401 `authentication`

- 가상 키가 잘못되었거나 만료 또는 폐기되었습니다. 발급된 토큰은 `dgv_` 또는 `dge_`로 시작합니다.
- 애플리케이션이 `Authorization`과 `X-Api-Key` 등에 서로 다른 자격 증명 두 개를 전송합니다.
- 실행의 임시 키를 사용하려면 `X-Delino-Gateway-Run` 헤더가 필요합니다. 중지된 실행은 요청을 받지 않습니다.
- 관리 토큰(`dgs_` 또는 `dgsa_`)은 추론에 사용할 수 없습니다.

### 401 또는 403 `upstream_failure`

제공업체가 제공업체 키 또는 요청을 거부했고 다른 라우트에서도 요청을 처리할 수 없었습니다. 제공업체에서 키를 확인하고 [새 시크릿을 저장하세요](/ko/guide/gateway/providers#rotate). `credential.list`에서 키의 [차단 여부](/ko/guide/gateway/routing#blocked-keys)를 확인할 수 있습니다.

### `credential_exhausted`

제공업체 계정에 잔액이나 할당량이 남아 있지 않거나 구독이 없습니다. 게이트웨이의 예산과는 관련이 없습니다. 제공업체에서 계정 문제를 해결한 다음 같은 이름으로 제공업체 키를 다시 저장하세요. 그러면 게이트웨이가 바로 사용합니다.

### 402 `budget_exhausted`

예산을 소진했거나 누적 한도에 도달했습니다. 이 키로 `policy.get`을 실행하고 **상태**에서 **예산 알림**을 확인하세요. 결과가 불확실한 요청은 예산의 일부를 계속 점유하므로 [정산하세요](/ko/guide/gateway/usage#settle). 한도를 높이거나 다음 기간까지 기다리세요.

### 403 `permission_denied`

- 가상 키 소유자에게 더 이상 워크스페이스의 `use` 권한이 없습니다.
- 콘텐츠 또는 도구 규칙이 요청을 차단했습니다. 요청의 `Events`에 해당 규칙이 표시됩니다.
- 고객 헤더에 필요한 `TrustedCustomer`가 키 정책에 없거나, 키 정책이 우선순위 클래스를 허용하지 않습니다.
- Hybrid를 사용하고 있고 정책이 만료되었습니다.

### 422 `no_eligible_route` {#denied}

별칭이 존재하지 않거나 요청을 처리할 수 있는 라우트가 없습니다. 요청을 시뮬레이션하고 `Denied`에서 거부 사유를 확인하세요.

| 사유                                              | 해결 방법                                                                                                                                                                                                                   |
| ------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Denied`에 항목이 없음                            | 별칭 이름이 잘못되었습니다.                                                                                                                                                                                                 |
| `unsupported:/v1/...`                             | 제공업체의 `Operations`에 해당 경로를 추가하세요.                                                                                                                                                                           |
| `unsupported:streaming`, `unsupported:tools` 등   | 모델이 해당 기능을 지원한다면 라우트의 `Features`에 추가하세요.                                                                                                                                                             |
| `context_limit`                                   | 라우트의 `Context`를 설정하세요. 이미 설정되어 있다면 입력과 최대 출력의 합이 너무 큽니다.                                                                                                                                  |
| `model_denied`, `provider_denied`                 | 정책 또는 가상 키가 해당 라우트를 허용하지 않습니다. `Models`에는 별칭이 아닌 제공업체의 모델 ID가 포함되어야 합니다.                                                                                                       |
| `region_denied`, `retention_denied`, `local_only` | 접근 규칙이 `Region`, `RetentionDays` 또는 제공업체와 맞지 않습니다.                                                                                                                                                        |
| `ip_denied`                                       | 클라이언트 주소가 `CIDRs`에 없습니다. 프록시 뒤에서는 이 주소가 프록시의 주소입니다.                                                                                                                                        |
| `credential_grant_denied`                         | 제공업체 키가 다른 사용자, 가상 키, 모델로 제한되어 있습니다.                                                                                                                                                               |
| `credential_unavailable`                          | 제공업체 키가 없거나 지난 30초 안에 시크릿 저장소가 응답하지 않았습니다.                                                                                                                                                    |
| `pool_owner_denied`, `account_owner_denied`       | 가상 키의 소유자가 [풀이나 계정](/ko/guide/gateway/account-pools#rules)의 소유자와 다릅니다.                                                                                                                                |
| `key_holder_denied`                               | 다른 사람이 가상 키를 발급, 교체 또는 파생했거나 이전 버전에서 발급한 키입니다. 직접 [키를 교체](/ko/guide/gateway/virtual-keys#rotate)하세요.                                                                              |
| `account_owner_unavailable`                       | 소유자에게 워크스페이스의 `use` 권한이 없거나 소유자가 비밀번호를 복구했습니다. 복구한 후에는 [계정을 다시 확인](/ko/guide/gateway/account-pools#manage)하세요.                                                             |
| `model_not_offered`                               | 계정의 제공업체 목록에 이 모델이 없습니다. `model.list`를 확인하거나 [풀](/ko/guide/gateway/account-pools#pool)의 `Models`에 이름을 추가하세요.                                                                             |
| `pool_without_accounts`                           | 풀이 비어 있습니다. [계정을 연결](/ko/guide/gateway/account-pools#connect)하세요.                                                                                                                                           |
| `key_unavailable`                                 | 제공업체 키가 [차단되었습니다](/ko/guide/gateway/routing#blocked-keys). `credential.list`의 `Block`에 차단 원인과 종료 시점이 표시됩니다.                                                                                   |
| `quota_exhausted`                                 | 제공업체가 할당량이 소진되었다고 보고했습니다. **제공업체 키**에 표시된 초기화 시점까지 기다리세요.                                                                                                                         |
| `provider_unhealthy`                              | 모델에서 여러 차례 연속으로 오류가 발생했습니다. 게이트웨이는 대기 시간이 지나면 다시 시도하며, [상태 프로브](/ko/guide/gateway/routing#health)가 성공하면 더 빨리 복구됩니다. 0.7.1 이하 버전에서는 프로브로만 복구됩니다. |
| `stale_model`                                     | 마지막 모델 목록 동기화에 실패했거나 해당 모델이 더 이상 목록에 없습니다. 다시 [동기화하세요](/ko/guide/gateway/providers#models).                                                                                          |
| `retired_model`                                   | 지원 종료일이 지났습니다. 다른 모델을 연결하세요.                                                                                                                                                                           |

시뮬레이션에서 라우트를 찾았지만 `Denial`에 `budget exhausted` 또는 `rate limit reached` 같은 문구가 표시된다면 한도 때문에 요청이 거부된 것입니다.

### 429

`rate_limit`은 게이트웨이의 `RPM` 또는 `TPM` 한도나 제공업체 때문에 발생합니다. 제공업체에서 발생했다면 요청 로그에 상태가 429인 시도가 표시됩니다. 모든 라우트가 제공업체 한도나 [비정상 모델](/ko/guide/gateway/routing#health) 때문에 대기하는 동안에도 게이트웨이는 이 코드로 응답합니다. `Retry-After`에 지정된 시간만큼 기다리세요. `capacity`라면 `Concurrency`를 높이거나 [대기열](/ko/guide/gateway/policies#queue)을 켜세요. `queue_full`과 `queue_expired`라면 동시 실행 수나 대기열 한도를 높이세요.

### 502 `uncertain`과 504 `timeout`

제공업체가 이미 작업을 처리했을 수 있습니다. 요청을 다시 보내기 전에 제공업체의 사용량을 확인하고 [요청을 정산하세요](/ko/guide/gateway/usage#settle).

긴 응답이 항상 120초 후에 종료된다면 [워크스페이스](/ko/guide/gateway/configuration#settings)와 별칭의 각 라우트에서 `TimeoutSeconds`를 모두 늘리세요.

### 503 `price_unknown`

라우트에 입력 또는 출력 가격이 설정되어 있지 않거나 요청에 비용을 추정할 수 없는 파일이 포함되어 있습니다. 라우트나 모델 카탈로그에서 가격을 설정하세요. 무료 모델이라면 [가격이 0인 경우](/ko/guide/gateway/providers#zero-prices)를 참고하세요.

### 503 `verification_failed`

게이트웨이가 데이터베이스를 사용할 수 없거나 종료 중입니다. `GET /readyz`를 확인하세요.

## 콘솔

| 문제                                                           | 원인 및 해결 방법                                                                                                                                                                                   |
| -------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 새로고침하면 로그인 페이지가 다시 열림                         | 세션이 만료되었거나 브라우저가 쿠키 또는 탭 저장소를 차단합니다. 브라우저 탭마다 세션이 별도로 유지됩니다. 초대, 비밀번호 재설정 또는 OIDC 로그인 후에는 새로고침하면 항상 그 탭의 세션이 끝납니다. |
| **선택한 워크스페이스가 없습니다.**                            | 워크스페이스가 포함된 역할이 없습니다. 관리자에게 역할을 요청하세요.                                                                                                                                |
| **오래된 데이터입니다. 새로고침해 변경 사항을 확인해 주세요.** | 페이지를 불러온 지 1분이 넘었습니다. **새로고침**을 선택하세요.                                                                                                                                     |
| 다른 사람에게는 표시되는 버튼이 보이지 않음                    | 내 역할에 권한이 없습니다.                                                                                                                                                                          |
| 테스트 후 **사용량**이 비어 있음                               | 모의 요청은 사용량에 기록되지 않습니다. **요청**에서 확인하세요.                                                                                                                                    |
| **이미 있는 제공업체입니다. 새 이름을 선택해 주세요.**         | 콘솔에서는 기존 제공업체를 덮어쓰지 않습니다. CLI에서 [`provider.set`](/ko/guide/gateway/providers)을 사용하세요.                                                                                   |

## 알림이 도착하지 않음

1. **상태**를 열고 **알림 규칙 및 Webhook**으로 이동하세요. 보류된 전송은 시도 횟수를 모두 쓴 것입니다. 수신 측 문제를 해결한 다음 이벤트 전송을 다시 시도하세요.
2. 전송 내역이 없다면 조건이 발생하지 않았거나, 조건이 발생한 뒤에 규칙이 시작된 것입니다. 예산 규칙은 예산 기간마다 이벤트를 한 번 전송합니다.
3. 모든 프로세스에서 `WEBHOOKS`가 동일한지 확인하세요.
4. 수신 측은 10초 이내에 200~299 범위의 상태 코드로 응답해야 합니다.

## 본인 계정과 AI 에이전트 {#accounts}

| 문제                                                      | 원인 및 해결 방법                                                                                                                                                                                             |
| --------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `account connect` 후 `Result: unverified` 표시            | 키는 저장되었지만 제공업체가 키를 수락하는지는 아직 확인되지 않았습니다. 나중에 `delino-gateway account status`를 확인하거나, `--test`를 추가해 실제 요청을 하나 보내세요. 이 요청에는 비용이 들 수 있습니다. |
| `Result: rejected` 또는 `reconnect_needed` 상태           | 제공업체가 키를 거부했거나 키가 만료되었습니다. 새 키를 만들고 `delino-gateway account reconnect <name>`을 사용하세요.                                                                                        |
| 명령어가 본인 계정 확인을 요구하고 아무것도 저장하지 않음 | 제공업체의 약관을 읽으세요. 본인 소유의 계정이고 약관에 부합하면 `--own-account`를 추가하세요.                                                                                                                |
| 로컬 페이지가 열리지 않음                                 | 이 페이지는 명령어를 실행하는 컴퓨터에서만 10분 동안 열 수 있습니다. 원격 컴퓨터에서는 터미널이나 `--stdin`을 사용하세요.                                                                                     |
| 본인 계정에 금액이나 사용 비율이 표시되지 않음            | 모델에 가격이 없거나 플랜에 요금과 `LimitUSD`가 없습니다. [플랜 정보를 입력](/ko/guide/gateway/account-pools#plan)하세요.                                                                                     |
| 에이전트에 게이트웨이의 도구가 표시되지 않음              | `delino mcp install`을 실행한 후 클라이언트를 다시 시작하세요. `delino-gateway whoami`로 로그인 정보를 확인하세요. 서버는 저장된 로그인 정보를 사용하며, 환경 변수는 클라이언트가 전달하는 경우에만 받습니다. |
| `this action needs a server with --allow <level>`         | MCP 서버의 [수준](/ko/guide/gateway/ai-agents#levels)이 너무 낮습니다. 변경에 동의하면 이 수준으로 `delino mcp install`을 다시 실행하세요.                                                                    |

## 도움 받기

[GitHub 이슈를 등록하세요](https://github.com/delinoio/mono/issues/new). 버전, 요청 ID, 예상 결과, 실제 결과, 가상 데이터를 사용한 간단한 예시를 포함하세요. 토큰, 프롬프트, 제공업체 키, 전체 구성은 포함하지 마세요.
