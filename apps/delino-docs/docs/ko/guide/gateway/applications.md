# 애플리케이션 연결

애플리케이션에는 게이트웨이 주소, 가상 키, 별칭 이름이라는 세 가지 값이 필요합니다. 대부분의 SDK에서는 그 외에 변경할 사항이 없습니다.

## SDK별 설정값 {#values}

| SDK                | 기본 URL                         | 키                      | 모델      |
| ------------------ | -------------------------------- | ----------------------- | --------- |
| OpenAI 및 호환 SDK | `https://gateway.example.org/v1` | 가상 키를 API 키로 사용 | 별칭 이름 |
| Anthropic          | `https://gateway.example.org`    | 가상 키를 API 키로 사용 | 별칭 이름 |
| Google Gen AI      | `https://gateway.example.org`    | 가상 키를 API 키로 사용 | 별칭 이름 |

요청은 별칭에 연결된 제공업체의 네이티브 형식이어야 합니다. 게이트웨이는 형식을 변환하지 않습니다. Anthropic SDK에는 `/v1/messages`를 허용하는 제공업체의 라우트가 있는 별칭을, Google SDK에는 Gemini 작업을 허용하는 제공업체의 라우트가 있는 별칭을 사용하세요.

가상 키는 시크릿 관리자에 보관하고 환경 변수로 전달하세요. 브라우저나 모바일 애플리케이션의 코드에 가상 키를 넣지 마세요.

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

OpenAI SDK는 `OPENAI_BASE_URL`과 `OPENAI_API_KEY` 환경 변수도 읽습니다. 콘솔의 **개요** 페이지에서 이 값을 확인할 수 있습니다.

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

`client.beta`의 메서드는 메시지와 토큰 수 계산에 사용할 수 있습니다. 게이트웨이는 이 메서드의 `beta=true` 쿼리 매개변수와 `Anthropic-Version`, `Anthropic-Beta` 헤더를 전달합니다. 0.3.0 이하 버전은 `beta=true`를 상태 코드 400으로 거부합니다.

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

## 코딩 에이전트 연결 {#coding-agents}

`delino-gateway setup`은 Claude Code, Codex 또는 OpenCode 2가 별칭 하나를 사용하도록 설정합니다. Linux와 macOS에서 작동하며 0.3.0보다 높은 버전이 필요합니다. 릴리스에는 Linux 실행 파일만 있으므로 macOS에서는 [소스에서 명령어를 빌드](/ko/guide/gateway/installation#build)하세요.

1. 별칭을 준비합니다. 제공업체가 클라이언트의 작업을 허용해야 하고, 라우트에 `streaming`, `tools`, `reasoning` 기능이 있어야 합니다.

   | 클라이언트  | 인수          | 작업                   | 변경되는 파일                       |
   | ----------- | ------------- | ---------------------- | ----------------------------------- |
   | Claude Code | `claude-code` | `/v1/messages`         | `~/.claude/settings.json`           |
   | Codex       | `codex`       | `/v1/responses`        | `~/.codex/config.toml`              |
   | OpenCode 2  | `opencode`    | `/v1/chat/completions` | `~/.config/opencode/opencode.jsonc` |

2. [로그인 정보를 저장](/ko/guide/gateway/cli#saved-login)합니다. 그런 다음 변경 내용을 확인하고 적용합니다.

   ```bash
   delino-gateway setup claude-code --model coding --issue-key --dry-run
   delino-gateway setup claude-code --model coding --issue-key
   ```

3. 실행 중인 클라이언트 세션을 다시 시작합니다.

이 명령어는 내 사용자 설정만 변경하며, 다른 설정은 그대로 두고 백업을 보관합니다. `--issue-key`는 클라이언트와 컴퓨터의 이름을 붙인 가상 키를 발급해 본인만 읽을 수 있는 비공개 파일에 저장합니다. 이미 있는 키를 사용하려면 `DELINO_GATEWAY_KEY`를 설정하거나 명령어에 파이프로 키를 전달하세요.

| 옵션                 | 의미                                                                                                                                                                                                                                                                                                                                                                                                           |
| -------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--model <alias>`    | 백그라운드 작업을 포함해 클라이언트의 모든 작업에 사용할 별칭입니다.                                                                                                                                                                                                                                                                                                                                           |
| `--context <tokens>` | 별칭의 컨텍스트 크기입니다. 지정하지 않으면 클라이언트가 알 수 없는 모델에 쓰는 자체 값을 사용합니다. Claude Code는 토큰 100만 개로 간주합니다.                                                                                                                                                                                                                                                                |
| `--issue-key`        | 로그인 정보로 가상 키를 발급합니다. 명령어를 다시 실행하면 이미 발급한 키를 유지합니다. 0.7.4보다 높은 버전에서는 이 키를 다른 워크스페이스에 다시 사용하지 않습니다. `--undo`를 실행하고 이전 키를 폐기한 다음 다시 설정하세요. 0.9.0 이상의 버전에서는 0.7.4 이하 버전에서 발급한 키처럼 워크스페이스가 기록되지 않은 키도 다시 사용하지 않습니다. 같은 절차를 따르세요. `manage`와 `use` 권한이 필요합니다. |
| `--cloud`            | [Gateway Cloud](/ko/guide/gateway/cloud)와 해당 로그인 정보를 사용합니다.                                                                                                                                                                                                                                                                                                                                      |
| `--url <url>`        | 게이트웨이의 주소입니다. `--issue-key`를 사용하면 저장된 로그인 정보의 서버가 기본값입니다.                                                                                                                                                                                                                                                                                                                    |
| `--dry-run`          | 변경 내용만 표시합니다. 파일을 쓰거나 키를 발급하지 않습니다.                                                                                                                                                                                                                                                                                                                                                  |
| `--undo`             | 이전 설정을 복원합니다. 이후에 직접 변경한 설정은 그대로 유지합니다.                                                                                                                                                                                                                                                                                                                                           |

되돌리려면 다음을 실행하세요.

```bash
delino-gateway setup claude-code --undo
```

- `--undo`를 실행해도 가상 키는 계속 작동합니다. 명령어가 키 ID를 표시하므로 [키를 폐기](/ko/guide/gateway/virtual-keys)할 수 있습니다.
- 답변이 길면 [시간 제한](/ko/guide/gateway/inference-api#limits)을 늘려야 합니다. 워크스페이스와 각 라우트에서 `TimeoutSeconds`를 `1800` 등으로 설정하세요.
- Claude Code는 적응형 사고(adaptive thinking)를 사용합니다. 이를 지원하는 모델을 선택하세요.
- `GET /v1/models`는 별칭을 표시하지 않으므로 클라이언트의 모델 검색 기능을 켜지 마세요. Codex는 이 목록을 스스로 요청하며, 게이트웨이가 거부해도 계속 작동합니다.
- 이 명령어는 Git 저장소 안에 있는 설정 디렉터리를 변경하지 않습니다. `ANTHROPIC_AUTH_TOKEN`처럼 터미널에 설정된 변수가 설정보다 우선하면 출력에 그 이름이 표시됩니다.

에이전트가 게이트웨이도 관리하게 하려면 [AI 에이전트로 운영](/ko/guide/gateway/ai-agents)을 참고하세요.

## 스트리밍

SDK의 스트리밍 함수를 사용하세요. 다음 두 가지 조건을 충족해야 합니다.

- 제공업체가 해당 작업을 허용해야 합니다.
- 라우트에 `streaming` [기능](/ko/guide/gateway/routing#route-fields)이 있어야 합니다. 이 기능이 없으면 요청은 상태 코드 422와 `no_eligible_route` 코드를 받습니다.

`tools`, `structured_outputs`, `images`, `reasoning`에도 같은 규칙이 적용됩니다.

스트리밍 중에 연결이 끊어지면 게이트웨이는 스트리밍을 재개하지 않으며 다른 제공업체로 요청을 보내지도 않습니다.

## 재시도 {#retries}

많은 SDK는 실패한 요청을 다시 보냅니다. 게이트웨이가 이미 다른 라우트를 시도하므로 추가로 재시도하면 부하와 비용이 몇 배로 늘어날 수 있습니다. 예제와 같이 SDK의 자동 재시도를 끄고 응답에 따라 재시도 여부를 결정하세요.

- `X-Delino-Gateway-Retryable` 값을 확인하세요. 값이 `true`이면 요청을 다시 보낼 수 있습니다. 응답에 `Retry-After` 헤더가 있으면 지정된 시간만큼 기다리세요.
- 값이 `false`이면 요청을 다시 보내지 마세요. 오류 코드가 `uncertain`이면 제공업체가 이미 작업을 수행했을 수 있습니다.

요청이 한 번만 실행되도록 보장해야 한다면 [`Idempotency-Key`](/ko/guide/gateway/inference-api#idempotency)를 보내세요.

## 요청 ID 기록

모든 응답에는 `X-Request-ID` 헤더가 있습니다. 이 값을 애플리케이션 로그에 기록하세요. 콘솔의 **요청** 페이지와 `request.get`에서 이 값으로 요청을 찾을 수 있습니다.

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

게이트웨이는 레이블을 사용량과 함께 저장합니다. 레이블에 개인 정보나 시크릿을 넣지 마세요.

## 플레이그라운드에서 모델 비교 {#playground}

플레이그라운드는 입력 하나를 최대 16개 별칭으로 보내고 응답, 지연 시간, 토큰 수, 비용을 표시합니다.

1. **요청**을 연 다음 **플레이그라운드** 탭을 여세요.
2. 가상 키의 토큰을 붙여 넣고, 별칭과 입력 내용을 입력하세요.
3. **이 호출과 요금을 승인합니다**를 선택한 다음 **모델 비교**를 선택하세요.

**경고:** 플레이그라운드는 실제 요청을 보냅니다. 제공업체는 이 요청의 요금을 청구합니다.

## 다음 단계

- [추론 API](/ko/guide/gateway/inference-api)에서 작업, 헤더, 오류 코드 목록을 확인할 수 있습니다.
- 요청이 거부된 경우 [문제 해결](/ko/guide/gateway/troubleshooting)을 참고하세요.
