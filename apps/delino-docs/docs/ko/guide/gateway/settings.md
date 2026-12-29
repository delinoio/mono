# 설정 참조

서버는 시작할 때 환경 변수에서 설정을 읽습니다. 한 설치 환경의 모든 프로세스에서 같은 값을 사용하고, 값을 변경한 후에는 프로세스를 다시 시작하세요. 명령줄 도구의 환경 변수는 [명령어 참조](/ko/guide/gateway/cli)에 나와 있습니다.

별칭이나 예산 같은 워크스페이스 설정은 환경 변수가 아닙니다. [워크스페이스 구성](/ko/guide/gateway/configuration)을 참고하세요.

## 서버

| 변수                                           | 기본값                        | 설명                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| ---------------------------------------------- | ----------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`                                 | 필수                          | PostgreSQL 연결 URL입니다. 원격 서버라면 `sslmode=verify-full`을 추가하세요.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `MASTER_KEY`                                   | 필수                          | [설치 키](/ko/guide/gateway/installation#master-key)입니다. 32바이트의 무작위 데이터를 Base64로 인코딩한 값입니다.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `ADDR`                                         | `127.0.0.1:8080`              | 수신 대기 주소입니다. 컨테이너 이미지에서는 `:8080`으로 설정됩니다.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `TRUSTED_PROXY`                                | `false`                       | 비밀번호 관련 시도 횟수 제한에 마지막 `X-Forwarded-For` 헤더의 마지막 IP 주소를 사용합니다. [신뢰할 수 있는 프록시](/ko/guide/gateway/deployment#tls) 뒤에서만 `true`로 설정하세요.                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `PUBLIC_ORIGIN`                                | 없음                          | 클라이언트가 게이트웨이에 접속할 때 사용할 출처를 지정하는 선택 설정입니다. 예를 들어 `https://gateway.example.org`를 사용할 수 있습니다. 관리형 [동영상](/ko/guide/gateway/inference-api#operations) 응답의 `polling_url`, `urls`, `unsigned_urls` 링크는 이 출처로 시작합니다. 기본값은 미설정이며, 이 경우 링크는 `/api/v1/videos/<id>`처럼 루트 기준 상대 경로입니다. HTTPS를 사용하세요. HTTP는 `localhost` 또는 루프백 주소에서만 사용할 수 있습니다. 출처에는 사용자 정보, 경로, 쿼리, 프래그먼트를 포함할 수 없습니다. 유효하지 않은 값이면 서버가 시작되지 않습니다. 0.7.2보다 높은 버전이 필요합니다. |
| `REQUEST_TTL`                                  | `720h`                        | 요청 세부 정보와 실행 트레이스의 보존 기간입니다.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `USAGE_TTL`                                    | `8760h`                       | 사용량 기록, 명세서, 예산 알림의 보존 기간입니다.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `AUDIT_TTL`                                    | `8760h`                       | 감사 로그의 보존 기간입니다.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `IDEMPOTENCY_TTL`                              | `24h`                         | 요청이 끝난 후 [`Idempotency-Key`](/ko/guide/gateway/inference-api#idempotency)를 보존하는 기간입니다.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`                | 비활성화                      | [OpenID Connect 로그인](/ko/guide/gateway/access#oidc) 설정입니다. 두 변수를 모두 설정하세요. 발급자는 HTTPS를 사용해야 하며 서버 시작 시 접근할 수 있어야 합니다.                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `SECRET_STORES`                                | 없음                          | [시크릿 저장소](#secret-stores)의 JSON 배열입니다.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `WEBHOOKS`                                     | 없음                          | [웹훅 대상](#webhooks)의 JSON 배열입니다.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `STOP_ATTEMPTS`                                | `1`                           | [에이전트 실행](/ko/guide/gateway/agent-runs#stop)의 중지 알림 전송 시도 횟수입니다. 1~20으로 설정할 수 있습니다.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `OPENAI_BILLING`                               | 없음                          | [OpenAI 비용 가져오기](/ko/guide/gateway/usage#openai-billing)에 쓰는 JSON 배열입니다.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `MODELS_DEV_URL`                               | `https://models.dev/api.json` | 매일 갱신되는 [모델 카탈로그](/ko/guide/gateway/providers#models)의 출처입니다. 미러의 HTTPS URL을 설정하거나, 다운로드를 중지하려면 `off`를 설정하세요.                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `HYBRID`, `HYBRID_TOKEN`, `HYBRID_SIGNING_KEY` | 비활성화                      | [Gateway Cloud](/ko/guide/gateway/cloud#hybrid) 연결 설정입니다. 세 변수를 모두 설정하세요.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |

보존 기간은 `720h`와 같이 `h`, `m`, `s` 단위를 사용하는 Go 기간 형식으로 지정합니다. 일 단위는 사용할 수 없습니다. 게이트웨이는 진행 중인 요청과 정산되지 않은 요청을 지정된 기간보다 오래 보관합니다.

`bootstrap`은 `DATABASE_URL`과 `MASTER_KEY`만 사용합니다.

## 텔레메트리 {#telemetry}

| 변수                                 | 설명                                                |
| ------------------------------------ | --------------------------------------------------- |
| `OTEL_EXPORTER_OTLP_ENDPOINT`        | OTLP/HTTP 수집기의 기본 URL입니다.                  |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | 트레이스용 전체 URL입니다. 기본 URL보다 우선합니다. |

게이트웨이는 이 변수 중 하나가 설정된 경우에만 데이터를 내보내며, 내보내는 데이터는 트레이스뿐입니다. URL에는 사용자 이름, 쿼리, 프래그먼트를 포함할 수 없습니다. 메트릭은 [`/metrics`](/ko/guide/gateway/monitoring#metrics)에서 스크레이핑하세요.

## 시크릿 저장소 {#secret-stores}

`SECRET_STORES`는 게이트웨이가 읽거나 쓸 수 있는 시크릿을 등록합니다. 관리 API는 항목 이름만 허용하며 주소나 경로는 허용하지 않습니다.

```json
[
  {
    "Workspace": "<workspace-id>",
    "Ref": "team-inference",
    "Purpose": "provider",
    "Origin": "https://api.openai.com",
    "Backend": "vault",
    "Endpoint": "https://vault.example.org",
    "Mount": "kv",
    "Secret": "team/inference",
    "Field": "value",
    "TokenEnv": "VAULT_TOKEN_INFERENCE"
  }
]
```

| 필드        | 설명                                                                                                                                                                                          |
| ----------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Workspace` | 항목을 사용할 수 있는 워크스페이스의 ID입니다.                                                                                                                                                |
| `Ref`       | 항목 이름입니다. 워크스페이스 내에서 고유해야 합니다.                                                                                                                                         |
| `Purpose`   | `provider`: 게이트웨이가 [제공업체 키](/ko/guide/gateway/providers#secret-reference)를 읽습니다. `delivery`: 게이트웨이가 [교체된 가상 키](/ko/guide/gateway/virtual-keys#schedule)를 씁니다. |
| `Origin`    | `provider`에는 필수입니다. 키를 받을 수 있는 제공업체 출처이며, 예를 들면 `https://api.openai.com`입니다. [승인된 출처](#secret-origin)를 참고하세요.                                         |
| `Backend`   | `vault`, `infisical`, `aws`, `google` 또는 `azure`입니다.                                                                                                                                     |
| `Secret`    | 저장소에 있는 시크릿의 이름 또는 경로입니다.                                                                                                                                                  |
| `TokenEnv`  | 저장소의 토큰이 들어 있는 환경 변수의 이름입니다. `aws`에서만 선택 사항이며, 이 경우 토큰은 세션 토큰입니다.                                                                                  |

| 백엔드      | 추가 필드                                                                                                        |
| ----------- | ---------------------------------------------------------------------------------------------------------------- |
| `vault`     | `Endpoint`(HTTPS 출처), KV 버전 2 엔진의 `Mount`, `Field`입니다. 쓰기 작업은 해당 경로의 내용 전체를 덮어씁니다. |
| `infisical` | `Endpoint`(HTTPS 출처), `Project`, `Environment`, 선택 사항인 `Path`입니다. 경로는 `/`로 시작합니다.             |
| `aws`       | `Region`과 변수 이름인 `AccessKeyEnv`와 `SecretKeyEnv`입니다.                                                    |
| `google`    | `Project`입니다.                                                                                                 |
| `azure`     | `Vault`는 Key Vault의 이름입니다.                                                                                |

- 게이트웨이는 토큰을 그대로 사용하며 갱신하지 않습니다. 토큰의 유효 기간이 짧으면 다른 프로세스가 새 토큰을 제공하고 게이트웨이를 다시 시작해야 합니다.
- `provider`에는 읽기만 가능한 ID를 사용하고, `delivery`에는 쓰기만 가능한 별도의 ID를 사용하세요.
- 항목 하나라도 잘못되면 모든 항목을 사용할 수 없습니다. 서버는 정상적으로 시작되지만 참조를 사용할 때마다 실패합니다.

### 승인된 출처 {#secret-origin}

`provider` 항목은 해당 키를 받을 수 있는 제공업체 출처 하나를 지정합니다. `Origin`에는 제공업체 기본 URL의 스킴, 호스트, 포트(있는 경우)를 경로 없이 설정합니다. 기본 URL이 `https://api.openai.com/v1`이면 출처는 `https://api.openai.com`입니다. 포트는 기본 URL에 적혀 있을 때만 적습니다. 일반 HTTP는 `localhost` 또는 루프백 주소에만 사용할 수 있습니다.

참조는 해당 출처의 제공업체에만 사용할 수 있습니다. 게이트웨이는 키를 저장할 때 출처를 확인하고, 저장소를 읽기 전에 다시 확인합니다. `delivery` 항목은 `Origin`을 사용하지 않습니다.

`Origin`이 없는 릴리스에서 업그레이드하는 경우, 모든 `provider` 항목에 이 필드를 추가하고 게이트웨이를 다시 시작하세요. 그때까지 게이트웨이는 시크릿을 읽지 않습니다. 키를 다시 저장할 필요는 없습니다.

## 웹훅 대상 {#webhooks}

`WEBHOOKS`는 [알림](/ko/guide/gateway/monitoring#alerts)과 [에이전트 실행](/ko/guide/gateway/agent-runs) 중지 알림의 전송 대상을 등록합니다.

```json
[
  {
    "Workspace": "<workspace-id>",
    "Name": "ops",
    "URL": "https://hooks.example.org/gateway",
    "Secret": "<at-least-32-characters>"
  }
]
```

- `URL`은 HTTPS를 사용해야 합니다. `Name`은 워크스페이스 내에서 고유해야 합니다.
- `Secret`은 이벤트 서명에 사용됩니다. 길이는 32바이트 이상이어야 합니다. `openssl rand -hex 32`로 생성하세요.
- 이 변수에는 시크릿이 포함되므로 시크릿 관리자에서 전달하세요.

값이 잘못되어도 서버는 중지되지 않습니다. 그 대상을 사용하는 알림 규칙을 저장할 때 오류가 표시됩니다.

## 잘못된 설정

설정이 잘못되면 `serve`는 `gateway failed. Check the installation settings, database and listener` 메시지를 표시하고 종료됩니다. 이 메시지에는 어떤 설정이 잘못되었는지 표시되지 않습니다. 잘못된 설정을 찾는 방법은 [문제 해결](/ko/guide/gateway/troubleshooting#start)을 참고하세요.
