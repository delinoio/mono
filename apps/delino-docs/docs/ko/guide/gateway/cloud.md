# Gateway Cloud

Gateway Cloud는 Delino Gateway의 호스팅형 프리뷰입니다. 두 가지 모드가 있습니다.

- **호스팅형 추론:** Delino가 게이트웨이를 실행합니다. 애플리케이션은 `https://gateway.api.delino.io`로 요청을 보내며, 제공업체 키는 사용자가 직접 제공합니다.
- **하이브리드:** 직접 설치한 인스턴스가 요청을 처리합니다. 사용자는 Gateway Cloud에 인스턴스의 정책을 게시하고, Gateway Cloud는 인스턴스의 상태와 총사용량을 수신합니다.

모델 제공업체에 직접 요금을 지불합니다. 프리뷰 기간에는 Gateway Cloud에서 추가 요금을 부과하지 않으며, 결제 계정도 필요하지 않습니다.

## 시작하기 전에

- `delino-gateway` 버전 0.2.0 이상의 [아카이브 또는 이미지를 설치하세요](/ko/guide/gateway/installation). Gateway Cloud에는 웹 콘솔이 없습니다. `delino-gateway cloud` 명령을 사용합니다.
- Delino 계정이 필요합니다. [Delino Accounts](https://accounts.delino.io)에서 계정을 관리합니다.
- 프리뷰 액세스 권한을 부여한 관리자에게 로그인 엔드포인트와 애플리케이션 ID를 받으세요. 명령에는 이 값의 기본값이 없습니다.
- `jq`를 설치하세요. 예시는 Bash를 기준으로 합니다.

## 로그인 {#sign-in}

1. 두 값을 설정합니다.

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. 로그인을 시작합니다. 명령을 실행하면 웹 주소와 코드가 표시됩니다. 해당 주소를 열고 로그인한 다음 코드를 입력합니다.

   ```bash
   export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
   ```

명령은 토큰을 표준 출력에만 기록하므로 위 예시에서는 토큰이 화면에 표시되지 않습니다. 토큰의 유효 기간은 짧습니다. 명령 실행 시 `unauthenticated`가 표시되면 다시 로그인하세요. 작업을 마치면 `unset DELINO_GATEWAY_CLOUD_TOKEN`을 실행하세요.

## 호스팅형 추론 사용 {#hosted}

1. 워크스페이스 ID를 가져옵니다. 처음 호출하면 계정에 비공개 조직, 팀, 워크스페이스가 생성됩니다.

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. 모의 제공업체와 별칭을 추가합니다.

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
   ```

3. 가상 키를 발급하고 요청을 보냅니다.

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

실제 제공업체를 사용하려면 `cloud rpc`와 `--workspace`를 사용하여 [제공업체 및 키](/ko/guide/gateway/providers)의 안내를 따르세요. 키를 발급하기 전에 [한도](/ko/guide/gateway/policies)를 설정하세요. 애플리케이션에서 OpenAI SDK의 기본 URL은 `https://gateway.api.delino.io/v1`로, Anthropic 및 Google SDK의 기본 URL은 `https://gateway.api.delino.io`로 설정하세요.

CLI는 `cloud` 명령에 `DELINO_GATEWAY_WORKSPACE`, `DELINO_GATEWAY_TOKEN`, `DELINO_GATEWAY_URL`을 사용하지 않습니다. 항상 `--workspace`로 워크스페이스를 지정하세요.

### 직접 설치한 인스턴스와의 차이점 {#differences}

- 실제 제공업체는 키를 필수로 요구해야 하며, 기본 URL은 Delino가 승인한 HTTPS 출처여야 합니다. 다른 출처를 사용하면 `provider.set`이 `permission_denied` 오류와 함께 실패합니다. 기본적으로 승인된 출처는 `https://api.openai.com`입니다.
- `Secret`에 제공업체 키를 입력하세요. 비밀 저장소 참조는 사용할 수 없습니다.
- 팀, 워크스페이스, [서비스 토큰](#service-tokens)을 생성할 수 있지만, 사용자를 초대하거나 역할을 할당할 수는 없습니다.
- 백업 및 복원, 에이전트 실행, 예약된 키 교체, 웹훅, 공개 상태, 제공업체 명세서, OIDC 로그인 기능은 사용할 수 없습니다.
- `config.preview`, `config.apply`, `config.history`, `config.rollback`으로 전체 [워크스페이스 구성](/ko/guide/gateway/configuration)을 변경할 수 있습니다. 구성에 포함된 각 제공업체는 모의 제공업체이거나, 승인된 출처를 사용하고 키를 필수로 요구해야 합니다. `config.import`는 그 외의 엔드포인트를 제거하고 경고를 표시합니다.
- `Health.ProbeInterval`은 0이거나 1분 이상이어야 합니다. 상태 검사를 수행하지 않으면 [비정상 상태의 모델](/ko/guide/gateway/routing#health)이 복구되지 않습니다.
- 모니터링 규칙에 `Destination`을 지정할 수 없습니다. `monitor.get`으로 [기록된 알림](/ko/guide/gateway/monitoring#recorded-alerts)을 확인하고, `status.get`으로 제공업체의 상태를 확인하세요.

요청 세부 정보는 30일간 보관됩니다. 사용량 기록과 감사 항목은 365일간 보관됩니다.

### 프로그램에 전용 액세스 권한 부여 {#service-tokens}

`cloud login`으로 발급받은 토큰은 유효 기간이 짧습니다. AI 에이전트나 다른 프로그램에 사용할 서비스 토큰을 워크스페이스 하나에 대해 생성하세요. 프로그램에 필요한 권한만 선택하세요. 다음 예시에서 생성하는 토큰은 30일간 유효합니다.

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

macOS에서는 첫 번째 줄에 `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ`를 사용하세요.

`service.json` 파일에는 토큰이 들어 있습니다. `Token` 값을 프로그램의 비밀 관리자로 옮겨 `DELINO_GATEWAY_CLOUD_TOKEN`으로 저장한 다음 파일을 삭제하세요.

- `Scope`는 팀 또는 워크스페이스의 ID입니다. `ExpiresAt`은 선택 사항이며, 최대 365일 후까지 설정할 수 있습니다.
- `Permissions`에는 `view`, `use`, `manage`, `manage_keys`를 포함할 수 있습니다.
- 토큰은 `cloud rpc`에서만 작동합니다. 추론을 실행하거나, 하이브리드 인스턴스를 변경하거나, 팀, 워크스페이스 또는 다른 서비스 토큰을 생성할 수 없습니다.
- `identity.list`는 `Services`에 활성 서비스 계정을 표시합니다. 계정을 해지하려면 해당 계정의 `ID`를 지정하여 `service.revoke`를 사용하세요. 계정이 자체 사용을 위해 발급한 가상 키도 동시에 비활성화됩니다.

## 하이브리드 모드로 직접 설치한 인스턴스 관리 {#hybrid}

하이브리드 모드에서도 직접 설치한 인스턴스가 모든 요청을 처리하고 제공업체 키를 보관합니다. 인스턴스에서 Gateway Cloud로 연결을 시작하므로 인바운드 액세스는 필요하지 않습니다.

### 인스턴스 연결

1. 인스턴스에서 제공업체, 제공업체 키, 경로를 구성합니다. [로컬 관리 세션](/ko/guide/gateway/cli#session)은 `DELINO_GATEWAY_TOKEN`과 `DELINO_GATEWAY_WORKSPACE`에, 클라우드 토큰은 `DELINO_GATEWAY_CLOUD_TOKEN`에 유지합니다.
2. 인스턴스를 등록합니다. 이름은 사람이 식별하기 위한 것입니다.

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. 현재 구성을 첫 번째 버전으로 게시합니다. 문서는 워크스페이스마다 항목이 하나씩 있는 JSON 객체입니다. 처음 게시할 때의 예상 버전은 0입니다.

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   인스턴스에 구성된 워크스페이스가 여러 개라면 모두 같은 객체에 넣으세요. 게시하기 전에 이름, URL, 모의 응답에 비밀 정보나 고객 데이터가 포함되어 있지 않은지 확인하세요.

4. `registration`의 두 값을 인스턴스의 비밀 관리자로 옮깁니다. `.credentials.token`은 `HYBRID_TOKEN`으로, `.credentials.signingKey`는 `HYBRID_SIGNING_KEY`로 저장합니다. Gateway Cloud에서는 이 값을 다시 표시하지 않습니다. 그런 다음 `unset registration`을 실행합니다.
5. 인스턴스의 모든 프로세스에 `HYBRID`를 설정하고 인스턴스를 다시 시작합니다. `Validity`의 단위는 나노초이며, 아래 값은 5분에 해당합니다.

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. 연결을 확인합니다. `Serving`이 `true`여야 합니다.

   ```bash
   delino-gateway rpc hybrid.status
   ```

   콘솔의 **액세스**에 있는 **하이브리드** 탭에도 같은 데이터가 표시됩니다. 인스턴스 소유자만 이 데이터를 볼 수 있습니다.

### 정책 변경

1. 현재 버전과 정책을 확인합니다.

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. 전체 정책을 편집하고 현재 버전 번호를 지정하여 게시합니다.

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

인스턴스는 몇 초 내에 새 버전을 확인하고 적용합니다. 그사이에 다른 사람이 정책을 게시했다면 명령이 `failed_precondition` 오류와 함께 실패합니다. 정책을 다시 확인하세요.

하이브리드 모드가 활성화된 동안에는 인스턴스가 로컬에서 제공업체, 별칭, 정책, 구성을 변경하거나 복원을 수행하는 작업을 거부합니다. 제공업체 키, 가상 키, 역할은 로컬에 유지되며 변경할 수 있습니다.

Gateway Cloud에서는 제공업체를 추가하거나 변경할 수 없습니다. 게시된 정책의 제공업체는 인스턴스의 제공업체와 동일해야 합니다. 제공업체를 변경하려면 다음 단계를 따르세요.

1. 인스턴스에서 `HYBRID` 관련 설정 세 개를 제거하고 다시 시작합니다.
2. 로컬에서 제공업체를 변경합니다.
3. 새 구성을 게시합니다.
4. 설정을 복원하고 인스턴스를 다시 시작합니다.

### 연결 끊김

동기화에 성공할 때마다 정책의 유효 기간이 5분 또는 `Validity`에 지정된 기간 중 더 짧은 쪽으로 연장됩니다. 연결이 끊기면 인스턴스는 유효 기간이 끝날 때까지 마지막 정책을 계속 사용합니다. 이후에는 모든 요청을 상태 코드 403으로 거부하고, `GET /readyz`는 503을 반환합니다. 동기화에 성공하면 다시 작동합니다.

### 상태 및 사용량 확인

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

결과에는 마지막으로 보고된 상태, `reportedUnix`에 표시되는 보고 시각, 최대 168시간의 시간별 사용량이 포함됩니다. 상태가 오래된 정보일 수 있으므로 보고 시각을 확인하세요. 더 오래된 사용량을 확인하려면 인스턴스 ID 뒤에 반환된 시간대 중 가장 오래된 시간대의 시작 시각을 Unix 시간(초)으로 추가하세요.

보고서 전송이 여러 번 실패하면 인스턴스가 해당 보고서의 전송을 보류합니다. 문제를 해결한 다음 **하이브리드** 탭에서 **ID로 전송 재시도**를 사용하거나, `HeldIDs`의 `ID`를 지정하여 `hybrid.replay`를 사용하세요.

### Gateway Cloud가 수신하는 데이터 {#hybrid-data}

- 게시된 구성.
- 상태: 정책 버전, 마지막 동기화, 만료 시각, 요청 처리 가능 여부, 동기화 실패, 보류된 보고서 수.
- 인스턴스 전체의 시간별 사용량: 요청 수, 입력 토큰 수, 출력 토큰 수, 비용.

프롬프트, 응답, 제공업체 키, 가상 키 또는 개별 키나 고객별 사용량은 수신하지 않습니다.

### 연결 자격 증명 교체 또는 연결 해지

- `delino-gateway cloud rotate "$installation" --json`은 토큰과 서명 키를 교체합니다. 기존 값은 즉시 무효화되므로 현재 정책이 만료되기 전에 모든 프로세스에 새 값을 설정하세요.
- `delino-gateway cloud revoke "$installation"`은 등록을 영구적으로 해지합니다. 인스턴스는 최대 5분간 마지막 정책을 계속 사용할 수 있습니다. Gateway Cloud 없이 인스턴스를 사용하려면 `HYBRID` 관련 설정을 제거하고 다시 시작하세요. 마지막 정책은 로컬 구성으로 유지됩니다.

## 다음 단계

- [보안 및 데이터](/ko/guide/gateway/security)에서는 모든 모드의 데이터 저장 방식을 비교합니다.
- [명령 참조](/ko/guide/gateway/cli)에서는 클라우드 명령 목록을 확인할 수 있습니다.
