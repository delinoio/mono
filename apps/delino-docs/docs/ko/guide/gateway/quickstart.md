# 빠른 시작

이 절차에서는 컴퓨터에서 게이트웨이를 시작하고 모의 공급자를 통해 요청을 보냅니다. 모의 공급자는 고정된 응답을 반환하므로 공급자 계정이 필요하지 않으며 비용도 발생하지 않습니다.

## 시작하기 전에

- `delino-gateway`를 [설치](/ko/guide/gateway/installation)합니다.
- `curl`과 `jq`를 설치합니다.
- 빈 PostgreSQL 데이터베이스를 준비합니다. 테스트용으로는 컨테이너만으로도 충분합니다.

  ```sh
  docker run -d --name gateway-db -p 127.0.0.1:5432:5432 \
    -e POSTGRES_USER=gateway -e POSTGRES_HOST_AUTH_METHOD=trust postgres:18
  ```

  이 데이터베이스는 비밀번호 없이 연결을 허용합니다. 이 테스트에만 사용하세요.

이 페이지의 명령어는 Bash용입니다.

## 게이트웨이 시작

1. 첫 번째 터미널에서 데이터베이스 URL과 새 설치 키를 설정합니다.

   ```bash
   export DATABASE_URL='postgres://gateway@127.0.0.1:5432/gateway?sslmode=disable'
   export MASTER_KEY="$(openssl rand -base64 32)"
   ```

   이 터미널을 열어 두세요. 다른 키로 게이트웨이를 다시 시작하면 데이터베이스를 읽을 수 없습니다.

2. 소유자 계정을 만듭니다. 비밀번호는 12자 이상으로 설정하세요.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

3. 서버를 시작합니다.

   ```bash
   delino-gateway serve
   ```

   터미널에 `gateway started address=127.0.0.1:8080`이 표시됩니다.

## 콘솔에서 모의 모델 구성

1. `http://127.0.0.1:8080`을 엽니다. `owner@example.org`와 설정한 비밀번호로 로그인합니다. **개요** 페이지가 열립니다.
2. **공급자**를 열고 **모의 공급자 추가**를 선택합니다. 이름에 `demo`를 입력하고 **모의 공급자 추가**를 선택합니다.
3. **별칭**을 열고 **별칭 바인딩**을 선택합니다. 다음 값을 입력하고 **별칭 바인딩**을 선택합니다.

   | 필드                    | 값        |
   | ----------------------- | --------- |
   | **별칭 이름**           | `coding`  |
   | **공급자 이름**         | `demo`    |
   | **업스트림 모델**       | `demo-v1` |
   | **컨텍스트 한도(토큰)** | `8192`    |
   | **무료 모델**           | 선택      |

4. **가상 키**를 열고 **가상 키 발급**을 선택합니다. 이름에 `local-demo`를 입력하고 **가상 키 발급**을 선택합니다.
5. **지금 토큰을 복사하세요** 대화 상자에 토큰이 표시됩니다. 토큰을 복사하세요. 게이트웨이는 이 토큰을 다시 표시하지 않습니다.

다음 섹션에서는 명령줄 도구로 동일한 단계를 수행합니다. 두 방법 중 하나만 사용하세요.

## CLI로 모의 모델 구성

1. 두 번째 터미널에서 로그인합니다. 다음 명령어는 세션을 환경 변수에 저장합니다.

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. 공급자와 별칭을 추가합니다. 각 명령어는 저장된 객체를 출력합니다.

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   ```

3. 가상 키를 발급하고 토큰을 변수에 저장합니다.

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

   콘솔에서 키를 만들었다면 대신 다음 명령어를 실행하고 토큰을 붙여넣으세요.

   ```bash
   read -rs -p 'Virtual key: ' virtual_key
   ```

## 요청 보내기

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

모의 공급자는 다음과 같이 응답합니다.

```json
{
  "id": "chatcmpl-mock",
  "object": "chat.completion",
  "model": "demo-v1",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Mock" },
      "finish_reason": "stop"
    }
  ]
}
```

애플리케이션에서 `coding`을 보냈지만 응답의 모델은 `demo-v1`입니다.

## 요청 확인

콘솔에서 **요청**을 열고 해당 요청을 선택합니다. 페이지에 별칭, 선택된 모델, 상태 및 각 시도 내역이 표시됩니다.

CLI에서는 다음 명령어로 요청 목록을 조회합니다.

```bash
delino-gateway rpc request.list
```

이 요청은 지표에도 모의 트래픽으로 표시됩니다. 게이트웨이는 모의 요청의 사용량이나 비용을 기록하지 않으므로 **사용량**은 비어 있습니다.

## 애플리케이션을 변경하지 않고 모델 변경

같은 별칭을 다른 모델에 바인딩하고 동일한 요청을 다시 보냅니다.

```bash
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v2","Context":8192,"Free":true}]}' |
  delino-gateway rpc alias.set --input -
```

이제 응답에 `"model":"demo-v2"`가 포함됩니다.

## 정리

1. 세션이 만료되기 전에 사용을 중단하려면 두 번째 터미널에서 세션을 취소합니다. 콘솔에서는 **로그아웃**을 선택합니다. 세션은 12시간 후에 만료됩니다.
2. 터미널에서 자격 증명을 삭제합니다.

   ```bash
   unset DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE virtual_key
   ```

3. 첫 번째 터미널에서 Ctrl+C를 눌러 서버를 중지합니다.
4. 테스트용 데이터베이스를 사용했다면 삭제합니다.

   ```sh
   docker rm -f gateway-db
   ```

## 다음 단계

- [공급자 및 키](/ko/guide/gateway/providers)에서는 실제 공급자를 연결합니다.
- [애플리케이션 연결](/ko/guide/gateway/applications)에서는 SDK 설정을 살펴봅니다.
- [코딩 에이전트 연결](/ko/guide/gateway/applications#coding-agents)에서는 Claude Code, Codex 또는 OpenCode를 설정합니다.
- [정책 및 예산](/ko/guide/gateway/policies)에서는 비용이 발생하기 전에 한도를 설정합니다.
