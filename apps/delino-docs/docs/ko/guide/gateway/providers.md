# 공급자 및 키

공급자는 업스트림 API 엔드포인트입니다. 공급자 키는 해당 공급자 계정의 인증 정보입니다. 애플리케이션에는 공급자 키가 절대 전달되지 않습니다.

공급자와 공급자 키를 변경하려면 워크스페이스에서 `manage_keys` 권한이 필요합니다. [소유자 및 관리자 역할](/ko/guide/gateway/access#roles)에 이 권한이 있습니다.

**경고:** 실제 공급자를 호출하면 해당 공급자에서 요금이 부과될 수 있습니다. 애플리케이션의 요청을 해당 공급자로 라우팅하기 전에 [한도](/ko/guide/gateway/policies)를 설정하세요.

## 콘솔에서 공급자 추가

1. **공급자**를 열고 **프리셋 카탈로그** 탭을 선택합니다.
2. 공급자를 검색합니다. 설정 기본값이 있는 공급자에는 기본 URL과 **프리셋 사용**이 표시됩니다. 그 외의 항목에서는 **수동 설정**을 선택합니다.
3. 값을 확인하고 필요한 경우 변경합니다.

   | 필드                             | 의미                                                                                                              |
   | -------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
   | **이름**                         | 경로에서 사용하는 이름입니다. `/`를 포함할 수 없습니다.                                                           |
   | **기본 URL**                     | 작업 경로를 제외한 API 원본 주소입니다. 예: `https://api.openai.com`.                                             |
   | **자체 호스팅 공급자**           | 공급자를 로컬로 표시합니다. [로컬 전용 별칭](/ko/guide/gateway/routing#local-only)과 정책만 이 표시를 사용합니다. |
   | **공급자 키 필수**               | 공급자 키가 없는 경로를 거부합니다.                                                                               |
   | **허용할 API 경로(쉼표로 구분)** | 게이트웨이가 이 공급자에 요청할 수 있는 작업입니다.                                                               |

4. **공급자 추가**를 선택합니다.

프리셋은 권장 값의 모음일 뿐입니다. 계정에서 해당 API를 사용할 수 있음을 보장하지 않습니다. 가격은 [모델 카탈로그](#models)에서 제공합니다.

`subscription` 종류의 프리셋은 고정 요금 플랜에 사용합니다. 이러한 플랜은 먼저 공급자의 규칙을 읽은 다음 [본인 계정 풀](/ko/guide/gateway/account-pools)의 안내에 따라 연결하세요. 이 프리셋을 사용하려면 0.3.0보다 높은 버전이 필요합니다.

콘솔에서는 새 이름으로만 공급자를 추가할 수 있습니다. 이미 존재하는 이름이면 `That provider already exists. Choose a new name.`이 표시됩니다. 공급자를 변경하려면 CLI를 사용하세요.

## CLI로 공급자 추가

1. 설정 기본값을 찾습니다.

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, Kind, BaseURL, RequiresKey, Operations, Auth, SessionHeader, ForwardUserAgent, KeyURL}'
   ```

   `Auth`, `SessionHeader` 또는 `ForwardUserAgent`에 값이 있으면 함께 복사하세요. `KeyURL`은 키를 만드는 페이지입니다.

2. 공급자를 등록합니다.

   ```bash
   printf '%s\n' '{
     "Name": "openai",
     "BaseURL": "https://api.openai.com",
     "RequiresKey": true,
     "Operations": ["/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/models"],
     "CreateOnly": true
   }' | delino-gateway rpc provider.set --input -
   ```

`provider.set`은 공급자 설정 전체를 대체합니다. `"CreateOnly": true`를 지정하면 이미 존재하는 이름을 거부합니다. 공급자를 변경할 때는 `CreateOnly`를 생략하고 모든 필드를 다시 보내세요. 공급자에 공급자 키가 있는 동안에는 `BaseURL`을 변경할 수 없습니다. 먼저 키를 취소하거나 새 이름으로 공급자를 추가하세요.

### 공급자 필드 {#fields}

| 필드               | 기본값              | 의미                                                                                                                               |
| ------------------ | ------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| `Name`             | 필수                | `/`를 포함하지 않는 최대 512바이트의 이름입니다.                                                                                   |
| `BaseURL`          | 필수                | 경로 접두사를 선택적으로 포함할 수 있는 HTTPS 원본 주소입니다. 사용자 이름, 쿼리 또는 프래그먼트를 포함할 수 없습니다.             |
| `RequiresKey`      | `false`             | 공급자 키가 없는 경로를 거부합니다.                                                                                                |
| `Operations`       | 채팅 완성만 허용    | 허용할 [작업 경로](/ko/guide/gateway/inference-api#operations)입니다. 이 필드를 생략하면 `/v1/chat/completions`만 작동합니다.      |
| `Local`            | `false`             | 요청이 자체 시스템을 벗어나지 않습니다. 공급자가 요청을 처리하는 위치를 확인한 후에만 설정하세요.                                  |
| `Limits`           | 없음                | 워크스페이스에서 이 공급자로 보내는 모든 요청에 적용되는 [한도](/ko/guide/gateway/policies#limits)입니다.                          |
| `Auth`             | 네이티브 API의 헤더 | `bearer`로 설정하면 모든 작업에서 키를 베어러 토큰으로 전송합니다.                                                                 |
| `SessionHeader`    | 없음                | `x-opencode-session`으로 설정하면 [세션](/ko/guide/gateway/routing#sessions)의 가명 식별자를 전송합니다. OpenCode Go에 필요합니다. |
| `ForwardUserAgent` | `false`             | 클라이언트의 `User-Agent`를 공급자에게 전송합니다.                                                                                 |
| `Mock`             | `false`             | [모의 공급자](#mock)를 만듭니다. `BaseURL`과 키가 없습니다.                                                                        |
| `Steps`            | 없음                | 모의 공급자에 미리 정의한 응답입니다.                                                                                              |

일반 HTTP는 게이트웨이 호스트에서 실행되는 Ollama, LM Studio, vLLM 등과 같이 `localhost` 또는 루프백 IP 주소를 사용하는 경우에만 작동합니다. 컨테이너에서 루프백 주소는 컨테이너 자체를 가리킵니다.

Gemini 작업은 `{model}`을 문자 그대로 사용하여 작성하세요. 예: `/v1beta/models/{model}:generateContent`.

게이트웨이는 각 네이티브 API의 헤더에 공급자 키를 넣어 전송합니다. `/v1/messages`에는 `X-Api-Key`를, Gemini 경로에는 `X-Goog-Api-Key`를, 그 외 모든 경로에는 `Authorization: Bearer`를 사용합니다. `"Auth": "bearer"`를 설정하면 모든 경로에 `Authorization: Bearer`를 사용합니다. 서명된 요청과 같은 다른 인증 방식은 지원하지 않습니다.

## 공급자 키 추가 {#keys}

콘솔에서 **공급자 키**를 열고 **+ 공급자 키 저장**을 선택합니다. 공급자 이름, 키 이름, 보안 비밀을 입력하고 **공급자 키 저장**을 선택합니다.

CLI에서는 표준 입력을 통해 보안 비밀을 전달합니다.

```bash
read -rs -p 'Provider key: ' secret
printf '%s' "$secret" |
  jq -Rs '{Name: "service", Provider: "openai", Secret: .}' |
  delino-gateway rpc credential.set --input -
unset secret
```

게이트웨이는 설치 키로 보안 비밀을 암호화합니다. 이후에는 어떤 명령이나 페이지에서도 보안 비밀을 다시 볼 수 없습니다.

### 공급자 키 사용 제한 {#restrict}

| 필드         | 의미                                                                                                                                                                 |
| ------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Account`    | 업스트림 계정의 이름입니다. 사용량을 집계할 때 `Account`가 같은 키는 하나의 계정으로 계산됩니다. 나중에 변경할 수 없습니다.                                          |
| `QuotaGroup` | 하나의 업스트림 할당량을 공유하는 키 그룹의 이름입니다.                                                                                                              |
| `Users`      | 가상 키를 통해 이 키를 사용할 수 있는 사용자 및 서비스 계정의 ID입니다.                                                                                              |
| `Keys`       | 이 키를 사용할 수 있는 가상 키의 ID입니다.                                                                                                                           |
| `Models`     | 이 키로 호출할 수 있는 업스트림 모델입니다.                                                                                                                          |
| `Limits`     | 이 키에 적용되는 [한도](/ko/guide/gateway/policies#limits)입니다.                                                                                                    |
| `OwnAccount` | `true`는 이 계정이 본인의 것임을 확인합니다. 그러면 본인의 가상 키만 이 키를 사용할 수 있습니다. [본인 계정 풀](/ko/guide/gateway/account-pools#rules)을 참조하세요. |
| `Endpoints`  | 이 키를 허용하는 같은 호스트의 다른 공급자입니다. 예를 들어 다른 API 형식에 사용합니다. 할당량 하나를 공유합니다.                                                    |

목록을 생략하면 해당 제한이 적용되지 않습니다. 빈 목록은 아무것도 허용하지 않습니다.

### 보안 비밀 저장소 사용 {#secret-reference}

게이트웨이는 Vault, Infisical, AWS Secrets Manager, Google Secret Manager 또는 Azure Key Vault에서 공급자 키를 읽을 수 있습니다. 운영자가 [`SECRET_STORES` 설정](/ko/guide/gateway/settings#secret-stores)에 보안 비밀을 등록합니다. 그런 다음 보안 비밀 대신 참조 이름을 보냅니다.

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

게이트웨이는 요청마다 저장소에서 값을 읽습니다. 저장소가 응답하지 않으면 게이트웨이는 이전 값을 사용하지 않습니다. 30초 동안 이 키를 사용하는 경로를 건너뛰고, 별칭에 다른 경로가 있으면 해당 경로를 시도합니다.

### 공급자 키 교체 {#rotate}

1. 공급자에서 새 키를 만듭니다.
2. 동일한 이름과 동일한 공급자로 저장합니다. 콘솔에서는 해당 키의 행에서 **교체**를 선택합니다. 기존 제한은 유지되며 새 요청에는 새 보안 비밀이 즉시 사용됩니다.
3. 공급자에서 이전 키를 취소합니다.

### 공급자 키 취소 {#revoke}

콘솔에서 **취소**를 선택합니다. CLI에서는 다음 명령을 사용합니다.

```bash
printf '%s\n' '{"Name":"service"}' |
  delino-gateway rpc credential.revoke --input -
```

**경고:** 이 명령은 해당 키를 사용하는 모든 경로도 삭제합니다. 다른 경로가 없는 별칭은 삭제됩니다. 나중에 같은 이름으로 키를 저장하더라도 경로를 다시 연결해야 합니다.

## 모델 카탈로그 및 가격 {#models}

워크스페이스의 카탈로그에는 모델의 컨텍스트 크기, 가격, 기능 및 지원 종료일이 저장됩니다. 게이트웨이는 이러한 값이 지정되지 않은 경로에 카탈로그의 값을 사용합니다.

게이트웨이는 각 값에 대해 다음 출처 중 값이 있는 첫 번째 출처를 사용합니다.

1. **직접 설정한 값:** 콘솔이나 `model.set`으로 설정한 값입니다.
2. **공급자:** 게이트웨이는 하루에 한 번, 그리고 새 공급자 키를 저장한 직후에 공급자의 모델 목록을 읽습니다. 공급자의 `Operations`에 `/v1/models`가 있어야 합니다.
3. **models.dev:** [models.dev](https://models.dev)의 공개 카탈로그에는 가격, 컨텍스트 크기, 기능이 있습니다. 게이트웨이는 기본 URL이 프리셋과 같은 공급자에 이 카탈로그를 사용합니다.

게이트웨이는 models.dev의 카탈로그를 하루에 최대 한 번 다운로드합니다. 이 요청에는 설치 인스턴스에 관한 데이터가 포함되지 않습니다. 인터넷에 연결되어 있지 않으면 릴리스에 포함된 사본을 사용합니다. [`MODELS_DEV_URL` 설정](/ko/guide/gateway/settings)으로 미러를 선택하거나 다운로드를 중지할 수 있습니다. 매일 업데이트하려면 0.3.0보다 높은 버전이 필요합니다.

공급자의 모델 목록을 즉시 읽으려면 **모델**을 열고 **모델 동기화**를 선택하거나 CLI를 사용하세요.

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- 동기화 시 Bearer 토큰으로 `<BaseURL>/v1/models`를 읽으며, OpenAI 형식의 목록이 필요합니다. Anthropic 및 Gemini의 네이티브 모델 목록과는 호환되지 않습니다.
- 대부분의 공급자는 모델 ID만 반환합니다. OpenRouter는 가격, 컨텍스트 크기 및 기능도 반환합니다. models.dev에 있는 공급자의 경우 게이트웨이가 이러한 값을 추가합니다. 다른 공급자의 경우 이러한 값을 모델이나 경로에 추가하세요.
- 직접 시작한 동기화에 실패하면 게이트웨이는 해당 공급자의 모든 모델을 최신 상태가 아닌 것으로 표시하고 `stale_model` 사유로 해당 모델을 사용하는 경로를 거부합니다. 문제를 해결한 후 다시 동기화하세요. 카탈로그에 없는 모델은 영향을 받지 않습니다. 매일 실행되는 동기화가 실패하면 마지막 목록을 계속 사용합니다.
- 매일 실행되는 동기화는 `Users` 또는 `Keys` 제한이 있는 공유 공급자 키를 사용하지 않습니다. 공급자에 이러한 키만 있으면 동기화를 직접 시작하세요.

값을 추가하거나 수정하려면 **+ 모델 업데이트**를 선택하거나 CLI를 사용하세요. 가격은 토큰당 USD 단위의 십진수 문자열로 나타냅니다. 예를 들어 토큰 100만 개당 2.50 USD는 `0.0000025`입니다.

```bash
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "InputUSD": "<usd-per-input-token>",
  "OutputUSD": "<usd-per-output-token>",
  "Context": 128000,
  "Features": ["streaming", "tools", "structured_outputs"]
}' | delino-gateway rpc model.set --input -
```

`CachedUSD`, `CacheWriteUSD` 및 [`Tiers`](/ko/guide/gateway/routing#price-tiers)도 설정할 수 있습니다. `InputUSD`를 설정하면 다른 출처의 캐시 가격이 적용되지 않으므로 캐시 가격도 함께 설정하세요. 이후 동기화에서 다른 값이 반환되더라도 직접 설정한 값은 유지됩니다. 다음 출처의 값으로 되돌리려면 `Clear`에 해당 필드 이름을 지정하세요.

```bash
printf '%s\n' '{"Provider":"openai","ID":"<upstream-model>","Clear":["InputUSD"]}' |
  delino-gateway rpc model.set --input -
```

`model.list`는 각 값의 출처를 `Fields`에 표시하고, 현재 사용하지 않는 값을 `Hidden`에 표시합니다. 이 동작을 사용하려면 0.3.0보다 최신 버전이 필요합니다.

### 큰 가격 변경 검토 {#price-review}

동기화하면 모델의 첫 가격과 작은 가격 변경은 즉시 적용됩니다. 가격이 0이 되거나, 4배를 넘게 오르거나, 4분의 1 미만으로 떨어지는 변경은 사용자의 결정을 기다립니다. 그때까지는 현재 가격이 유지됩니다.

콘솔에서는 **모델**을 여세요. 대기 중인 변경이 있으면 **Price changes to review** 표에 토큰 100만 개당 현재 가격과 새 가격이 표시됩니다. 새 가격을 공급자의 가격 페이지와 비교한 다음 **Accept** 또는 **Keep current**를 선택하세요.

CLI에서:

```bash
delino-gateway rpc model.review --json |
  jq '.[] | {Provider, Model, Current, Proposed, Source, Proposal}'
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "Proposal": "<proposal>",
  "Decision": "accept"
}' | delino-gateway rpc model.resolve --input -
```

- `keep`을 선택하면 새 가격이 바뀔 때만 다시 묻습니다.
- 가격을 읽은 후 새 가격이 바뀌었으면 명령어가 `already_exists` 코드로 실패합니다. 목록을 다시 읽으세요.
- 직접 설정한 가격은 즉시 적용되며 검토를 끝냅니다.

### 가격이 0인 경우 {#zero-prices}

게이트웨이는 카탈로그의 가격이 0이라는 이유로 경로를 무료로 표시하지 않습니다.

- `subscription` 종류의 프리셋에서는 models.dev의 가격 0을 알려진 가격으로 처리합니다. 요청이 작동하며 토큰 및 요청 한도에는 반영되지만 예산에는 반영되지 않습니다.
- `metered` 종류의 프리셋에서는 models.dev의 첫 가격이 0이면 가격이 누락된 것일 수도 있습니다. 이 경우 가격을 알 수 없는 것으로 처리하고 게이트웨이가 경로를 거부합니다. 모델이 무료라면 경로에 `Free`를 설정하세요.

### 모델 지원 종료 {#retirement}

모델에는 지원 종료일과 대체 모델을 지정할 수 있습니다. 지원 종료일부터 게이트웨이는 `retired_model` 사유로 해당 모델을 거부합니다.

**지원 종료 예정** 탭을 열거나 `model.retirements`에 `{"Days":90}`을 지정하여 사용하세요. 결과에는 각 모델을 사용하는 별칭, 해당 모델을 호출할 수 있는 키 및 지난 30일간의 요청이 표시됩니다. [알림 규칙](/ko/guide/gateway/monitoring#alerts)을 사용하면 지원 종료일 전에 웹훅을 보낼 수 있습니다.

## 모의 공급자 사용 {#mock}

모의 공급자는 미리 정의한 응답을 반환합니다. 테스트, 데모 또는 폴백 동작 확인에 사용하세요.

단계를 지정하지 않으면 `Mock`이라는 내용의 채팅 완성 응답을 반환하거나 동일한 내용을 스트림으로 반환합니다. Anthropic 및 Gemini 형식의 경우 해당 형식에 맞는 본문을 제공하세요.

다음 공급자는 한 번 실패한 후 성공합니다.

```bash
printf '%s\n' '{
  "Name": "flaky",
  "Mock": true,
  "Steps": [
    {"Status": 503},
    {"Status": 200, "Body": "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"Hello!\"}}]}"}
  ]
}' | delino-gateway rpc provider.set --input -
```

요청마다 다음 단계를 사용합니다. 마지막 단계에 도달하면 해당 단계를 반복합니다. 공급자를 다시 저장하면 첫 번째 단계부터 시작합니다.

| 단계 필드     | 의미                                                                                 |
| ------------- | ------------------------------------------------------------------------------------ |
| `Status`      | 200~599 범위의 HTTP 상태 코드입니다. 기본값은 200입니다.                             |
| `Body`        | 응답 본문입니다.                                                                     |
| `ContentType` | 기본값은 `application/json`입니다.                                                   |
| `Chunks`      | 스트리밍에 사용할 원시 서버 전송 이벤트 목록입니다. 각 청크는 빈 줄로 끝나야 합니다. |
| `Delay`       | 응답 전 대기 시간(나노초)입니다.                                                     |
| `Ambiguous`   | 요청 후 연결이 끊어지는 상황을 시뮬레이션합니다. 결과는 `uncertain`입니다.           |

하나의 별칭에 모의 경로와 실제 경로를 동시에 지정할 수 없습니다.

## 공급자 삭제

경로나 공급자 키가 있는 공급자는 삭제할 수 없습니다. 해당 공급자의 별칭 또는 경로를 삭제하고 키를 취소한 다음 **공급자**에서 삭제하거나 `provider.delete`에 `{"Name":"<provider>"}`를 지정하여 삭제하세요.

## 다음 단계

- [별칭 및 라우팅](/ko/guide/gateway/routing)을 통해 애플리케이션에서 공급자를 사용할 수 있도록 설정하세요.
- [본인 계정 풀](/ko/guide/gateway/account-pools)에서는 명령어 하나로 여러 구독을 연결합니다.
