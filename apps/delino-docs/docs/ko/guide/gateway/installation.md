# 설치

서버, 웹 콘솔, 명령줄 도구가 모두 포함된 실행 파일 하나를 설치합니다. Linux 압축 파일, 컨테이너 이미지 또는 소스 코드를 사용할 수 있습니다.

Docker는 있지만 PostgreSQL 서버가 없다면 [Docker Compose](/ko/guide/gateway/docker-compose)를 대신 사용하세요. 데이터베이스와 설치 키가 자동으로 생성됩니다.

## 시작하기 전에

다음 항목이 필요합니다.

- `amd64` 또는 `arm64` 프로세서가 탑재된 Linux 호스트 또는 Linux 컨테이너를 실행할 수 있는 시스템.
- 게이트웨이 전용 PostgreSQL 데이터베이스와 해당 데이터베이스에서 테이블을 생성할 수 있는 데이터베이스 역할.
- 설치 키를 생성하는 데 필요한 `openssl`.

Delino 계정은 필요하지 않습니다.

## Linux 압축 파일로 설치 {#archive}

1. [Delino Gateway 릴리스](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) 페이지를 열고 버전을 선택합니다.
2. `amd64` 또는 `arm64`용 `delino-gateway-v<version>-linux-<arch>.tar.gz`와 동일한 릴리스의 `SHA256SUMS`를 다운로드합니다.
3. 다운로드한 파일을 검증합니다.

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

4. 압축을 풀고 실행 파일을 설치합니다.

   ```sh
   tar -xzf delino-gateway-v<version>-linux-<arch>.tar.gz
   sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
   ```

5. 설치를 확인합니다. 이 명령은 `Version: v0.2.1`과 같은 형식으로 버전을 출력합니다.

   ```sh
   delino-gateway version
   ```

압축 파일에는 `LICENSE`, `NOTICE`, `THIRD_PARTY_NOTICES`도 포함되어 있습니다. 실행 파일을 다른 사람에게 배포할 때는 이 파일들도 함께 제공하세요.

## 컨테이너 이미지 사용

이미지에는 동일한 실행 파일이 포함되어 있습니다. Docker가 아키텍처를 선택합니다.

```sh
docker pull ghcr.io/delinoio/mono/delino-gateway:v<version>
docker run --rm ghcr.io/delinoio/mono/delino-gateway:v<version> version
```

- 진입점은 `delino-gateway`이고 기본 명령은 `serve`입니다.
- 이미지에서 `ADDR`를 `:8080`으로 설정하므로 컨테이너는 모든 인터페이스의 8080번 포트에서 연결을 수신합니다.
- 프로세스는 사용자 ID 65532로 실행됩니다. 쓰기 가능한 볼륨은 필요하지 않습니다.

항상 버전을 명시하세요. 버전을 변경하려면 [업그레이드 절차](/ko/guide/gateway/backup-upgrade#upgrade)를 따르세요.

## 소스 코드에서 빌드 {#build}

macOS처럼 릴리스가 제공되지 않는 시스템에서는 이 절차를 따르세요. Git, Go 1.26.1 이상, Node.js 24, pnpm 10.26.2가 필요합니다.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
pnpm install --frozen-lockfile
pnpm exec turbo run build --filter=@apps/delino-gateway
go install -tags=gateway_console ./oss/gateway/cmd/delino-gateway
```

Go 실행 파일 디렉터리를 `PATH`에 추가하세요. `go env GOPATH`는 상위 디렉터리를 출력하며, 실행 파일은 그 아래의 `bin`에 있습니다.

`-tags=gateway_console`을 지정하지 않으면 실행 파일에 API와 명령줄 도구만 포함됩니다. 이 경우 웹 페이지는 상태 코드 503과 함께 `This Gateway build includes the API and CLI only.`라는 텍스트를 반환합니다. 소스 코드에서 빌드한 실행 파일은 버전을 `dev`로 표시합니다.

## 설치 키 생성 {#master-key}

게이트웨이는 설치 키라는 단일 키로 저장된 상태를 암호화합니다. 설치할 때마다 키를 한 번만 생성하세요.

```sh
openssl rand -base64 32
```

이 값을 비밀 관리 도구에 저장하고 모든 게이트웨이 프로세스에 `MASTER_KEY`로 전달하세요.

**경고:** 설치 키를 분실하면 누구도 저장된 상태를 읽을 수 없습니다. 게이트웨이는 기존 설치의 키를 교체할 수 없습니다.

## 소유자 생성 {#bootstrap}

1. 비밀 관리 도구에서 데이터베이스 URL과 설치 키를 가져와 환경 변수로 전달합니다. Bash에서 직접 입력하려면 다음 명령을 사용하세요.

   ```bash
   read -rs -p 'Database URL: ' DATABASE_URL
   read -rs -p 'Installation key: ' MASTER_KEY
   export DATABASE_URL MASTER_KEY
   ```

   데이터베이스 URL의 형식은 `postgres://<user>:<password>@<host>:5432/<database>?sslmode=verify-full`입니다. 동일한 호스트에 있는 데이터베이스에서 TLS를 사용하지 않는 경우 `sslmode=disable`을 사용하세요.

2. 소유자를 생성합니다. 비밀번호 길이는 12~1024바이트여야 합니다.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

   컨테이너 이미지를 사용하는 경우 파이프를 통해 동일한 이미지에 비밀번호를 전달합니다.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker run --rm -i -e DATABASE_URL -e MASTER_KEY \
       ghcr.io/delinoio/mono/delino-gateway:v<version> bootstrap owner@example.org --json >/dev/null
   unset password
   ```

이 명령은 테이블과 소유자 계정을 생성하고, 이름이 모두 `Default`인 조직, 팀, 워크스페이스를 생성합니다. 또한 인증 정보인 개인 세션을 출력합니다. 위 예제에서는 이 출력을 버립니다.

`bootstrap`은 데이터베이스마다 한 번만 실행할 수 있습니다. 두 번째로 실행하면 `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login` 메시지와 함께 실패합니다.

## 서버 시작

```sh
delino-gateway serve
```

컨테이너 이미지를 사용하는 경우:

```sh
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL -e MASTER_KEY \
  ghcr.io/delinoio/mono/delino-gateway:v<version>
```

서버가 표준 오류에 `gateway started`를 출력합니다. 그런 다음 `http://127.0.0.1:8080`을 여세요. **Delino Gateway에 로그인** 페이지가 열립니다.

컨테이너 내부에서 `localhost`는 컨테이너 자체를 가리킵니다. 컨테이너에서 접근할 수 있는 데이터베이스 주소를 사용하세요.

기본적으로 서버는 동일한 호스트에서 오는 연결만 허용합니다. 다른 호스트의 연결을 허용하기 전에 [배포](/ko/guide/gateway/deployment)를 읽어 보세요.

## 다음 단계

- [빠른 시작](/ko/guide/gateway/quickstart)에서는 첫 번째 요청을 보내는 방법을 안내합니다.
- [설정 참조](/ko/guide/gateway/settings)에는 모든 환경 변수가 나열되어 있습니다.
