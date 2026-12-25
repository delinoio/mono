# 사용량 및 비용

게이트웨이는 각 실제 요청의 토큰 수와 비용을 기록합니다. 이 기록은 예산 관리, 보고서 작성, 공급자 청구서와의 비교에 사용됩니다. 모의 요청은 기록되지 않습니다.

금액 단위는 마이크로 USD입니다. 1 USD는 1000000 마이크로 USD입니다. 게이트웨이는 비용을 계산하고 비교합니다. 공급자에게 비용을 지불하거나 사용자에게 요금을 청구하지 않습니다.

## 비용 확인

콘솔에서 **사용량**을 엽니다. **세부 내역** 탭에는 특정 기간의 총비용, 토큰 수, 요청 수와 각 그룹의 비중이 표시됩니다. **사용량 기록** 탭에는 요청별로 한 줄씩 표시됩니다. 시간은 현지 시간대로 표시됩니다.

CLI에서 `usage.get`은 합계를 반환하고 `usage.list`는 기록을 반환합니다.

```bash
printf '%s\n' '{
  "From": "2027-01-01T00:00:00Z",
  "To": "2027-02-01T00:00:00Z",
  "GroupBy": "model"
}' | delino-gateway rpc usage.get --input - --json |
  jq '.Groups | map_values({Requests, Tokens, MicroUSD, Unpriced})'
```

`From`은 포함되고 `To`는 제외됩니다. `view` 권한이 필요합니다.

### 그룹화 및 필터링 {#group}

`GroupBy`에는 `workspace`, `user`, `team`, `customer`, `key`, `providerkey`, `model`, `alias`, `provider`, `account`, `run`, `tag:<name>`을 사용할 수 있습니다. 예를 들어 `tag:project`는 [`X-Delino-Gateway-Tags` 헤더](/ko/guide/gateway/applications#labels)의 `project` 레이블을 기준으로 그룹화합니다. 값이 없는 기록은 이름이 빈 그룹에 포함됩니다. 콘솔에서는 이 그룹이 `unknown`으로 표시됩니다.

두 작업 모두 `Provider`, `Account`, `ProviderKey`, `Key`, `Customer`, `Model`, `Alias`, `Run`, `Team`, `User`, `Tags` 필터를 지원합니다. `Tags`는 객체이며, 기록에 이 객체의 모든 값이 있어야 합니다.

## 비용 계산 방식 {#basis}

게이트웨이는 요청이 실행될 당시 유효했던 가격을 사용합니다. 이후 가격이 변경되어도 기존 기록은 변경되지 않습니다. 기록의 `Basis`는 금액의 산출 근거를 나타냅니다.

| 산출 근거   | 의미                                                                                                            |
| ----------- | --------------------------------------------------------------------------------------------------------------- |
| `measured`  | 공급자가 보고한 토큰 수에 경로의 가격을 곱한 금액입니다.                                                        |
| `provider`  | OpenRouter와 같이 공급자가 비용을 보고했거나 사람이 직접 요청을 정산했습니다.                                   |
| `estimated` | 공급자가 토큰 수를 보고하지 않았습니다. 게이트웨이가 요청 전에 자체적으로 추정한 값을 사용했습니다.             |
| `free`      | 무료 경로입니다.                                                                                                |
| `unknown`   | 가격 또는 수량 정보가 없습니다. `Unpriced`는 이러한 요청의 수를 나타내며, 해당 비용은 합계에 포함되지 않습니다. |

추정 시 입력 토큰당 4바이트와 최대 256개의 출력 토큰을 기준으로 하므로, 응답이 길면 추정치가 실제보다 훨씬 낮을 수 있습니다. OpenAI 호환 스트림은 요청에서 토큰 수 보고를 명시한 경우에만 토큰 수를 보고합니다. 각 스트리밍 채팅 요청에 다음 필드를 포함하세요.

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

입력 및 출력 토큰 수에는 캐시된 토큰과 추론 토큰이 포함됩니다. 경로에 `CachedUSD` 또는 `ReasoningUSD`가 없으면 게이트웨이는 해당 토큰에 일반 가격을 적용합니다.

## 비용이 불확실한 요청 정산 {#settle}

게이트웨이가 최종 비용을 알 수 없는 요청은 미정산 상태가 됩니다. 연결 끊김, 요청 전송 후 시간 초과, 스트림 취소, 응답 차단 또는 게이트웨이 프로세스 중단이 원인일 수 있습니다. 상태는 `uncertain`이며, 모든 예산에서 해당 요청의 예약 금액이 유지됩니다.

1. 콘솔에서 **요청**을 열고 **미정산** 필터를 선택합니다. CLI에서는 다음 명령을 사용합니다.

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. 공급자의 사용량 기록에서 해당 요청을 찾습니다. 중단된 요청에 비용이 발생하지 않았다고 단정하지 마세요.
3. **사용량**에서 **요청 정산**을 선택합니다. 요청 ID와 확인된 청구 금액을 USD 단위로 입력합니다. CLI에서 `ChargeUSD`는 십진수 문자열이며, `Input`과 `Output`은 선택적으로 입력할 수 있는 토큰 수입니다.

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

상태가 `reconciled`로 변경됩니다. 비용은 요청이 시작된 예산 기간에 반영됩니다. 공급자가 비용을 청구하지 않았다고 확인한 경우에만 `0`을 입력하세요.

## 공급자 청구서와 비교 {#statements}

명세서는 공급자가 특정 기간에 한 계정에 청구한 금액을 나타냅니다. 게이트웨이는 이 금액과 자체 기록 간의 차액을 표시합니다.

1. 계정 이름을 확인합니다. **사용량 기록** 탭을 열거나 `usage.list`를 사용합니다. 값의 형식은 `<provider>/<account>`입니다. 공급자 키에 `Account`가 없으면 두 번째 부분은 키 이름입니다.
2. **청구 내역 대조** 탭에서 **명세서 입력**을 선택합니다. CLI에서는 다음 명령을 사용합니다.

   ```bash
   printf '%s\n' '{
     "Account": "openai/service",
     "Provider": "openai",
     "From": "2027-01-01T00:00:00Z",
     "To": "2027-02-01T00:00:00Z",
     "Currency": "USD",
     "MicroUSD": 125000000
   }' | delino-gateway rpc billing.set --input - --json |
     jq '{MicroUSD, DeltaMicroUSD, Unpriced}'
   ```

3. 비교 결과를 다시 보려면 **명세서 비교**를 선택하거나 동일한 계정, 공급자, 기간 및 통화로 `billing.get`을 사용합니다.

`DeltaMicroUSD`는 명세서 금액에서 게이트웨이에 기록된 금액을 뺀 값입니다. 양수이면 게이트웨이를 거치지 않은 요청, 가격이 산정되지 않은 요청, 잘못된 가격이 있는지 확인하세요. 지원되는 통화는 `USD`뿐입니다.

### 매일 OpenAI 비용 가져오기 {#openai-billing}

게이트웨이는 OpenAI 프로젝트의 일별 비용을 읽어 명세서로 등록할 수 있습니다. 운영자는 모든 게이트웨이 프로세스에 `OPENAI_BILLING`을 설정합니다.

```json
[
  {
    "Workspace": "<workspace-id>",
    "Provider": "openai",
    "Account": "service",
    "Project": "proj_example",
    "TokenEnv": "STORE_OPENAI_ADMIN",
    "Days": 7,
    "IntervalMinutes": 120
  }
]
```

| 필드              | 값                                                                                                                                       |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| `Provider`        | 기본 URL이 `https://api.openai.com`인 워크스페이스의 공급자입니다.                                                                       |
| `Account`         | 공급자 키의 `Account` 또는 키 이름입니다.                                                                                                |
| `Project`         | OpenAI 프로젝트 ID입니다. 이 계정만 사용하는 프로젝트를 지정하세요.                                                                      |
| `TokenEnv`        | OpenAI 관리자 키가 저장된 환경 변수의 이름입니다. 이름은 `STORE_`로 시작해야 합니다.                                                     |
| `Days`            | UTC 기준으로 하루가 완전히 지난 날짜 중 비용을 읽어 올 일수입니다. 1~31일로 지정합니다. `USAGE_TTL`은 이보다 최소 하루 더 길어야 합니다. |
| `IntervalMinutes` | 같은 날짜의 비용을 다시 읽기까지의 최소 간격입니다. 15~1440분으로 지정합니다.                                                            |

워크스페이스에서 `view` 권한이 있는 모든 사용자는 프로젝트 전체의 비용을 볼 수 있습니다.

UTC 기준 하루를 조회하면 `billing.get`은 `Sync`도 반환합니다. 마지막 시도 이후 읽기에 성공하지 못한 동안에는 `Sync.Failed`가 `true`입니다. 이 경우 마지막으로 정상적으로 가져온 명세서가 유지됩니다. 이후 비용을 다시 읽으면 같은 날짜에 직접 입력한 명세서가 대체될 수 있습니다.

## 보관 기간

게이트웨이는 사용량 기록을 365일간, 요청 세부 정보를 30일간 보관합니다. 미정산 요청은 정산할 때까지 보관됩니다. [`USAGE_TTL` 및 `REQUEST_TTL`](/ko/guide/gateway/settings) 설정으로 이 기간을 변경할 수 있습니다.

## 다음 단계

- [정책 및 예산](/ko/guide/gateway/policies)에서는 예산 한도에 도달하면 요청을 중단하는 방법을 설명합니다.
- [요청 및 모니터링](/ko/guide/gateway/monitoring)에서는 예산이 소진되기 전에 알림을 보내는 방법을 설명합니다.
