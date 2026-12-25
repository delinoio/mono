# Delino Gateway

Delino Gateway는 자체 호스팅 AI 게이트웨이입니다. 애플리케이션은 워크스페이스 키와 모델 별칭으로 하나의 엔드포인트를 호출합니다. 애플리케이션을 바꾸지 않고도 별칭 뒤의 모델, 제공업체, 자격 증명을 변경할 수 있습니다.

**Delino Gateway는 개발 프리뷰입니다.** 모의 제공업체로 시작하고, 요금이 발생하는 제공업체를 켜기 전에 [운영자 가이드](https://github.com/delinoio/mono/blob/main/oss/gateway/OPERATIONS.md)를 읽으세요.

## 게이트웨이 설치

1. [Delino Gateway 릴리스](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)를 엽니다.
2. `amd64` 또는 `arm64`용 `delino-gateway-v<version>-linux-<arch>.tar.gz`를 다운로드합니다.
3. 파일을 `SHA256SUMS`의 해당 항목과 비교합니다.
4. 압축을 풀고 `delino-gateway`를 `PATH`에 둡니다.

실행 파일에는 서버, 명령줄 도구, 웹 콘솔이 들어 있습니다.

## 게이트웨이 시작

전용 PostgreSQL 데이터베이스와 테이블을 만들 수 있는 데이터베이스 역할이 필요합니다.

1. `DATABASE_URL`을 데이터베이스 연결 URL로 설정합니다.
2. `openssl rand -base64 32`로 설치 키를 만들고 `MASTER_KEY`로 설정합니다. 키는 비밀 관리 도구에 보관하세요. 키를 잃어버리면 저장된 데이터를 읽을 수 없습니다.
3. 소유자를 만들고 서버를 시작합니다. 비밀번호는 12~1024바이트여야 합니다.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   delino-gateway serve
   ```

4. `http://127.0.0.1:8080`을 열고 웹 콘솔에 로그인합니다.

원격 접근을 허용하기 전에 게이트웨이 앞에 TLS 엔드포인트를 두세요.

## 테스트 요청 보내기

이 예시는 모의 제공업체를 사용하므로 제공업체 계정이 필요 없고 비용도 들지 않습니다. `curl`과 `jq`가 필요합니다.

1. 두 번째 터미널에서 로그인하고 세션을 환경 변수에 보관합니다.

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. 모의 제공업체, 별칭 `coding`, 워크스페이스 키를 추가합니다.

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

3. OpenAI 호환 엔드포인트로 별칭을 호출합니다.

   ```bash
   curl http://127.0.0.1:8080/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

콘솔에는 요청, 선택된 모델, 제공업체 호출 시도가 표시됩니다.

## 제공업체 연결

게이트웨이는 OpenAI, Anthropic, Gemini의 네이티브 요청 형식을 받습니다. 실제 제공업체를 사용하려면 엔드포인트와 자격 증명을 등록하고 지출 한도를 설정한 다음, 별칭의 모의 경로를 교체하세요. 명령은 [제공업체 설정](https://github.com/delinoio/mono/blob/main/oss/gateway/README.md#connect-an-authorized-provider)에 있습니다. 실제 제공업체를 호출하면 그 제공업체의 요금이 발생할 수 있습니다.

## Gateway Cloud 사용

Delino Gateway Cloud는 두 가지 모드를 제공하는 호스팅 프리뷰입니다.

- **호스팅 추론**: Delino가 게이트웨이를 실행하고, 제공업체 자격 증명은 직접 제공합니다.
- **하이브리드**: 직접 설치한 게이트웨이가 요청을 실행하고, 정책은 Gateway Cloud에서 관리합니다.

모델 제공업체에는 직접 비용을 지불합니다. 프리뷰 기간에 Gateway Cloud는 추가 요금을 받지 않습니다. 설정 방법은 [Gateway Cloud 가이드](https://github.com/delinoio/mono/blob/main/oss/gateway/CLOUD.md)를 참고하세요.
