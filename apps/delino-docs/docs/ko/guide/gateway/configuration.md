# 워크스페이스 구성

워크스페이스의 모든 제공업체, 별칭, 정책은 구성 문서 하나에 들어 있습니다. 이 문서를 YAML로 내보내고, 변경 사항을 적용하기 전에 검토하고, 이전 리비전으로 되돌릴 수 있습니다. 일부 설정은 이 문서에서만 지정할 수 있습니다.

이 문서에는 시크릿이 없습니다. 제공업체 키와 가상 키는 문서에 포함되지 않습니다.

## 콘솔에서 구성 변경하기

1. **구성**을 엽니다. **선언형 워크스페이스 YAML** 카드에 현재 문서가 표시됩니다. **YAML 복사**를 선택하고 편집기에서 텍스트를 수정합니다.
2. **YAML 미리보기**를 선택하고 텍스트를 붙여 넣은 다음 **YAML 미리보기**를 다시 선택합니다. 게이트웨이가 문서를 검사하고 변경된 경로를 나열합니다.
3. 모든 경로를 검토합니다. 그런 다음 **리비전 적용**을 선택합니다.

구성을 적용하거나 롤백하려면 `manage`와 `manage_keys` 권한이 필요합니다.

**경고:** YAML은 구성 전체를 교체합니다. 텍스트에 포함되지 않은 제공업체나 별칭은 삭제됩니다.

## CLI로 구성 변경하기

`jq`가 필요합니다. JSON은 유효한 YAML이므로 `config.get`의 출력을 직접 편집할 수 있습니다.

1. 현재 구성을 저장하고 파일을 편집합니다.

   ```bash
   delino-gateway rpc config.get --json | jq . > workspace.yaml
   ```

2. 변경 사항을 미리 봅니다.

   ```bash
   preview="$(jq -Rs '{YAML: .}' < workspace.yaml |
     delino-gateway rpc config.preview --input - --json)"
   printf '%s\n' "$preview" | jq '.Changes'
   ```

3. 미리보기에서 받은 확인 값으로 같은 파일을 적용합니다.

   ```bash
   confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
   jq -Rs --arg confirm "$confirmation" '{YAML: ., Confirmation: $confirm}' < workspace.yaml |
     delino-gateway rpc config.apply --input -
   ```

미리보기 이후에 파일이나 현재 적용된 구성이 변경되면 게이트웨이는 `failed_precondition` 코드와 함께 확인 값을 거부합니다. 미리보기를 다시 실행하세요.

## 예시

다음 문서에는 모의 제공업체 1개, 별칭 1개, 일일 예산 10달러(USD), 대기열이 설정되어 있습니다.

```yaml
Providers:
  demo:
    Name: demo
    Mock: true
Aliases:
  coding:
    Name: coding
    Routes:
      - Provider: demo
        Model: demo-v1
        Context: 8192
        Free: true
DefaultAlias: coding
Policy:
  Limits:
    RPM: 60
    Concurrency: 4
    Windows:
      - Period: daily
        Amount: 10000000
        Reset: "00:00"
        TimeZone: UTC
        Action: block
        Thresholds: [80, 100]
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
```

문서에는 다음 규칙이 적용됩니다.

- 문서는 최대 1MiB 크기의 단일 YAML 매핑이어야 하며, 앵커, YAML 별칭, 사용자 지정 태그 또는 중복 이름을 포함할 수 없습니다.
- 제공업체나 별칭의 `Name`은 문서에서의 키와 같아야 합니다.
- 알 수 없는 필드와 `api_key`처럼 이름이 시크릿을 뜻하는 필드는 허용되지 않습니다.
- 제공업체 키가 있는 제공업체는 삭제하거나 `BaseURL`을 변경할 수 없습니다. 먼저 키를 폐기하세요.

## 워크스페이스 설정 {#settings}

| 설정                           | 기본값  | 의미                                                                                                                                                                |
| ------------------------------ | ------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Providers`                    | 없음    | 이름별 [제공업체](/ko/guide/gateway/providers#fields)입니다.                                                                                                        |
| `Aliases`                      | 없음    | 이름별 [별칭](/ko/guide/gateway/routing#route-fields)입니다.                                                                                                        |
| `Pools`                        | 없음    | 이름별 [본인 계정 풀](/ko/guide/gateway/account-pools#pool)입니다. 다른 사람의 풀은 추가하거나 변경할 수 없습니다.                                                  |
| `DefaultAlias`                 | 없음    | [모델을 지정하지 않은 요청](/ko/guide/gateway/inference-api#model)에 사용할 별칭입니다.                                                                             |
| `Policy`                       | 없음    | 워크스페이스 [정책](/ko/guide/gateway/policies)입니다.                                                                                                              |
| `Keys`, `Customers`            | 없음    | 가상 키 ID별 정책과 고객 ID별 정책입니다.                                                                                                                           |
| `Queue`                        | 꺼짐    | 동시성 제한을 초과한 요청을 위한 [대기열](/ko/guide/gateway/policies#queue)입니다.                                                                                  |
| `Health.Failures`              | 3       | 모델을 [비정상 상태](/ko/guide/gateway/routing#health)로 전환하는 연속 실패 횟수입니다.                                                                             |
| `Health.Recoveries`            | 1       | 모델을 다시 정상 상태로 전환하는 연속 성공 횟수입니다.                                                                                                              |
| `Health.ProbeInterval`         | 0(꺼짐) | 프로브 간격입니다. 단위는 나노초입니다.                                                                                                                             |
| `Health.KeyCooldown`           | 1분     | [제공업체 키 차단](/ko/guide/gateway/routing#blocked-keys)과 [비정상 모델 대기 시간](/ko/guide/gateway/routing#health)의 기본 지속 시간입니다. 단위는 나노초입니다. |
| `TimeoutSeconds`               | 120     | 모든 시도를 포함한 요청의 제한 시간입니다. 각 라우트에도 [별도의 제한](/ko/guide/gateway/inference-api#limits)이 있습니다.                                          |
| `FirstSeconds`                 | 0(꺼짐) | 각 시도에서 첫 출력이 나올 때까지 허용되는 최대 시간입니다.                                                                                                         |
| `IdleSeconds`                  | 0(꺼짐) | 스트림에서 연속된 두 출력 사이에 허용되는 최대 시간입니다.                                                                                                          |
| `StoreResults`, `CacheSeconds` | 꺼짐    | [결과 캐시](#cache)입니다.                                                                                                                                          |
| `ResourceSeconds`              | 0(꺼짐) | [파일, 배치, 동영상 및 저장된 응답](/ko/guide/gateway/inference-api#resources)에 접근할 수 있는 최대 시간입니다.                                                    |
| `ShadowAlias`, `ShadowPercent` | 꺼짐    | [섀도 트래픽](#shadow)입니다.                                                                                                                                       |
| `AllowUnknownPrice`            | `false` | 가격이 없는 라우트를 허용합니다. 이러한 요청은 [정산](/ko/guide/gateway/usage#settle)하기 전까지 예산에 반영되지 않습니다.                                          |

콘솔과 CLI에는 `DefaultAlias`, `Queue`, `Health`, 시간 제한, 캐시, 섀도 트래픽을 설정하는 다른 방법이 없습니다. 이 문서에서 설정하세요.

## 기록 및 롤백 {#rollback}

`config.apply`를 실행하거나 롤백할 때마다 리비전이 하나씩 추가됩니다. 콘솔 양식이나 `alias.set` 같은 작업으로 변경하면 추가되지 않습니다. 전체 기록이 필요하면 모든 변경을 문서로 하세요.

콘솔에서 **리비전 및 롤백** 탭을 열고 원하는 리비전의 행에서 **롤백 미리보기**를 선택한 다음 변경 사항을 검토하고 **구성 롤백**을 선택합니다. CLI에서는 다음 명령을 사용합니다.

```bash
delino-gateway rpc config.history --json | jq '.[] | {Version, AppliedAt}'
preview="$(printf '%s\n' '{"Version":1}' |
  delino-gateway rpc config.rollback --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'
printf '%s\n' "$preview" | jq '{Version: 1, Confirmation}' |
  delino-gateway rpc config.rollback --input -
```

롤백하면 이전 내용을 담은 새 리비전이 추가됩니다. 이전 구성에 필요한 제공업체 키가 폐기된 경우처럼 이전 내용을 더 이상 적용할 수 없으면 롤백이 실패합니다.

## LiteLLM에서 가져오기 {#litellm}

게이트웨이는 LiteLLM 구성의 모델 목록을 읽고 라우트를 제안할 수 있습니다. 아무것도 변경하지는 않습니다.

1. LiteLLM 파일의 복사본을 만들고 시크릿을 제거합니다.
2. **구성**에서 **가져오기 및 백업** 탭을 열고 **LiteLLM 가져오기 검토**를 선택합니다. CLI에서는 다음 명령을 사용합니다.

   ```bash
   jq -Rs '{YAML: .}' < config.yaml |
     delino-gateway rpc config.import --input - --json
   ```

3. `Routes`와 `Warnings`를 검토합니다. 가져오기 기능은 `model_name`, `model`, `api_base`, `custom_llm_provider`, `fallbacks`를 읽습니다. 다른 설정은 보고만 하고 변환하지 않습니다.
4. 제공업체, 제공업체 키, 가격을 추가합니다. 그런 다음 별칭을 연결합니다.

## 결과 캐시 {#cache}

캐시는 제공업체를 호출하지 않고 똑같은 요청에 응답할 수 있습니다. 응답을 저장하므로 기본적으로 꺼져 있습니다. 저장된 데이터는 설치 키로 암호화됩니다.

1. 워크스페이스 구성에서 `StoreResults: true`로 설정하고 `CacheSeconds`에 양수를 지정합니다.
2. 캐시를 사용할 수 있는 각 라우트에 `Version`을 설정합니다.

다음 조건을 모두 충족하는 경우에만 응답이 저장됩니다.

- 작업이 `/v1/chat/completions` 또는 `/v1/embeddings`이며 스트리밍을 사용하지 않습니다.
- 요청이 성공했으며 섀도 요청이 아닙니다.

캐시가 적중하려면 본문, 가상 키, 고객, 실행, 레이블, 라우트가 모두 같고 구성이 변경되지 않아야 합니다. 캐시 적중 시 응답에 `X-Delino-Gateway-Cache: hit` 헤더가 포함됩니다. 비용은 들지 않지만 한도에는 요청 1건으로 반영됩니다.

구성이 변경될 때마다 캐시가 지워집니다. 수동으로 지우려면 **정책**에서 **캐시 지우기**를 선택하거나 `cache.invalidate`를 사용합니다.

## 섀도 트래픽 {#shadow}

섀도 트래픽은 실제 입력으로 모델을 비교하기 위해 일부 요청의 복사본을 두 번째 별칭으로 보냅니다. 애플리케이션은 첫 번째 별칭의 응답만 받습니다.

```yaml
ShadowAlias: candidate
ShadowPercent: 5
```

**경고:** 섀도 요청은 실제 요청입니다. 제공업체가 요금을 청구하며, 가상 키와 워크스페이스의 한도에도 반영됩니다. 두 번째 제공업체가 사용자의 입력을 볼 수 있습니다.

게이트웨이는 도구, 이미지, 웹 검색 또는 저장된 응답을 사용하지 않는 `/v1/chat/completions` 텍스트 채팅만 복사합니다. 두 별칭은 모두 실제 별칭이거나 모두 모의 별칭이어야 합니다.

결과를 비교하려면 **요청**을 열고 **섀도 비교**를 선택하거나 `shadow.compare`를 사용합니다. `From`과 `To` 시각은 선택 사항입니다. 결과에는 두 그룹의 요청 수, 성공률, 평균 소요 시간, 토큰 수, 비용이 포함됩니다. 답변의 품질은 평가하지 않으며 섀도 답변은 저장되지 않습니다.

## 다음 단계

- [백업 및 업그레이드](/ko/guide/gateway/backup-upgrade)에서는 구성을 사용량과 함께 저장하는 방법을 설명합니다.
