# 애플리케이션 연결

애플리케이션에는 게이트웨이 주소, 가상 키, 별칭 이름이라는 세 가지 값이 필요합니다. 대부분의 SDK에서는 그 외에 변경할 사항이 없습니다.

## SDK별 설정값 {#values}

| SDK                | 기본 URL                         | 키                      | 모델      |
| ------------------ | -------------------------------- | ----------------------- | --------- |
| OpenAI 및 호환 SDK | `https://gateway.example.org/v1` | 가상 키를 API 키로 사용 | 별칭 이름 |
| Anthropic          | `https://gateway.example.org`    | 가상 키를 API 키로 사용 | 별칭 이름 |
| Google Gen AI      | `https://gateway.example.org`    | 가상 키를 API 키로 사용 | 별칭 이름 |

요청 형식은 별칭에 연결된 공급자의 기본 형식이어야 합니다. 게이트웨이는 형식을 변환하지 않습니다. Anthropic SDK의 경우 `/v1/messages`를 허용하는 공급자로 연결되는 경로가 있는 별칭을 사용하세요. Google SDK의 경우 Gemini 작업을 허용하는 공급자로 연결되는 경로가 있는 별칭을 사용하세요.

가상 키는 비밀 관리 도구에 보관하고 환경 변수로 전달하세요. 브라우저나 모바일 애플리케이션의 코드에 가상 키를 넣지 마세요.

## OpenAI SDK

Python:

```python
import os

from openai import OpenAI

client = OpenAI(
    base_url="https://gateway.example.org/v1",
    api_key=os.environ["GATEWAY_KEY"],
    max_retries=0,
)
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(response.choices[0].message.content)
```

TypeScript:

```ts
import OpenAI from "openai";

const client = new OpenAI({
  baseURL: "https://gateway.example.org/v1",
  apiKey: process.env.GATEWAY_KEY,
  maxRetries: 0,
});
const response = await client.chat.completions.create({
  model: "coding",
  messages: [{ role: "user", content: "Hello" }],
});
console.log(response.choices[0].message.content);
```

OpenAI SDK는 `OPENAI_BASE_URL` 및 `OPENAI_API_KEY` 환경 변수도 읽습니다. 콘솔의 **개요** 페이지에서 이 값을 확인할 수 있습니다.

## Anthropic SDK

```python
import os

import anthropic

client = anthropic.Anthropic(
    base_url="https://gateway.example.org",
    api_key=os.environ["GATEWAY_KEY"],
    max_retries=0,
)
message = client.messages.create(
    model="writer",
    max_tokens=256,
    messages=[{"role": "user", "content": "Hello"}],
)
print(message.content[0].text)
```

`client.beta`의 메서드는 작동하지 않습니다. 이 메서드는 `beta=true` 쿼리 매개변수를 추가하며, 게이트웨이는 상태 코드 400으로 요청을 거부합니다. 게이트웨이는 `Anthropic-Version` 및 `Anthropic-Beta` 헤더를 전달합니다.

## Google Gen AI SDK

```python
import os

from google import genai

client = genai.Client(
    api_key=os.environ["GATEWAY_KEY"],
    http_options={"base_url": "https://gateway.example.org"},
)
response = client.models.generate_content(model="gemini", contents="Hello")
print(response.text)
```

## 스트리밍

SDK의 스트리밍 함수를 사용하세요. 다음 두 가지 조건을 충족해야 합니다.

- 공급자가 해당 작업을 허용해야 합니다.
- 경로에 `streaming` [기능](/ko/guide/gateway/routing#route-fields)이 있어야 합니다. 이 기능이 없으면 요청에 대해 상태 코드 422와 `no_eligible_route` 오류 코드가 반환됩니다.

`tools`, `structured_outputs`, `images`, `reasoning`에도 같은 규칙이 적용됩니다.

스트리밍 중에 연결이 끊어지면 게이트웨이는 스트리밍을 재개하지 않으며 다른 공급자에게 요청을 보내지도 않습니다.

## 재시도 {#retries}

많은 SDK는 실패한 요청을 다시 보냅니다. 게이트웨이가 이미 다른 경로로 요청을 시도하므로 추가로 재시도하면 부하와 비용이 몇 배로 늘어날 수 있습니다. 예제와 같이 SDK의 자동 재시도를 끄고 응답에 따라 재시도 여부를 결정하세요.

- `X-Delino-Gateway-Retryable` 값을 확인하세요. 값이 `true`이면 요청을 다시 보낼 수 있습니다. 응답에 `Retry-After` 헤더가 있으면 지정된 시간만큼 기다리세요.
- 값이 `false`이면 요청을 다시 보내지 마세요. 오류 코드가 `uncertain`이면 공급자가 이미 작업을 수행했을 수 있습니다.

요청이 한 번만 실행되도록 보장해야 한다면 [`Idempotency-Key`](/ko/guide/gateway/inference-api#idempotency)를 보내세요.

## 요청 ID 기록

모든 응답에는 `X-Request-ID` 헤더가 있습니다. 이 값을 애플리케이션 로그에 기록하세요. 콘솔의 **요청** 페이지와 `request.get`에서 이 값으로 요청을 식별할 수 있습니다.

```python
raw = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(raw.headers["x-request-id"], raw.parse().choices[0].message.content)
```

## 비용 레이블 추가 {#labels}

`X-Delino-Gateway-Tags` 헤더에 값이 문자열인 JSON 객체를 보내세요. 그러면 각 레이블을 기준으로 [비용을 그룹화](/ko/guide/gateway/usage#group)할 수 있습니다.

```python
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
    extra_headers={"X-Delino-Gateway-Tags": '{"project":"search","env":"production"}'},
)
```

게이트웨이는 레이블을 사용량 정보와 함께 저장합니다. 레이블에 개인 정보나 비밀 정보를 넣지 마세요.

## 플레이그라운드에서 모델 비교 {#playground}

플레이그라운드는 하나의 입력을 최대 16개의 별칭으로 보내고 응답, 지연 시간, 토큰 수, 비용을 표시합니다.

1. **요청**을 연 다음 **플레이그라운드** 탭을 여세요.
2. 가상 키의 토큰을 붙여넣으세요. 별칭과 입력 내용을 입력하세요.
3. **이 호출 및 요금 청구에 동의합니다**를 선택한 다음 **모델 비교**를 선택하세요.

**경고:** 플레이그라운드는 실제 요청을 보냅니다. 공급자는 이 요청에 대해 요금을 청구합니다.

## 다음 단계

- [추론 API](/ko/guide/gateway/inference-api)에서 작업, 헤더, 오류 코드 목록을 확인할 수 있습니다.
- 요청이 거부된 경우 [문제 해결](/ko/guide/gateway/troubleshooting)을 참고하세요.
