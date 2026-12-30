# 요청 및 모니터링

게이트웨이는 각 요청의 처리 방식, 각 모델의 상태, 모든 관리 작업을 기록합니다. 내 시스템으로 알림을 보낼 수도 있습니다. 이 기록에 요청 텍스트는 절대 저장하지 않습니다.

## 요청 살펴보기

콘솔에서 **요청**을 엽니다. 목록에는 **전체**, **실패**, **미정산**, **캐시됨** 필터가 있습니다. 요청을 선택하면 각 시도를 확인할 수 있습니다. 애플리케이션 로그에서 찾은 요청을 열려면 **ID로 찾기**를 선택하고 그 요청의 `X-Request-ID`를 입력합니다.

CLI를 사용하는 경우:

```bash
printf '%s\n' '{"ID":"<request-id>"}' |
  delino-gateway rpc request.get --input - --json
```

| 필드                         | 의미                                                                                              |
| ---------------------------- | ------------------------------------------------------------------------------------------------- |
| `Alias`, `Provider`, `Model` | 요청한 이름과 선택된 라우트입니다.                                                                |
| `Status`                     | 다음 표를 참고하세요.                                                                             |
| `Attempts`                   | 각 시도의 제공업체 키, 상태, 코드, 소요 시간, 다음 제공업체입니다.                                |
| `Attempts[].Reason`          | 라우트가 선택된 이유로, `eligible`, `session` 또는 라우팅 규칙 이름입니다.                        |
| `Events`                     | 내용을 마스킹하거나 차단한 콘텐츠·도구 규칙입니다.                                                |
| `Estimated`, `MicroUSD`      | 예상 비용과 정산된 비용으로, 단위는 마이크로 USD입니다.                                           |
| `FirstMS`, `DurationMS`      | 첫 출력까지 걸린 시간과 총 소요 시간입니다.                                                       |
| `Hit`, `Shadow`, `Mock`      | 각각 캐시에서 응답을 가져왔는지, 요청이 섀도 복사본인지, 제공업체가 모의 제공업체인지 나타냅니다. |

| 상태                   | 의미                                                                     |
| ---------------------- | ------------------------------------------------------------------------ |
| `queued`, `running`    | 요청이 처리 용량을 기다리거나 실행 중입니다.                             |
| `completed`            | 제공업체가 응답했습니다.                                                 |
| `failed`               | 허용된 모든 시도가 실패했습니다.                                         |
| `denied`               | 게이트웨이가 요청을 거부했습니다. 어떤 제공업체에도 전달되지 않았습니다. |
| `cancelled`, `expired` | 대기열의 요청이 한 번도 시도되지 않고 끝났습니다.                        |
| `uncertain`            | 결과를 알 수 없습니다. [정산하세요](/ko/guide/gateway/usage#settle).     |
| `reconciled`           | 누군가 결과가 불확실한 요청을 정산했습니다.                              |

거부된 요청에는 각 라우트의 거부 이유가 표시되지 않습니다. 이유를 확인하려면 같은 요청을 [시뮬레이션](/ko/guide/gateway/routing#simulate)하세요. 알 수 없는 가상 키를 사용하거나 형식이 잘못된 요청은 목록에 표시되지 않습니다.

## 모델 상태 모니터링

**상태**를 엽니다. **서비스 상태** 탭에는 지난 30일 동안 실제 트래픽이 있었던 제공업체와 모델별로 한 행씩, 일별 가용성과 장애 내역이 표시됩니다. CLI에서는 `status.get`을 사용합니다.

| 상태       | 의미                                              |
| ---------- | ------------------------------------------------- |
| `healthy`  | 마지막 요청이 성공했습니다.                       |
| `degraded` | 마지막 요청이 실패했습니다. 장애가 진행 중입니다. |
| `stale`    | 지난 1시간 동안 요청이 없었습니다.                |

여기서는 서버 오류, 연결 끊김, 시간 초과만 실패로 집계합니다. 요청 거부나 제공업체 키 문제는 실패로 집계하지 않습니다.

**상태** 페이지는 실제 요청의 결과를 보여 줍니다. 게이트웨이가 라우트 사용을 중단할지는 다른 규칙으로 결정합니다. [상태 및 복구](/ko/guide/gateway/routing#health)를 참고하세요. 그 상태는 **제공업체**에서 확인할 수 있습니다.

## 웹훅으로 알림 보내기 {#alerts}

1. 운영자가 [`WEBHOOKS` 설정](/ko/guide/gateway/settings#webhooks)에 대상을 등록합니다.
2. **상태**에서 **+ 모니터링 구성**을 선택하고 규칙을 JSON으로 입력합니다. CLI를 사용하는 경우:

   ```bash
   printf '%s\n' '{
     "Rules": [
       {"Name": "budget 80", "Kind": "budget", "Threshold": 80, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "provider down", "Kind": "incident", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "retirement", "Kind": "retirement", "Threshold": 30, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "cost spike", "Kind": "anomaly", "Dimension": "key", "Metric": "cost", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5}
     ],
     "Publish": []
   }' | delino-gateway rpc monitor.configure --input -
   ```

이 작업은 모든 규칙과 공개 상태 항목을 교체합니다. 먼저 `monitor.get`으로 기존 설정을 확인하세요. `manage` 권한이 필요합니다.

| 종류         | `Threshold`                                                                                                                           |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------- |
| `budget`     | 예산의 백분율로, 최대 100입니다. 각 예산과 예산 기간에 적용됩니다.                                                                    |
| `incident`   | 모델의 연속 실패 횟수입니다. 규칙은 장애마다 이벤트를 하나씩 보냅니다.                                                                |
| `retirement` | 별칭에서 사용하는 모델의 지원 종료일까지 남은 일수입니다.                                                                             |
| `anomaly`    | 1보다 큰 배수입니다. 현재 시간대를 지난 4주의 같은 시간대와 비교합니다.                                                               |
| `pool`       | 풀에서 응답할 수 없는 계정의 비율(%)입니다. `"Metric": "depletion"`을 사용하면 풀의 허용량이 소진되기까지 남은 시간(시간 단위)입니다. |
| `credential` | 제공업체 키가 만료되기까지 남은 일수입니다. 계정에 새 키가 필요할 때도 이벤트를 보냅니다.                                             |
| `renewal`    | 청구 주기가 끝나기까지 남은 일수입니다. 주기마다 이벤트를 하나 보냅니다.                                                              |

`anomaly`에는 `Dimension`(`workspace`, `key`, `provider` 또는 `model`)과 `Metric`(`requests`, `tokens`, `cost` 또는 `error_rate`)도 설정합니다. 이전 주의 데이터가 없으면 규칙은 알림을 보내지 않습니다.

`pool`, `credential`, `renewal` 종류는 [본인 계정](/ko/guide/gateway/account-pools#alerts)을 감시합니다. 0.4.0보다 높은 버전이 필요합니다.

### 웹훅 수신하기 {#receive}

게이트웨이는 JSON 본문을 포함한 HTTPS `POST` 요청을 보냅니다.

```json
{
  "ID": "01a2ab43-7825-7079-844b-a0188f3db9b6",
  "Workspace": "<workspace-id>",
  "Scope": "openai/<upstream-model>",
  "Rule": {
    "Name": "provider down",
    "Kind": "incident",
    "Dimension": "",
    "Metric": "",
    "Threshold": 3,
    "Destination": "ops",
    "MaxAttempts": 5
  },
  "Start": "2027-01-15T03:04:05Z",
  "Baseline": 0,
  "Observed": 3
}
```

- `X-Delino-Gateway-Signature`는 `sha256=` 뒤에 원본 본문을 웹훅의 시크릿으로 계산한 HMAC-SHA256 값을 16진수로 붙인 것입니다. 본문을 파싱하거나 사용하기 전에 원본 본문에 대해 이 서명을 검증하세요.
- 서명 검증이 끝난 후에는 서명된 본문의 `ID` 필드를 기준으로 전송을 중복 제거하세요. `X-Delino-Gateway-Event-ID` 헤더에는 라우팅과 로그를 위해 같은 값이 담기지만, 이 헤더는 서명에 포함되지 않습니다. 중복 제거 키로 이 헤더를 사용하지 마세요.
- 10초 이내에 200~299 범위의 상태 코드로 응답하세요. 게이트웨이는 리디렉션을 따르지 않습니다.

전송에 실패하면 게이트웨이는 1초, 2초, 4초와 같이 대기 시간을 늘려 가며 재시도합니다. 시도 횟수가 `MaxAttempts`에 도달하면 이벤트를 보류합니다. 같은 ID로 다시 보내려면 **상태**에서 **알림 규칙 및 Webhook**을 열고 **이벤트 ID로 재시도**를 선택하거나 `monitor.replay`에 `ID`를 지정합니다.

0.6.4보다 높은 버전에서는 게이트웨이가 보류한 이벤트를 30일 동안 보관합니다. 그 후에는 이벤트를 삭제하며, 다시 전송할 수 없습니다. `monitor.get`의 `Discarded` 필드에 이러한 이벤트 수가 집계됩니다.

### 웹훅 없이 알림 기록하기 {#recorded-alerts}

규칙의 알림을 게이트웨이에 보관하려면 `Destination`과 `MaxAttempts`를 생략합니다. 그러면 게이트웨이는 이 규칙으로 외부 호출을 하지 않습니다. 0.3.0 이상 버전이 필요합니다.

```bash
printf '%s\n' '{"Rules":[{"Name":"budget","Kind":"budget","Threshold":80}]}' |
  delino-gateway rpc monitor.configure --input -
```

알림은 `monitor.get`의 `Alerts` 필드에서 확인합니다. 게이트웨이는 알림을 30일 동안 보관하며, 워크스페이스별로 최신 알림을 최대 1,000개까지 보관합니다. 콘솔에는 이 알림이 표시되지 않습니다.

## 상태 공개하기 {#public-status}

`GET /status`는 공개한 항목만 인증 없이 보여 줍니다. 기본적으로 목록은 비어 있습니다. 모니터링 구성에서 모델별로 항목을 하나씩 추가합니다.

```json
{
  "Provider": "openai",
  "Model": "<upstream-model>",
  "Label": "Chat",
  "Fields": ["health", "availability", "incidents", "updated"]
}
```

응답에는 레이블과 선택한 필드가 포함됩니다. 레이블에 내부용 이름을 사용하지 마세요.

0.7.4보다 높은 버전에서는 일별 `availability` 백분율을 소수점 둘째 자리까지 내림합니다.

0.6.4보다 높은 버전에서는 다른 워크스페이스가 이미 게시한 `Label`을 새로 지정하면 `monitor.configure`가 거부합니다.

## 메트릭 및 트레이스 수집하기 {#metrics}

- `GET /metrics`는 Prometheus 형식으로 카운터를 반환합니다. 각 게이트웨이 프로세스가 시작된 시점부터 집계하므로 프로세스별로 수집하세요.

  | 메트릭                                          | 의미                                 |
  | ----------------------------------------------- | ------------------------------------ |
  | `delino_gateway_requests_total`                 | 완료된 요청 수입니다.                |
  | `delino_gateway_errors_total`                   | 완료된 요청 중 실패한 요청 수입니다. |
  | `delino_gateway_request_duration_seconds_total` | 요청 소요 시간의 합계입니다.         |

  `traffic` 레이블의 값은 `live` 또는 `mock`입니다. 워크스페이스, 키, 모델 레이블은 없습니다.

- 요청마다 트레이스 스팬을 하나씩 내보내려면 [OTLP 엔드포인트](/ko/guide/gateway/settings#telemetry)를 설정합니다. 스팬에는 요청 ID가 포함되며 서비스 이름은 `delino-gateway`입니다.
- 서버는 각 요청과 관리 작업마다 한 줄씩 표준 오류에 로그를 기록합니다. 각 줄에는 요청 ID와 코드가 포함되며, 내용이나 자격 증명은 포함되지 않습니다.

`/metrics`에는 인증이 필요하지 않습니다. 공용 네트워크에 노출하지 마세요.

## 다음 단계

- [사용량 및 비용](/ko/guide/gateway/usage)에서는 금액을 설명합니다.
- [문제 해결](/ko/guide/gateway/troubleshooting)에서는 오류 코드를 설명합니다.
