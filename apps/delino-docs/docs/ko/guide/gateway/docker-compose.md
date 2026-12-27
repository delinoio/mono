# Docker Compose

`delino-gateway init`은 호스트 한 대에 필요한 설치 환경을 모두 만들어 줍니다. PostgreSQL, 게이트웨이, 무작위로 생성한 설치 키가 들어 있습니다. PostgreSQL 서버가 없을 때 사용하세요.

## 시작하기 전에

- Docker Compose 2 이상이 포함된 Docker와 Bash를 설치하세요.
- [실행 파일을 설치](/ko/guide/gateway/installation#archive)하거나 다음 섹션처럼 컨테이너 이미지를 사용하세요. 0.3.0 이상 버전이 필요합니다.

## 설치 환경 만들기 {#create}

1. 파일을 만듭니다. 이 명령은 `delino-gateway` 디렉터리를 만듭니다.

   ```bash
   delino-gateway init delino-gateway
   cd delino-gateway
   ```

   macOS를 사용하는 경우처럼 실행 파일이 없다면 컨테이너 이미지에서 같은 명령을 실행합니다.

   ```bash
   docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
     ghcr.io/delinoio/mono/delino-gateway:v<version> init delino-gateway
   cd delino-gateway
   ```

2. 서비스를 시작하고 게이트웨이가 준비될 때까지 기다립니다.

   ```bash
   docker compose up -d --wait
   curl --fail --silent --retry 30 --retry-delay 1 --retry-all-errors http://127.0.0.1:8080/readyz
   ```

3. 소유자 계정을 한 번만 만듭니다. 비밀번호는 12~1024바이트여야 합니다.

   ```bash
   IFS= read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker compose run --rm -T gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

4. `http://127.0.0.1:8080`을 열고 로그인합니다.

처음 두 단계는 AI 에이전트가 수행할 수 있습니다. 단, 에이전트는 `.env` 파일을 읽어서는 안 됩니다. 비밀번호는 사람이 직접 입력해야 합니다.

## 파일 {#files}

| 파일           | 내용                                                                                                                 |
| -------------- | -------------------------------------------------------------------------------------------------------------------- |
| `compose.yaml` | PostgreSQL과 명령어와 같은 버전의 게이트웨이 이미지가 들어 있습니다. 게이트웨이는 `127.0.0.1`에서 연결을 수신합니다. |
| `.env`         | 무작위로 생성한 설치 키와 데이터베이스 비밀번호가 들어 있습니다. 현재 사용자만 읽을 수 있습니다.                     |
| `.gitignore`   | Git에서 `.env`를 제외합니다.                                                                                         |

**경고:** `.env`의 사본을 데이터베이스 백업과 분리해 시크릿 관리자에 보관하세요. 이 파일을 잃어버리면 아무도 저장된 데이터를 다시 읽을 수 없습니다.

`init`은 기존 파일을 절대 덮어쓰지 않습니다. 설치 환경이 이미 있으면 해당 파일 목록을 표시합니다. `compose.yaml`과 `.env` 중 하나만 있으면 실행을 중단하고 나머지 파일을 복원하라는 메시지를 표시합니다. 디렉터리에 다른 Compose 프로젝트가 있거나 `.gitignore`가 `.env`를 제외하지 않는 경우에도 실행을 중단합니다.

## 옵션 {#options}

| 옵션            | 기본값                        | 설명                                                                                       |
| --------------- | ----------------------------- | ------------------------------------------------------------------------------------------ |
| `--image <ref>` | 동일한 버전으로 배포된 이미지 | 게이트웨이 이미지입니다. 소스에서 직접 빌드한 실행 파일을 사용하려면 이 옵션이 필요합니다. |
| `--port <port>` | `8080`                        | `127.0.0.1`에서 사용할 포트입니다.                                                         |
| `--dry-run`     | 꺼짐                          | 파일 이름, 이미지, 주소를 표시하고 파일은 만들지 않습니다.                                 |
| `--json`        | 꺼짐                          | 결과를 JSON으로 출력합니다. 결과에는 시크릿이 포함되지 않습니다.                           |

## 설치 환경 운영 {#operate}

`compose.yaml`이 있는 디렉터리에서 다음 명령을 실행하세요.

- **설정:** `REQUEST_TTL` 등의 추가 [설정](/ko/guide/gateway/settings)을 `gateway` 서비스의 `environment` 맵에 추가하세요. 처음 시작한 후에는 `MASTER_KEY`, 데이터베이스 비밀번호, 프로젝트의 `name`을 변경하지 마세요.
- **백업:** 데이터베이스를 백업하고 백업 파일을 `.env`와 별도로 보관하세요. 복구하려면 두 파일이 모두 필요합니다.

  ```bash
  docker compose exec -T postgres pg_dump -U delino_gateway -Fc delino_gateway > gateway.dump
  ```

- **업그레이드:** [업그레이드](/ko/guide/gateway/backup-upgrade#upgrade)를 읽고 백업을 만드세요. 그런 다음 `gateway` 서비스의 이미지 태그를 변경하고 `docker compose up -d --wait`를 실행하세요. PostgreSQL의 메이저 버전은 그대로 유지하세요.
- **원격 액세스:** 게이트웨이 포트는 호스트에서 들어오는 연결만 허용합니다. 게이트웨이 앞에 [TLS 엔드포인트](/ko/guide/gateway/deployment#tls)를 배치하세요. PostgreSQL은 외부에 공개된 포트가 없습니다.
- **제거:** `docker compose down`은 데이터를 유지합니다. `docker compose down --volumes`는 데이터베이스를 영구적으로 삭제합니다.

## 다음 단계

- [빠른 시작](/ko/guide/gateway/quickstart)에서는 모의 모델을 구성하고 첫 요청을 보내는 방법을 설명합니다. 콘솔 또는 CLI에 해당하는 섹션부터 시작하세요.
- [제공업체 및 키](/ko/guide/gateway/providers)에서는 실제 제공업체를 연결하는 방법을 설명합니다.
- [본인 계정 풀](/ko/guide/gateway/account-pools)에서는 AI 구독을 연결하는 방법을 설명합니다.
- [AI 에이전트로 운영](/ko/guide/gateway/ai-agents)에서는 에이전트에게 설치 환경 관리를 맡기는 방법을 설명합니다.
