# Gateway Cloud

Gateway Cloud는 Delino Gateway의 호스팅 프리뷰 서비스입니다. 두 가지 모드가 있습니다.

- **호스팅 추론:** Delino가 게이트웨이를 운영합니다. 애플리케이션은 `https://gateway.api.delino.io`로 요청을 보내며, 제공업체 키는 직접 등록합니다.
- **Hybrid:** 자체 설치 환경이 요청을 처리합니다. Gateway Cloud에 정책을 게시하면 Gateway Cloud가 상태와 총사용량을 받습니다.

모델 제공업체에 요금을 직접 지불합니다. 호스팅 추론에서는 Gateway Cloud도 성공한 모델 요청당 0.1크레딧을 부과합니다. 따라서 제공업체에 요청을 보내기 전에 [결제 계정을 연결하세요](/ko/guide/accounts-billing#set-up-billing). 모의 요청과 Hybrid에는 요금이 부과되지 않습니다.

[Delino 계정](/ko/guide/accounts-billing/account)이 필요합니다.

## 웹 콘솔 사용 {#console}

1. [Delino Console](https://console.delino.io)에 로그인하세요. 개인 조직이 자동으로 생성됩니다. [Gateway Cloud](https://console.delino.io/products/gateway)를 열면 개인 조직의 **개요**가 표시됩니다. 팀에서 작업하려면 Delino Console에서 팀 조직을 먼저 선택한 다음 그 조직에서 Gateway Cloud를 여세요. Gateway Cloud를 열어도 워크스페이스는 생기지 않으므로, 먼저 Gateway 관리자가 **접근**에서 팀을 만들면 해당 팀의 `Default` 워크스페이스가 함께 생성됩니다.
2. 제공업체, 제공업체 키, 별칭을 추가합니다. [Gateway Cloud에서 지원하지 않는 기능](#differences)을 제외하면 자체 설치 환경의 콘솔과 같은 페이지입니다.
3. 가상 키를 발급합니다. **개요**에 SDK용 기본 URL이 표시됩니다.
4. 본인 구독을 여러 개 사용하려면 **계정**을 엽니다. **모델**에는 결정을 기다리는 큰 가격 변경이 표시됩니다.

**설치 환경** 페이지에서 [Hybrid](#hybrid)용 설치 환경을 등록하고 관리합니다.

콘솔에는 아직 **상태**와 **구성** 페이지가 없으며, 서비스 토큰을 만들 수 없습니다. 알림, 감사 로그, [워크스페이스 구성](/ko/guide/gateway/configuration), [서비스 토큰](#service-tokens)은 명령줄 도구를 사용하세요.

다음 섹션에서는 같은 작업을 명령어로 하는 방법을 설명합니다.

## 명령어 사용 준비 {#before-you-start}

- `delino-gateway` 버전 0.7.0 이상의 [압축 파일 또는 이미지를 설치합니다](/ko/guide/gateway/installation).
- 접근 권한을 준 관리자에게 프리뷰용 로그인 엔드포인트와 애플리케이션 ID를 받습니다. 명령어에는 이 값의 기본값이 없습니다.
- `jq`를 설치합니다. 예제는 Bash를 기준으로 합니다.

## 명령어로 로그인 {#sign-in}

1. Gateway Cloud 로그인 설정과 조직 ID를 지정하세요.

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_CLOUD_ORGANIZATION_ID=<organization-id>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. 로그인을 시작합니다. 명령어를 실행하면 웹 주소와 코드가 표시됩니다. 해당 주소를 열고 로그인한 다음 코드를 입력합니다.

   ```bash
   delino-gateway cloud login --save
   delino-gateway cloud whoami
   ```

이 명령어는 이후 `cloud` 명령어에서 사용할 [로그인 정보를 저장](/ko/guide/gateway/cli#saved-login)하고 첫 번째 워크스페이스도 저장합니다. 액세스 토큰은 자동으로 갱신됩니다. 로그인 정보를 폐기하고 삭제하려면 `delino-gateway cloud logout`을 실행합니다.

이전 버전이 운영 체제 키체인에 저장한 로그인 정보는 0.7.4보다 높은 버전에서 갱신할 수 없습니다. 업그레이드한 다음 `delino-gateway cloud login --save`를 다시 실행하세요.

대신 현재 터미널에서만 토큰을 보관하려면 다음 명령어를 사용합니다.

```bash
export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
```

이 토큰의 유효 기간은 짧습니다. 명령어를 실행했을 때 `unauthenticated`가 표시되면 다시 로그인합니다. 작업을 마치면 `unset DELINO_GATEWAY_CLOUD_TOKEN`을 실행합니다.

## 호스팅 추론 사용 {#hosted}

1. Gateway Cloud에서 만든 워크스페이스의 ID를 가져오세요.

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

실제 제공업체를 사용하려면 [제공업체 및 키](/ko/guide/gateway/providers)의 절차를 따르되 `cloud rpc`와 `--workspace`를 사용하세요. 키를 발급하기 전에 [한도](/ko/guide/gateway/policies)를 설정하세요. 애플리케이션에서 OpenAI SDK의 기본 URL은 `https://gateway.api.delino.io/v1`로, Anthropic과 Google SDK의 기본 URL은 `https://gateway.api.delino.io`로 설정하세요.

다음 명령어도 Gateway Cloud에서 작동합니다.

- `delino-gateway account connect <service> --name <name> --pool <pool> --cloud`는 [본인 구독](/ko/guide/gateway/account-pools)을 연결합니다.
- `delino-gateway setup <client> --model <alias> --issue-key --cloud`는 [Claude Code, Codex 또는 OpenCode](/ko/guide/gateway/applications#coding-agents)를 설정합니다.
- `delino mcp install <client> --cloud`는 [AI 에이전트](/ko/guide/gateway/ai-agents)에 워크스페이스 운영을 맡깁니다.

CLI는 `cloud` 명령어에 `DELINO_GATEWAY_WORKSPACE`, `DELINO_GATEWAY_TOKEN`, `DELINO_GATEWAY_URL`을 사용하지 않습니다. `--workspace`로 워크스페이스를 지정하거나 저장된 로그인 정보의 워크스페이스를 사용합니다.

### 자체 설치 환경과의 차이점 {#differences}

- 실제 제공업체는 키를 요구해야 하며, 기본 URL의 출처는 Delino가 승인한 HTTPS 출처여야 합니다. 다른 출처를 사용하면 `provider.set`이 `permission_denied` 오류와 함께 실패합니다. 기본적으로 공개 기본 URL이 있는 모든 프리셋의 출처가 승인되어 있습니다. 자체 네트워크에 있는 제공업체는 사용할 수 없습니다.
- `Secret`에 제공업체 키를 입력합니다. 시크릿 저장소 참조는 사용할 수 없습니다.
- 팀, 워크스페이스, [서비스 토큰](#service-tokens)을 만들 수 있습니다. 소유자는 모든 제품의 관리자입니다. 조직 관리자를 포함한 다른 멤버에게는 소유자가 **설정** → **권한**에서 제품별로 접근 권한을 부여합니다.
- 백업과 복원, 에이전트 실행, 예약된 키 교체, 웹훅, 공개 상태, 제공업체 명세서, OIDC 로그인 기능은 사용할 수 없습니다.
- `config.preview`, `config.apply`, `config.history`, `config.rollback`으로 전체 [워크스페이스 구성](/ko/guide/gateway/configuration)을 변경할 수 있습니다. 구성의 각 제공업체는 모의 제공업체이거나, 승인된 출처를 사용하고 키를 요구해야 합니다. `config.import`는 그 외의 엔드포인트를 제거하고 경고를 표시합니다.
- `Health.ProbeInterval`은 0이거나 1분 이상이어야 합니다. 프로브가 없으면 [비정상 상태의 모델](/ko/guide/gateway/routing#health)은 이후의 요청을 통해서만 복구됩니다.
- `CIDRs` [접근 규칙](/ko/guide/gateway/policies#access)은 클라이언트의 IP 주소를 비교합니다.
- 모니터링 규칙에 `Destination`을 지정할 수 없습니다. `monitor.get`으로 [기록된 알림](/ko/guide/gateway/monitoring#recorded-alerts)을 확인하고 `status.get`으로 제공업체의 상태를 확인합니다.

요청 세부 정보는 30일 동안 보관됩니다. 사용량 기록과 감사 항목은 365일 동안 보관됩니다.

### 프로그램에 별도의 접근 권한 부여 {#service-tokens}

`cloud login` 토큰은 유효 기간이 짧습니다. AI 에이전트나 다른 프로그램에는 워크스페이스 하나에 쓸 서비스 토큰을 만듭니다. 프로그램에 필요한 권한만 넣습니다. 다음 예제의 토큰은 30일 동안 유효합니다.

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

macOS에서는 첫 번째 줄에 `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ`를 사용합니다.

`service.json` 파일에 토큰이 들어 있습니다. `Token` 값을 프로그램의 시크릿 관리자로 옮겨 `DELINO_GATEWAY_CLOUD_TOKEN`으로 저장한 다음 파일을 삭제합니다.

- 프로그램이 컴퓨터의 별도 사용자 계정에서 실행된다면 대신 `delino-gateway cloud login --token --save`로 [토큰을 저장](/ko/guide/gateway/cli#saved-login)할 수 있습니다.
- `Scope`는 팀 또는 워크스페이스의 ID입니다. `ExpiresAt`은 선택 사항이며, 최대 365일 후까지 지정할 수 있습니다.
- `Permissions`에는 `view`, `use`, `manage`, `manage_keys`를 포함할 수 있습니다. 계정을 연결하거나 풀을 변경하는 프로그램에는 `manage_keys`가 필요합니다. 새 계정을 확인하고 상태를 표시하려면 `view`도 필요합니다. 가상 키를 발급하려면 `manage`와 `use`가 필요합니다.
- 이 토큰은 `cloud rpc`에서 작동하며, `--cloud` 옵션을 지정한 `account`, `setup`, `delino mcp` 명령어에서도 작동합니다. 추론을 실행하거나 Hybrid 설치 환경을 변경하거나 팀, 워크스페이스 또는 다른 서비스 토큰을 생성할 수 없습니다.
- `identity.list`는 `Services`에 활성 서비스 계정을 표시합니다. 서비스 계정을 폐기하려면 그 `ID`를 지정해 `service.revoke`를 사용합니다. 이 계정이 자신에게 발급한 가상 키도 동시에 작동을 멈춥니다.

## Hybrid로 자체 설치 환경 관리 {#hybrid}

Hybrid에서도 자체 설치 환경이 모든 요청을 처리하고 제공업체 키를 보관합니다. 게이트웨이 쪽에서 Gateway Cloud로 연결을 시작하므로 인바운드 접근을 허용할 필요가 없습니다.

### 설치 환경 연결

1. 설치 환경에서 제공업체, 제공업체 키, 라우트를 구성합니다. [로컬 관리 세션](/ko/guide/gateway/cli#session)은 `DELINO_GATEWAY_TOKEN`과 `DELINO_GATEWAY_WORKSPACE`에, 클라우드 토큰은 `DELINO_GATEWAY_CLOUD_TOKEN`에 보관합니다.
2. 설치 환경을 등록합니다. 이름은 사람이 설치 환경을 식별하는 데 사용하며, 최대 128바이트까지 가능합니다. 각 설치 환경은 폐기할 때까지 서로 다른 이름이 필요합니다. 또한 Gateway Cloud는 폐기한 설치 환경을 포함해 계정별 설치 환경 수를 제한합니다.

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. 현재 구성을 첫 번째 버전으로 게시합니다. 문서는 워크스페이스마다 항목이 하나씩 있는 JSON 객체입니다. 처음 게시할 때 예상 버전은 0입니다.

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   설치 환경에 구성된 워크스페이스가 여러 개라면 모두 같은 객체에 넣습니다. 게시하기 전에 이름, URL, 모의 응답에 시크릿이나 고객 데이터가 포함되어 있지 않은지 확인합니다.

4. `registration`의 두 값을 설치 환경의 시크릿 관리자로 옮깁니다. `.credentials.token`은 `HYBRID_TOKEN`으로, `.credentials.signingKey`는 `HYBRID_SIGNING_KEY`로 저장합니다. Gateway Cloud는 이 값을 다시 표시하지 않습니다. 그런 다음 `unset registration`을 실행합니다.
5. 설치 환경의 모든 프로세스에 `HYBRID`를 설정하고 설치 환경을 다시 시작합니다. `Validity`의 단위는 나노초이며, 다음 값은 5분에 해당합니다.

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

   콘솔의 **접근**에 있는 **Hybrid** 탭에도 같은 데이터가 표시됩니다. 설치 환경 소유자만 볼 수 있습니다.

### 정책 변경

1. 현재 버전과 정책을 확인합니다.

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. 전체 정책을 편집하고 현재 버전 번호를 지정해 게시합니다.

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

설치 환경은 몇 초 안에 새 버전을 확인하고 적용합니다. 그사이에 다른 사람이 정책을 게시했다면 명령어가 `failed_precondition` 오류와 함께 실패합니다. 이 경우 정책을 다시 확인하세요.

Hybrid가 활성화된 동안에는 설치 환경에서 제공업체, 별칭, 정책, 구성을 로컬에서 변경하거나 복원할 수 없습니다. 제공업체 키, 가상 키, 역할은 로컬에서 계속 관리되며 변경할 수 있습니다.

Gateway Cloud에서는 제공업체를 추가하거나 변경할 수 없습니다. 게시된 정책의 제공업체는 설치 환경의 제공업체와 같아야 합니다. 제공업체를 변경하려면 다음 단계를 따릅니다.

1. 설치 환경에서 `HYBRID` 관련 설정 세 가지를 제거하고 설치 환경을 다시 시작합니다.
2. 로컬에서 제공업체를 변경합니다.
3. 새 구성을 게시합니다.
4. 설정을 복원하고 설치 환경을 다시 시작합니다.

### 연결 끊김

동기화에 성공할 때마다 정책의 유효 기간이 5분 연장됩니다. `Validity`가 더 짧으면 그만큼 연장됩니다. 연결이 끊어지면 설치 환경은 유효 기간이 끝날 때까지 마지막 정책으로 계속 작동합니다. 유효 기간이 끝나면 모든 요청을 상태 코드 403으로 거부하고 `GET /readyz`는 503을 반환합니다. 동기화에 성공하면 다시 요청을 처리합니다.

### 상태 및 사용량 확인

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

결과에는 마지막으로 보고된 상태, `reportedUnix`에 기록된 보고 시각, 최대 168시간의 시간별 사용량이 포함됩니다. 오래된 상태일 수 있으므로 시각을 확인하세요. 더 오래된 사용량을 확인하려면 반환된 시간별 사용량 중 가장 이른 시각을 Unix 초 단위로 설치 환경 ID 뒤에 추가하세요.

보고서 전송이 여러 번 실패하면 설치 환경이 그 보고서를 보류합니다. 문제를 해결한 다음 **Hybrid** 탭에서 **ID로 전송 재시도**를 사용하거나 `HeldIDs`의 `ID`를 지정해 `hybrid.replay`를 사용합니다.

### Gateway Cloud가 수신하는 데이터 {#hybrid-data}

- 게시된 구성.
- 상태: 정책 버전, 마지막 동기화, 만료 시각, 요청 처리 가능 여부, 동기화 실패, 전송이 보류된 보고서 수.
- 설치 환경 전체의 시간별 사용량: 요청 수, 입력 토큰 수, 출력 토큰 수, 비용. 0.7.4보다 높은 버전에서는 설치 환경이 해당 시간이 끝나고 5분 이상 지난 뒤에 그 시간의 사용량을 보냅니다.

프롬프트, 응답, 제공업체 키, 가상 키, 개별 키나 고객의 사용량은 받지 않습니다.

### 연결 자격 증명 교체 또는 연결 폐기

- `delino-gateway cloud rotate "$installation" --json`은 토큰과 서명 키를 교체합니다. 기존 값은 즉시 작동을 멈추므로 현재 정책이 만료되기 전에 모든 프로세스에 새 값을 설정하세요.
- `delino-gateway cloud revoke "$installation"`은 등록을 영구적으로 종료합니다. 설치 환경은 마지막 정책으로 최대 5분 동안 계속 작동할 수 있습니다. Gateway Cloud 없이 설치 환경을 사용하려면 `HYBRID` 관련 설정을 제거하고 설치 환경을 다시 시작합니다. 마지막 정책은 로컬 구성으로 남습니다.

## 다음 단계

- [보안 및 데이터](/ko/guide/gateway/security)에서는 모드별로 저장하는 데이터를 비교합니다.
- [명령어 참조](/ko/guide/gateway/cli)에서는 클라우드 명령어 목록을 볼 수 있습니다.
