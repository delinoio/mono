# 추론 API

게이트웨이는 자체 주소에서 각 제공업체의 네이티브 HTTP API 요청을 받습니다. 이 페이지에서는 작업, 헤더, 상태 코드, 제한 사항을 설명합니다.

## 인증

다음 위치 중 한 곳에 가상 키를 하나만 보내세요.

- `Authorization: Bearer <virtual-key>`
- `X-Api-Key: <virtual-key>`(Anthropic 클라이언트용)
- `X-Goog-Api-Key: <virtual-key>`(Gemini 클라이언트용)

서로 다른 자격 증명 두 개를 보낸 요청은 상태 코드 401을 받습니다. 0.3.0보다 높은 버전에서는 같은 키를 두 헤더에 넣을 수 있습니다. 게이트웨이는 Gemini 클라이언트의 `key` 쿼리 매개변수도 허용합니다. 프록시가 URL을 로그에 기록할 수 있으므로 이 매개변수는 사용하지 마세요. 게이트웨이는 제공업체에 요청을 보내기 전에 이 매개변수를 제거합니다.

## 작업 {#operations}

제공업체는 `Operations`에서 작업을 허용해야 합니다. 다음 표의 경로를 사용하세요. 기본적으로 실제 제공업체는 `/v1/chat/completions`만 허용합니다.

| 그룹              | 메서드 및 경로                                                                                                                |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| OpenAI 텍스트     | `POST /v1/chat/completions`, `POST /v1/responses`, `POST /v1/responses/input_tokens`, `POST /v1/embeddings`                   |
| 저장된 응답       | `GET /v1/responses/{id}`, `GET /v1/responses/{id}/input_items`, `DELETE /v1/responses/{id}`, `POST /v1/responses/{id}/cancel` |
| 모델              | `GET /v1/models`, `GET /v1/models/{id}`                                                                                       |
| Anthropic         | `POST /v1/messages`, `POST /v1/messages/count_tokens`                                                                         |
| Gemini            | `POST /v1/models/{model}:<method>` 및 `POST /v1beta/models/{model}:<method>`                                                  |
| 이미지            | `POST /v1/images/generations`, `POST /v1/images/edits`                                                                        |
| 오디오            | `POST /v1/audio/speech`, `POST /v1/audio/transcriptions`                                                                      |
| Realtime          | `GET /v1/realtime?model=<alias>`의 WebSocket                                                                                  |
| 파일              | `POST /v1/files`, `GET /v1/files`, `GET /v1/files/{id}`, `GET /v1/files/{id}/content`, `DELETE /v1/files/{id}`                |
| 배치              | `POST /v1/batches`, `GET /v1/batches`, `GET /v1/batches/{id}`, `POST /v1/batches/{id}/cancel`                                 |
| OpenRouter 동영상 | `POST /api/v1/videos`, `GET /api/v1/videos/models`, `GET /api/v1/videos/{id}`, `GET /api/v1/videos/{id}/content`              |
| 기타              | `POST /v1/rerank`, `POST /v1/moderations`, `POST /v1/ocr`, `POST /v1/search`                                                  |

Gemini 메서드는 `generateContent`, `streamGenerateContent`, `countTokens`, `embedContent`, `batchEmbedContents`, `predict`입니다.

게이트웨이는 요청을 네이티브 형식 그대로 전달합니다. 제공업체의 문서에서 해당 작업을 지원하는지 확인하세요. 게이트웨이는 각 형식의 최상위 필드를 인식합니다. 알 수 없는 필드, 알 수 없는 쿼리 매개변수 또는 중복 필드가 있으면 상태 코드 400으로 요청을 거부하므로, 제공업체가 최근에 출시한 기능은 작동하지 않을 수 있습니다. Anthropic 작업에서는 `beta=true` 쿼리 매개변수를 허용합니다. Gemini 작업에서는 `alt`와 `$alt` 쿼리 매개변수로 `json`, `json;enum-encoding=int`, `sse`만 허용하며, `proto`, `media`와 그 밖의 값은 HTTP 400 `invalid_request`로 거부합니다.

## 서비스 등급 {#service-tiers}

`/v1/chat/completions`, `/v1/responses`, `/v1/messages`에서 `service_tier`를 생략하거나 `null`로 설정할 수 있습니다. Chat Completions와 Responses는 `auto`, `default`, `flex`, `on_demand`도 허용합니다. Messages는 `auto`와 `standard_only`도 허용합니다. 게이트웨이는 허용된 값을 그대로 전달합니다.

게이트웨이는 서비스 등급별 요금을 적용할 수 없습니다. `fast`나 `priority` 등 다른 값을 보내면 요청이 제공업체에 도달하기 전에 HTTP 400 `invalid_request`가 반환됩니다. 클라이언트가 두 값 중 하나를 보내면 빠른 모드를 끄세요. 등급 선택을 제공업체에 맡길 때는 제공업체 계정의 기본 등급이 라우트의 요금과 일치하는지 확인하세요.

## 모델 선택 {#model}

- `model` 필드에 별칭을 보내세요. Gemini에서는 별칭이 URL에 들어갑니다. 예: `/v1beta/models/<alias>:generateContent`.
- 워크스페이스에 `DefaultAlias`가 있으면 `/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/messages`, `/v1/audio/speech` 경로에서는 모델을 지정하지 않아도 됩니다. 기본 별칭이 없으면 요청은 상태 코드 400을 받습니다.
- 모델을 지정하지 않는 작업은 기본 별칭의 라우트를 사용합니다. `GET /v1/models`, 파일, 배치 작업이 이에 해당합니다. 이러한 작업을 사용하기 전에 [워크스페이스 구성](/ko/guide/gateway/configuration#settings)에서 `DefaultAlias`를 설정하세요.
- `GET /v1/models`는 기본 별칭에 연결된 제공업체의 모델 목록을 반환합니다. 별칭 목록은 반환하지 않습니다.

Gemini 요청 본문에도 모델을 지정하는 경우 `models/<alias>` 형식이어야 합니다. 게이트웨이는 `embedContent`, `batchEmbedContents`의 항목, `countTokens`의 `generateContentRequest`에서만 이 필드를 허용합니다.

## 요청 헤더 {#request-headers}

| 헤더                        | 의미                                                                                                                         |
| --------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `Idempotency-Key`           | 논리적 요청을 한 번만 실행합니다. [멱등성](#idempotency)을 참고하세요.                                                       |
| `X-Delino-Gateway-Session`  | 세션 ID입니다. 게이트웨이는 이 [세션](/ko/guide/gateway/routing#sessions)을 마지막으로 처리한 제공업체 키를 우선 사용합니다. |
| `X-Delino-Gateway-Task`     | [라우팅 규칙](/ko/guide/gateway/routing#rules)에 사용할 작업 이름입니다.                                                     |
| `X-Delino-Gateway-Tags`     | 사용량에 지정할 텍스트 레이블의 JSON 객체입니다. 최대 4096바이트입니다.                                                      |
| `X-Delino-Gateway-Customer` | 고객 ID입니다. 키 정책에 [`TrustedCustomer`](/ko/guide/gateway/policies#customers)가 있어야 합니다.                          |
| `X-Delino-Gateway-Priority` | [대기열](/ko/guide/gateway/policies#queue)의 우선순위 등급입니다.                                                            |
| `X-Delino-Gateway-Run`      | [실행 ID](/ko/guide/gateway/agent-runs)입니다.                                                                               |

게이트웨이는 제공업체에 `Accept`, `Range`, `Content-Type`, `Anthropic-Version`, `Anthropic-Beta`, `OpenAI-Beta` 헤더와 게이트웨이 자체 자격 증명만 보냅니다. 쿠키와 그 밖의 모든 헤더는 제거합니다. 두 가지 [제공업체 필드](/ko/guide/gateway/providers#fields)는 예외입니다. `SessionHeader`는 세션의 가명 식별자를, `ForwardUserAgent`는 클라이언트의 `User-Agent`를 전송합니다.

## 응답 헤더

| 헤더                         | 의미                                                                                            |
| ---------------------------- | ----------------------------------------------------------------------------------------------- |
| `X-Request-ID`               | 게이트웨이의 요청 ID입니다.                                                                     |
| `X-Delino-Gateway-Code`      | 오류 코드입니다. 게이트웨이에서 오류가 발생한 경우에만 포함됩니다.                              |
| `X-Delino-Gateway-Retryable` | 중복 작업의 위험 없이 나중에 같은 요청이 성공할 수 있으면 `true`입니다.                         |
| `X-Delino-Gateway-Cache`     | 결과 캐시에서 응답을 가져온 경우 `hit`입니다.                                                   |
| `Retry-After`                | 첫 번째 라우트를 다시 사용할 수 있을 때까지 남은 시간(초) 또는 제공업체가 보낸 대기 시간입니다. |

제공업체의 다른 헤더는 전달하지 않습니다.

## 오류 {#errors}

오류 본문은 호출한 API의 형식을 따릅니다. OpenAI 경로에서는 `error.code`가 게이트웨이 코드입니다. 다른 형식에서는 `X-Delino-Gateway-Code`를 확인하세요. 제공업체의 오류 메시지에는 요청의 일부가 포함될 수 있으므로 게이트웨이는 이를 전달하지 않습니다.

```json
{
  "error": {
    "code": "no_eligible_route",
    "message": "Unprocessable Entity",
    "param": null,
    "type": "no_eligible_route"
  }
}
```

| 상태          | 코드                          | 재시도 가능 여부 | 원인                                                                                                                                                                                                                                           |
| ------------- | ----------------------------- | ---------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 400           | `invalid_request`             | 아니요           | 알 수 없는 경로, 필드, 쿼리 매개변수가 있거나, JSON이 잘못되었거나, 모델과 기본 별칭이 모두 없습니다.                                                                                                                                          |
| 401           | `authentication`              | 아니요           | 가상 키가 없거나, 알 수 없거나, 만료 또는 폐기되었습니다. 또는 실행이 잘못되었거나 중지되었습니다. Gateway Cloud에서는 키 인증에 실패하면 401 `invalid_api_key`를 반환하며, 디렉터리 또는 결제 조회에 실패하면 503 `unavailable`을 반환합니다. |
| 402           | `budget_exhausted`            | 아니요           | 예산, 요청 한도 또는 토큰 한도를 모두 소진했습니다.                                                                                                                                                                                            |
| 403           | `permission_denied`           | 아니요           | 콘텐츠 또는 도구 규칙이 요청을 차단했거나, 키 소유자가 접근 권한을 잃었거나, 헤더가 허용되지 않습니다.                                                                                                                                         |
| 403           | `policy_denied`               | 아니요           | 콘텐츠 또는 도구 규칙이 응답을 차단했습니다.                                                                                                                                                                                                   |
| 404           | `resource_unavailable`        | 아니요           | 알 수 없거나 만료된 파일, 배치, 동영상, 응답이거나 다른 키에 속합니다.                                                                                                                                                                         |
| 409           | `idempotency_conflict`        | 아니요           | 다른 요청에 사용한 `Idempotency-Key`입니다.                                                                                                                                                                                                    |
| 409           | `unavailable`, `uncertain`    | 아니요           | 이 `Idempotency-Key`를 사용한 요청이 끝났으며 결과를 사용할 수 없습니다.                                                                                                                                                                       |
| 413           | `payload_too_large`           | 아니요           | 요청 본문이 64 MiB를 초과합니다.                                                                                                                                                                                                               |
| 422           | `no_eligible_route`           | 아니요           | 요청을 처리할 수 있는 라우트가 없습니다. [시뮬레이션](/ko/guide/gateway/routing#simulate)으로 이유를 확인하세요.                                                                                                                               |
| 429           | `rate_limit`                  | 예               | 게이트웨이 또는 제공업체의 분당 요청 수나 토큰 수 한도에 도달했거나, 모든 라우트가 한도나 [비정상 모델](/ko/guide/gateway/routing#health) 때문에 대기 중입니다.                                                                                |
| 429           | `capacity`                    | 예               | 모든 동시 실행 슬롯이 사용 중입니다.                                                                                                                                                                                                           |
| 429           | `queue_full`, `queue_expired` | 예               | 대기열이 가득 찼거나 요청이 너무 오래 대기했습니다.                                                                                                                                                                                            |
| 499           | `cancelled`                   | 아니요           | 누군가 실행을 중지했거나 클라이언트 연결이 끊어졌습니다.                                                                                                                                                                                       |
| 502           | `uncertain`                   | 아니요           | 제공업체와의 연결이 끊어졌습니다. 제공업체가 작업을 수행했을 수 있습니다.                                                                                                                                                                      |
| 503           | `price_unknown`               | 아니요           | 라우트에 가격이 설정되어 있지 않습니다.                                                                                                                                                                                                        |
| 503           | `dispatch_unavailable`        | 상황에 따라 다름 | 요청 처리 중 구성이 변경되었거나 제공업체 키를 읽을 수 없습니다.                                                                                                                                                                               |
| 503           | `settlement_pending`          | 아니요           | 제공업체가 응답했지만 게이트웨이가 비용을 기록하지 못했습니다.                                                                                                                                                                                 |
| 503           | `verification_failed`         | 예               | 게이트웨이가 데이터베이스를 사용할 수 없거나 종료 중입니다.                                                                                                                                                                                    |
| 504           | `timeout`                     | 상황에 따라 다름 | 제한 시간이 초과되었습니다. 요청이 제공업체에 도달하지 않은 경우에만 재시도할 수 있습니다.                                                                                                                                                     |
| 제공업체 상태 | `credential_exhausted`        | 상황에 따라 다름 | 제공업체 계정에 잔액, 할당량 또는 구독이 없습니다.                                                                                                                                                                                             |
| 제공업체 상태 | `upstream_failure`            | 상황에 따라 다름 | 제공업체가 요청을 거부했거나 게이트웨이가 제공업체에 연결하지 못했습니다. 상태 코드가 500~599인 경우 재시도할 수 있습니다.                                                                                                                     |

스트림이 시작되면 게이트웨이는 상태 코드를 변경할 수 없습니다. 이후 제공업체에서 오류가 발생하면 정상적인 마지막 이벤트 없이 스트림이 종료됩니다.

## 멱등성 {#idempotency}

논리적 요청마다 고유한 `Idempotency-Key`를 보내세요. 그러면 게이트웨이는 제공업체에 그 요청을 한 번만 보냅니다.

| 같은 키를 사용하는 두 번째 요청               | 응답                                                                                                       |
| --------------------------------------------- | ---------------------------------------------------------------------------------------------------------- |
| 첫 번째 요청이 진행 중인 경우                 | 202와 `{"status":"pending","request_id":"<id>"}`                                                           |
| 첫 번째 요청이 끝난 경우                      | 409 `unavailable`. [결과 캐시](/ko/guide/gateway/configuration#cache)를 사용하면 저장된 응답을 반환합니다. |
| 첫 번째 요청으로 배치 또는 동영상을 만든 경우 | 배치 또는 동영상의 ID                                                                                      |
| 첫 번째 요청의 결과가 불확실한 경우           | 409 `uncertain`                                                                                            |
| 요청이 다른 경우                              | 409 `idempotency_conflict`                                                                                 |

충돌이 발생한 경우를 제외하면 두 번째 응답의 `X-Request-ID`는 첫 번째 요청의 ID입니다. 게이트웨이는 요청이 끝난 후 24시간 동안 키를 보관합니다. 결과가 불확실한 요청의 키는 [요청을 정산](/ko/guide/gateway/usage#settle)할 때까지 보관합니다. 제공업체가 거부한 호출에도 키가 적용되므로 새로 시도할 때는 새 키를 사용하세요.

## 파일, 배치, 동영상 및 저장된 응답 {#resources}

이 객체는 제공업체가 저장합니다. 게이트웨이는 제공업체의 ID를 자체 ID로 바꾸며, 같은 가상 키로 보낸 요청에서만 그 ID를 받아들입니다.

- `previous_response_id`, `input_file_id` 같은 필드에서도 게이트웨이가 반환한 ID를 사용하세요.
- 이후의 모든 요청은 같은 제공업체 계정으로 전송됩니다. 이 제공업체 키와 라우트를 계속 사용할 수 있게 두세요.
- 게이트웨이는 제공업체가 삭제한 객체를 복구할 수 없습니다. 워크스페이스 구성의 `ResourceSeconds`로 접근할 수 있는 시간을 줄일 수 있습니다.
- 목록에는 해당 가상 키에 속한 객체만 표시됩니다. 빈 페이지에도 `"has_more": true`가 표시될 수 있습니다. 이때는 그 페이지의 `last_id`로 이어서 조회하세요.
- 제공업체의 벡터 저장소나 컨테이너를 지정하는 요청은 상태 코드 404로 거부됩니다. 컨테이너가 `{"type": "auto"}`인 `code_interpreter` 도구는 사용할 수 있습니다. `conversation` 필드는 지원하지 않으며, 이 필드가 있는 요청은 상태 코드 400을 받습니다.
- 0.6.4보다 높은 버전에서는 배치 입력 파일의 용도가 `batch`여야 하며, 모든 줄의 `body.model`이 같은 제공업체 모델 ID를 지정해야 합니다. 그 외의 파일은 상태 코드 400으로 거부됩니다. 가상 키에 이 모델의 사용 권한이 있어야 하고, 모델에 토큰 가격이 있어야 합니다. 이전 버전에서 업로드한 파일은 다시 업로드하세요.
- 0.6.4보다 높은 버전에서는 배치가 끝난 뒤 게이트웨이를 통해 처음으로 조회하거나 목록을 볼 때 게이트웨이가 사용량을 기록합니다. 백그라운드에서는 확인하지 않습니다. 그때까지 요청은 [미정산](/ko/guide/gateway/usage#settle) 상태이며 파일 전체에 대한 예약 금액이 유지됩니다.
- 0.7.4보다 높은 버전에서는 요청 본문이 파일이나 이전 응답처럼 제공업체에 저장된 객체를 참조하면 배치 입력 업로드도 거부합니다. 오류 메시지에 해당 입력 줄 번호가 표시됩니다.
- 0.7.4보다 높은 버전에서는 무료가 아닌 라우트의 백그라운드 응답(`"background": true`)은 게이트웨이를 통해 조회하거나 취소하고 제공업체가 사용량을 보고할 때까지 예약 금액이 유지됩니다. 게이트웨이가 스스로 확인하지는 않습니다.
- 게이트웨이는 OpenRouter에서 동영상을 취소할 수 없습니다. `video.cancel`은 요청을 기록만 하며, 제공업체는 여전히 요금을 청구할 수 있습니다.

## 제한 사항 {#limits}

| 항목                                    | 제한                                                                                      |
| --------------------------------------- | ----------------------------------------------------------------------------------------- |
| 요청 본문                               | 64 MiB                                                                                    |
| 비스트리밍 응답 본문                    | 64 MiB                                                                                    |
| 서버 전송 이벤트 1개                    | 8 MiB                                                                                     |
| Realtime 메시지 1개                     | 16 MiB                                                                                    |
| 요청 수신 시간                          | 2분                                                                                       |
| 모든 시도를 포함한 요청 1건의 처리 시간 | 120초. [`TimeoutSeconds`](/ko/guide/gateway/configuration#settings)로 변경할 수 있습니다. |
| 압축된 요청 본문(`Content-Encoding`)    | 지원하지 않음                                                                             |

스트림과 Realtime 세션도 제한 시간에 도달하면 종료됩니다. 에이전트 응답이 오래 걸리면 워크스페이스**와** 별칭의 각 라우트에서 `TimeoutSeconds`를 늘리세요. 값을 따로 설정하지 않은 라우트에서는 워크스페이스가 더 긴 시간을 허용하더라도 각 시도가 120초 후에 종료됩니다.

## Realtime

`/v1/realtime?model=<alias>`에 WebSocket 연결을 엽니다. `openai-insecure-api-key.<virtual-key>` 하위 프로토콜을 사용하는 브라우저 클라이언트도 지원됩니다. 라우트에는 `streaming` 기능과 실제 제공업체가 필요합니다. 게이트웨이는 세션을 다른 제공업체로 이전하지 않습니다.

## 다음 단계

- [애플리케이션 연결](/ko/guide/gateway/applications)에서 SDK 예제를 확인할 수 있습니다.
- [문제 해결](/ko/guide/gateway/troubleshooting)에서 원인과 해결 방법을 확인할 수 있습니다.
