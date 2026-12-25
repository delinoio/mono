# 에이전트 실행

실행은 에이전트가 한 번 실행되는 동안 보내는 요청을 하나로 묶습니다. 실행에 한도를 설정하고, 하나의 트레이스에서 요청과 도구 호출을 확인하고, 하위 실행과 함께 중지할 수 있습니다.

게이트웨이는 에이전트 프로세스를 시작하거나 중지하지 않습니다. 실행에 속한 모델 요청만 제어합니다.

## 실행 시작

콘솔에서 **에이전트 실행**을 열고 **+ 실행 시작**을 선택합니다. CLI에서는 다음 명령을 사용합니다.

```bash
run="$(printf '%s\n' '{"KeyID":"<virtual-key-id>","Requests":200,"MicroUSD":5000000}' |
  delino-gateway rpc run.start --input - --json)"
run_id="$(printf '%s\n' "$run" | jq -er '.ID')"
```

| 필드                             | 의미                                                                              |
| -------------------------------- | --------------------------------------------------------------------------------- |
| `KeyID`                          | 실행에 사용할 가상 키입니다. 키를 소유하거나 `manage` 권한이 있어야 합니다.       |
| `ParentID`                       | 이 실행을 시작한 상위 실행입니다. 사용량은 상위 실행의 한도에도 반영됩니다.       |
| `Runtime`                        | 중지 알림을 받을 등록된 [웹훅](/ko/guide/gateway/settings#webhooks)의 이름입니다. |
| `Requests`, `Tokens`, `MicroUSD` | 실행 한도입니다. 값이 0이거나 필드를 생략하면 한도가 없습니다.                    |

`use` 권한이 필요합니다.

## 실행에 속한 요청 보내기

각 요청의 `X-Delino-Gateway-Run` 헤더에 실행 ID를 넣어 보냅니다.

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H "X-Delino-Gateway-Run: $run_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

이 헤더가 없는 요청은 실행에 속하지 않습니다. 에이전트가 지정된 실행에서만 작업할 수 있도록 하려면 `RunID`가 설정된 [임시 키](/ko/guide/gateway/virtual-keys#ephemeral)를 에이전트에 제공합니다.

```bash
printf '%s\n' "{\"KeyID\":\"<virtual-key-id>\",\"RunID\":\"$run_id\",\"ExpiresAt\":\"2027-01-15T04:00:00Z\"}" |
  delino-gateway rpc key.derive --input - --json
```

이 키는 해당 실행의 헤더가 있을 때만 작동합니다. 헤더가 없으면 요청에 상태 코드 401이 반환됩니다.

## 도구 호출 기록

게이트웨이는 모델이 제안한 도구 호출은 볼 수 있지만 실제 실행 여부는 알 수 없습니다. 도구를 실행하는 프로그램에서 각 호출의 결과를 보고할 수 있습니다.

```bash
printf '%s\n' '{
  "RunID": "<run-id>",
  "RequestID": "<request-id>",
  "CallID": "call-1",
  "Name": "read_file",
  "DurationMS": 12,
  "Outcome": "success"
}' | delino-gateway rpc tool.record --input -
```

- `RequestID`는 실행에 속한 요청의 `X-Request-ID`입니다.
- `Outcome`은 `success`, `failed` 또는 `blocked`입니다. `blocked`인 경우 호출을 차단한 `Rule`도 함께 보냅니다.
- 각 요청에서 동일한 호출 ID는 한 번만 보고할 수 있습니다.
- 인수나 결과 데이터는 보내지 마세요. 게이트웨이에는 이를 위한 필드가 없습니다.

## 트레이스 확인

**에이전트 실행**에서 실행을 선택합니다. 트레이스에는 실행 트리, 요청·시도·폴백의 타임라인, 보고된 도구 호출이 표시됩니다. CLI에서는 `run.list`를 사용하고, `run.get`에는 `RunID`를 지정합니다. 결과에는 해당 실행과 하위 실행의 사용량도 포함됩니다.

## 실행 중지 {#stop}

1. 트레이스에서 **실행 중지**를 선택합니다. CLI를 사용하려면 `manage` 권한이 필요합니다.

   ```bash
   printf '%s\n' '{"RunID":"<run-id>"}' | delino-gateway rpc run.stop --input -
   ```

2. 게이트웨이는 해당 실행과 모든 하위 실행을 중지합니다. 새 요청은 상태 코드 401로 거부하고, 대기 중인 요청은 제거하고, 진행 중인 요청은 취소하고, 해당 실행들의 임시 키는 폐기합니다. 등록된 각 런타임에 `run.stop` 알림을 보냅니다.
3. 에이전트 프로세스가 종료되었는지 확인합니다. 게이트웨이는 이를 확인할 수 없습니다.
4. **종료 확인**을 선택하거나 `run.confirm`을 사용합니다. 그러면 실행에 **종료 확인됨**이 표시됩니다.

중지한 실행은 다시 시작할 수 없습니다. 결과의 `NotificationFailures`에 실행이 포함되어 있으면 해당 실행의 웹훅이 등록되지 않은 것이므로 런타임을 직접 중지해야 합니다. 취소된 요청에도 비용이 발생할 수 있습니다. [비용이 확정되지 않은 요청 정산](/ko/guide/gateway/usage#settle)을 참고하세요.

## 다음 단계

- [사용량 및 비용](/ko/guide/gateway/usage)에서는 실행별로 비용을 집계합니다.
- [요청 및 모니터링](/ko/guide/gateway/monitoring)에서는 웹훅을 설명합니다.
- [AI 에이전트로 운영](/ko/guide/gateway/ai-agents)에서는 에이전트가 게이트웨이 자체를 관리하게 합니다.
