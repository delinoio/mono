# 본인 계정 풀

풀은 구독 두 개처럼 본인이 소유한 여러 제공업체 계정을 하나로 묶습니다. 별칭 하나로 풀의 모든 계정을 사용할 수 있습니다. 한 계정이 한도에 도달하면 게이트웨이는 풀의 다른 계정으로 계속 처리합니다.

`account` 명령어와 **계정** 페이지를 사용하려면 0.6.0 이상 버전이 필요합니다. 계정 및 풀 작업에는 0.5.0 이상 버전이 필요합니다. 이 기능은 모두 자체 설치 환경과 [Gateway Cloud](/ko/guide/gateway/cloud) 양쪽에서 작동합니다. Gateway Cloud에서는 `account` 명령어에 `--cloud`를 추가하고, `rpc` 대신 `cloud rpc`를 사용하세요.

## 계정에 관한 규칙 {#rules}

풀에는 본인 계정만 넣을 수 있습니다. 계정을 연결할 때 다음 두 가지가 모두 사실이라고 진술하게 됩니다.

- 이 계정은 본인 것입니다.
- 제공업체의 약관이 게이트웨이를 통한 계정 사용을 허용합니다.

게이트웨이는 누가 언제 진술했는지 기록하지만, 사실인지는 검증할 수 없습니다. 먼저 약관을 읽으세요. 제공업체는 규칙을 변경하거나 규칙을 따르지 않는 계정을 정지할 수 있습니다.

- 본인의 가상 키와 본인이 만든 서비스 계정의 가상 키만 이 계정을 사용할 수 있습니다. 관리자나 설치 환경 소유자를 포함해 다른 사람은 사용할 수 없습니다. 이들은 계정의 상태를 보고 계정을 제거할 수만 있습니다.
- 게이트웨이는 이 용도로 만든 API 키로 제공업체가 문서로 공개한 API만 사용합니다. 다른 도구에 저장된 로그인 정보는 절대 사용하지 않습니다.

### 프리셋이 있는 구독 {#subscriptions}

| 서비스                      | API 형식                  | 제공업체의 규칙                                                                                                                      |
| --------------------------- | ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `opencode-go`               | Chat, Responses, Messages | 코딩 에이전트의 일반적인 요청에 사용합니다. OpenCode Go의 요구에 따라 게이트웨이가 세션 ID와 클라이언트의 `User-Agent`를 전송합니다. |
| `minimax-m-plan`            | Chat, Responses, Messages | OpenAI 또는 Anthropic 형식을 지원하는 도구에서 개인이 대화형으로 사용하는 용도입니다. 키를 공유하지 마세요.                          |
| `kimi-code`, `kimi-code-cn` | Chat, Responses, Messages | 대화형 용도로만 사용합니다. 클라이언트의 `User-Agent`를 변경하지 말고, 다른 사람이 사용하게 하지 마세요.                             |
| `synthetic`                 | Chat, Messages            | 계정을 공유하지 마세요.                                                                                                              |
| `stepfun-step-plan`         | Chat, Messages            | 코딩 도구와 에이전트에 사용합니다.                                                                                                   |
| `ollama-cloud`              | Chat, Responses, Messages | 한도를 피하려고 계정을 여러 개 만들지 마세요.                                                                                        |

Z.AI의 GLM Coding Plan과 Alibaba Cloud의 Coding Plan 및 Token Plan에는 프리셋이 없습니다. 이 제공업체들은 지정한 도구에서만 플랜을 사용하도록 허용하거나 사용자 지정 애플리케이션을 허용하지 않습니다.

풀에는 `openai`나 `openrouter`처럼 토큰당 요금을 내는 계정도 넣을 수 있습니다. 기본적으로 게이트웨이는 응답할 수 있는 구독이 없을 때만 이러한 계정을 사용합니다.

## 계정 연결 {#connect}

`account connect` 자체에는 `manage_keys` 권한만 있으면 됩니다. 1단계의 검색, 무료 확인, 상태 표시와 다른 `account` 명령어에는 `view` 권한도 필요합니다. 별칭에는 `manage` 권한이, 가상 키에는 `manage`와 `use` 권한이 필요합니다. 먼저 [로그인 정보를 저장](/ko/guide/gateway/cli#saved-login)하세요.

1. 서비스를 찾고 `Policy`에 있는 주소에서 제공업체의 정책을 읽습니다.

   ```bash
   printf '%s\n' '{"Query":"opencode"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.KeyURL) | {ID, Kind, KeyURL, Policy: .References.Policy}'
   ```

2. 계정을 연결합니다. 이 명령어는 진술을 요청하고, 키를 만드는 페이지를 연 다음, 화면에 표시하지 않고 키를 읽습니다.

   ```bash
   delino-gateway account connect opencode-go --name go-1 --pool plans --open
   ```

   명령어는 없는 제공업체를 추가하고, 서비스의 모든 API 형식에 쓸 키를 한 번만 저장한 후 계정을 풀에 추가합니다. 한 단계라도 실패하면 아무것도 변경되지 않습니다. 그런 다음 키의 무료 확인 결과를 최대 30초 동안 기다립니다.

3. 계정마다 `--name`을 다르게 지정해 2단계를 반복합니다.
4. 별칭을 풀에 연결합니다. 나중에 다른 계정을 연결해도 별칭을 변경할 필요가 없습니다.

   ```bash
   printf '%s\n' '{"Name":"coding","Routes":[{"Pool":"plans","Model":"glm-5.3"}]}' |
     delino-gateway rpc alias.set --input -
   ```

5. 별칭에 [코딩 에이전트를 연결](/ko/guide/gateway/applications#coding-agents)하거나 [가상 키를 발급](/ko/guide/gateway/virtual-keys)합니다. 키는 직접 발급하세요. 다른 사람이 대신 발급한 키로는 본인 계정을 사용할 수 없습니다.

콘솔에서는 **계정**을 열고 **+ 계정 연결**을 선택합니다. 이 양식에는 구독만 표시됩니다. 다른 서비스는 CLI로 연결하세요. 별칭을 풀에 연결하려면 [별칭 양식](/ko/guide/gateway/routing#bind)의 **라우트 대상**에서 **계정 풀**을 선택하세요.

### 확인 결과 {#result}

| 결과         | 의미                                                                                                                                                                                   |
| ------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `connected`  | 제공업체가 키를 수락했습니다.                                                                                                                                                          |
| `unverified` | 키는 저장되었지만 제공업체가 키를 수락하는지는 아직 확인되지 않았습니다. 나중에 `account status`를 확인하세요. `view` 권한이 없으면 명령어가 키를 확인할 수 없어 이 결과를 표시합니다. |
| `rejected`   | 키는 저장되었지만 제공업체가 키를 거부했습니다. [키를 교체](#manage)하세요.                                                                                                            |
| `failed`     | 게이트웨이가 아무것도 저장하지 않았습니다. 출력에 이유가 표시됩니다.                                                                                                                   |

`--test`는 이 계정으로 짧은 실제 요청 하나를 보냅니다. 비용이 발생할 수 있으며 `view`, `manage`, `use` 권한이 필요합니다. 모델은 `--test-model`로 선택합니다. 제공업체가 키를 거부하면 결과는 `rejected`이고 다음 단계는 `reconnect`입니다.

출력에는 다음 단계도 표시됩니다. `add_models`는 게이트웨이가 이 계정의 모델을 하나도 모른다는 뜻입니다. 제공업체가 `/v1/models`를 허용하면 이 단계에서 `model.sync`를 안내합니다. 다른 제공업체라면 [`model.set`](/ko/guide/gateway/providers#models)으로 각 모델을 가격과 함께 추가하세요.

### 키를 전달하는 방법 {#key-input}

이 명령어는 키를 인수로 받지 않으며, 키를 출력하거나 파일에 기록하지도 않습니다. 옵션을 지정하지 않으면 다음 표에서 사용할 수 있는 첫 번째 방법을 사용합니다.

| 방법                          | 동작                                                                                                                                                                                                                                                        |
| ----------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_PROVIDER_KEY` | 환경 변수에서 키를 읽습니다.                                                                                                                                                                                                                                |
| 터미널 또는 `--open`          | 키를 만드는 페이지의 주소를 표시하고, 화면에 표시하지 않고 키를 읽습니다. `--open`은 페이지도 엽니다.                                                                                                                                                       |
| `--stdin`                     | 시크릿 관리자 등에서 파이프로 전달한 키 하나를 읽습니다.                                                                                                                                                                                                    |
| `--oauth`                     | `openrouter`에서만 사용할 수 있습니다. 키를 복사하지 않고 OpenRouter에서 새 키를 승인합니다.                                                                                                                                                                |
| `--local-form`                | 키를 붙여 넣을 페이지를 `127.0.0.1`에서 엽니다. 주소는 임의로 생성되며, 한 번만 제출할 수 있고 10분 후에 닫힙니다. AI 에이전트는 이 페이지의 키를 볼 수 없습니다. Linux에서 0.7.4보다 높은 버전을 사용하면 현재 사용자와 root만 이 페이지를 열 수 있습니다. |

터미널이나 페이지에서는 계정에 관한 진술을 직접 확인합니다. 다른 방법에서는 `--own-account`를 추가하세요. `--no-browser`는 주소를 출력만 하고 열지 않습니다.

OpenRouter에서는 새 키의 지출 한도와 만료일을 미리 제안할 수 있습니다.

```bash
delino-gateway account connect openrouter --name router --pool plans --oauth \
  --key-limit 20 --key-expiration 30-days
```

`--key-limit`와 `--key-expiration`은 OpenRouter 로그인에만 값을 설정합니다. 0.7.3보다 높은 버전에서는 다른 방법으로 키를 받으면 명령어가 이 옵션을 거부하고 아무것도 저장하지 않습니다.

원격 컴퓨터에서는 `--no-callback`을 추가하고 OpenRouter에 표시된 코드를 입력하세요.

### 여러 계정 연결 {#batch}

`--batch`는 표준 입력에서 한 서비스의 계정을 최대 64개까지 읽습니다. 먼저 모든 줄을 검사한 다음 각 계정을 따로 연결합니다.

```sh
delino-gateway account connect opencode-go --pool plans --batch --own-account < <accounts-file>
```

각 줄은 `<name>=<key>` 또는 JSON 객체입니다.

```text
go-1=<provider-key>
{"Name":"go-2","Secret":"<provider-key>","Tier":1,"Plan":{"Name":"Go"}}
```

파일은 보호된 위치에 만들고, 사용한 후에는 삭제하세요.

0.7.3보다 높은 버전에서는 명령어를 중단하면 더 이상 호출하지 않고, 남은 계정을 각각 `not_attempted` 코드와 함께 `failed`로 표시합니다.

## 풀 변경 {#pool}

콘솔에서는 **계정**을 열고 **풀 수정**을 선택합니다. CLI에서는 `pool.set`이 풀 전체를 교체합니다.

```bash
printf '%s\n' '{
  "Name": "plans",
  "Strategy": "reset_soonest",
  "Members": [{"Key": "go-1"}, {"Key": "go-2"}, {"Key": "router", "Tier": 1}],
  "Models": {"glm": ["glm-5.3", "hf:zai-org/GLM-5.3"]}
}' | delino-gateway rpc pool.set --input -
```

- **티어:** 게이트웨이는 낮은 티어의 어떤 계정도 응답할 수 없을 때만 더 높은 티어의 계정을 사용합니다. 낮은 티어를 다시 사용할 수 있게 되면 세션이 돌아옵니다. 기본값은 구독이 0, 토큰당 요금을 내는 계정이 1입니다.
- **모델:** 제공업체마다 같은 모델의 이름이 다를 수 있습니다. `Models`는 라우트에서 사용할 이름을 각 제공업체의 이름에 연결합니다. 계정은 해당 제공업체가 제공하는 첫 번째 이름을 사용합니다.
- **한도:** 풀 하나에 계정 64개와 `Models`의 이름 256개까지 넣을 수 있습니다. 티어는 0부터 100까지의 숫자입니다.

`Strategy`는 새 세션에 사용할 계정을 같은 티어 안에서 선택합니다.

| 전략                    | 콘솔 레이블        | 먼저 사용하는 계정                                                                                                                     |
| ----------------------- | ------------------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| `reset_soonest`(기본값) | **초기화 빠른 순** | 허용량이 남아 있고 [사용량 기간](#usage)이 가장 먼저 초기화되는 계정입니다. 사용량을 모두 쓴 기간이 있는 계정은 티어에서 마지막입니다. |
| `balanced`              | **균등 분배**      | 가장 오랫동안 사용하지 않은 계정입니다.                                                                                                |
| `ordered`               | **나열 순서**      | 목록의 첫 번째 계정입니다.                                                                                                             |

기존 [세션](/ko/guide/gateway/routing#sessions)은 계정이 응답할 수 있는 동안 그 계정에 유지됩니다. [폴백](/ko/guide/gateway/routing#fallback)과 [차단된 키](/ko/guide/gateway/routing#blocked-keys)는 다른 라우트와 똑같이 작동합니다. 한 계정의 모든 API 형식은 할당량과 차단 상태를 공유합니다.

계정 하나에 서비스의 기본 URL마다 하나씩 여러 제공업체가 있을 수 있습니다. 게이트웨이는 모델을 제공하고, 가상 키와 한도가 허용하며, 정상 상태인 첫 번째 제공업체를 사용합니다. 이 제공업체에서 오류가 발생하면 같은 계정의 다음 제공업체가 요청에 응답할 수 있습니다.

`Pool`이 있는 라우트에는 `Model`, `Priority`, `TimeoutSeconds`, `Context`, `Features`와 가격도 지정할 수 있습니다. `Provider`, `Key`, `Weight`, `KeyPriority`, `Region`, `Version`, `RetentionDays`는 지정할 수 없습니다. `LocalOnly` 별칭은 풀을 사용할 수 없습니다.

별칭 하나에 여러 사람의 풀을 넣을 수 있으며, 각자 본인의 풀만 사용합니다. 풀은 소유자만 만들거나 변경할 수 있습니다. 관리자는 풀을 삭제할 수 있습니다. [백업을 복원](/ko/guide/gateway/backup-upgrade#restore)해도 다른 사람의 풀은 현재 상태로 유지됩니다.

## 플랜과 사용량 확인 {#usage}

```bash
delino-gateway account list
delino-gateway account status go-1
```

콘솔의 **계정**에도 같은 데이터가 표시됩니다. 사용할 수 있는 계정, 다음 초기화 시각, 기간별 사용량, 요금 대비 사용량을 볼 수 있습니다.

| 상태                | 의미                                                                                                    |
| ------------------- | ------------------------------------------------------------------------------------------------------- |
| `active`            | 계정이 요청에 응답할 수 있습니다.                                                                       |
| `waiting_for_reset` | 제공업체의 한도가 `Until`에 표시된 시각에 끝납니다.                                                     |
| `exhausted`         | 허용량이 없으며 제공업체가 시각을 알려 주지 않았습니다. 게이트웨이는 `Until`에 다시 시도합니다.         |
| `reconnect_needed`  | 제공업체가 키를 거부했거나, 키가 만료되었거나, 계정을 다시 확인해야 합니다. [키를 교체](#manage)하세요. |
| `unknown`           | 아직 사용하지 않은 계정이며 제공업체의 보고도 없습니다.                                                 |

### 공식 기간과 추정 기간 {#windows}

사용량 기간은 5시간, 하루, 일주일 또는 한 달 동안 적용되는 플랜의 한도입니다.

- **공식:** OpenCode Go와 MiniMax M Plan의 경우 게이트웨이가 내 키로 제공업체가 문서로 공개한 사용량 API를 읽습니다. 계정을 사용하는 동안에는 5분마다, 그 외에는 30분마다 조회합니다. 남은 허용량이 없다고 보고되면 초기화될 때까지 그 계정을 사용하지 않습니다.
- **추정:** 다른 플랜의 경우 게이트웨이가 기간이 시작된 이후의 사용량을 정가로 합산해 `LimitUSD`와 비교합니다. 다른 도구에서 사용한 양은 알 수 없습니다. 추정값은 계정을 차단하지 않으며, 풀의 순서를 바꾸거나 알림을 발생시킬 뿐입니다. `LimitUSD`가 없으면 사용 비율을 알 수 없습니다.

### 플랜 정보 입력 {#plan}

요금과 사용량을 비교하려면 게이트웨이에 플랜과 갱신일이 필요합니다. `account connect`에 `--plan Go --renews 2027-01-15`를 추가하거나 나중에 플랜을 변경하세요. 이 호출에는 키가 필요하지 않습니다.

```bash
printf '%s\n' '{
  "Name": "go-1",
  "Provider": "opencode-go",
  "Plan": {"Name": "Go", "CycleStart": "2027-01-15T00:00:00Z"}
}' | delino-gateway rpc credential.set --input -
```

- `catalog.search`는 서비스의 알려진 플랜을 요금 및 기간과 함께 `Plans`에 표시합니다. 다른 플랜은 `--fee`를 사용하고, 청구 주기가 한 달보다 길면 `--cycle-months`도 사용하세요.
- `credential.set`에서는 `Windows`도 입력할 수 있습니다. 각 기간에는 `Kind`(`five_hour`, `daily`, `weekly` 또는 `monthly`)와 `Anchor`(`first_use`, `rolling`, `calendar` 또는 `cycle`)가 있으며 `LimitUSD`는 선택 사항입니다.
- `--key-expires`는 알림에 사용할 제공업체 키의 만료일을 저장합니다.

정가로 계산한 금액은 제공업체가 청구하는 금액이 아닙니다. Kimi Code처럼 정가가 없는 플랜은 `model.set`으로 가격을 설정할 때까지 금액이 표시되지 않습니다.

### 프로그램으로 데이터 읽기 {#data}

`account.usage`는 같은 데이터를 JSON으로 반환합니다. 다른 사람의 계정에서는 `Details`가 `null`입니다. 다른 사람의 풀에서는 `DepletedAt`이 `null`이며, 0.7.4보다 높은 버전에서는 `NextReset`도 `null`입니다.

```bash
delino-gateway rpc account.usage --json
```

| 필드                   | 의미                                                                                                                                                                                                                                                      |
| ---------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Details.ListValueUSD` | `Details.Since` 이후의 사용량을 정가로 계산한 금액입니다. 제공업체가 보고하는 청구 금액은 포함하지 않습니다. 정가가 있는 요청이 하나도 없으면 `null`입니다.                                                                                               |
| `Details.Ratio`        | `ListValueUSD`를 요금으로 나눈 값입니다.                                                                                                                                                                                                                  |
| `Details.ModelListAt`  | 제공업체가 현재 키에 대해 모델 목록을 마지막으로 반환한 시각입니다. 이 키로 받은 목록이 아직 없으면 `null`입니다.                                                                                                                                         |
| 풀의 `DepletedAt`      | 지금과 같은 속도로 계속 사용할 때 모든 계정의 허용량이 없어지는 시각입니다. 그 전에 사용 기간이 초기화되거나 차단된 계정이 복구되는 경우, 또는 데이터가 부족한 경우에는 `null`입니다. 이미 지난 시각이면 허용량이 벌써 없어졌을 가능성이 높다는 뜻입니다. |

## 알림 받기 {#alerts}

다음 규칙은 풀의 절반이 응답할 수 없을 때, 24시간 안에 허용량이 소진될 것으로 예상될 때, 키가 만료되기 7일 전, 갱신 3일 전에 알림을 기록합니다.

```bash
printf '%s\n' '{"Rules": [
  {"Name": "pool half down", "Kind": "pool", "Threshold": 50},
  {"Name": "pool runs out", "Kind": "pool", "Metric": "depletion", "Threshold": 24},
  {"Name": "keys", "Kind": "credential", "Threshold": 7},
  {"Name": "renewals", "Kind": "renewal", "Threshold": 3}
]}' | delino-gateway rpc monitor.configure --input -
```

`monitor.configure`는 모든 규칙과 공개 상태 항목을 교체합니다. 먼저 `monitor.get`으로 기존 설정을 확인하고, 기존 `Rules`와 `Publish` 항목도 입력에 넣으세요. `monitor.get`으로 알림을 읽거나 [웹훅](/ko/guide/gateway/monitoring#alerts)을 추가하세요. `credential` 종류의 규칙은 계정에 새 키가 필요할 때도 알림을 기록합니다.

## 키 교체 및 계정 제거 {#manage}

```bash
delino-gateway account reconnect go-1
delino-gateway account remove go-1
```

- `reconnect`는 키를 교체하고 차단을 해제하며, 풀과 플랜은 그대로 유지합니다. `--batch`를 제외하고 [키를 전달하는 방법](#key-input)이 같습니다. 콘솔에서는 **다시 연결**을 선택하세요.
- `remove`는 게이트웨이에서 키를 삭제하고 풀에서 계정을 제거합니다. 제공업체에서는 키가 계속 유효하므로 그곳에서도 삭제하세요.
- 비밀번호를 복구한 후에는 게이트웨이가 각 계정을 다시 확인하도록 요청합니다. `reconnect`를 `--own-account`와 함께 사용하세요.

## 다음 단계

- [코딩 에이전트 연결](/ko/guide/gateway/applications#coding-agents)에서는 Claude Code, Codex 또는 OpenCode에서 별칭을 사용하는 방법을 설명합니다.
- [AI 에이전트로 운영](/ko/guide/gateway/ai-agents)에서는 에이전트가 키를 보지 않고 계정을 연결하게 하는 방법을 설명합니다.
- [문제 해결](/ko/guide/gateway/troubleshooting#denied)에서는 계정이나 풀이 요청에 응답하지 않은 이유를 설명합니다.
