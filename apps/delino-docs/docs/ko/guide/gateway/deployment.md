# 배포

이 페이지에서는 팀용 서버의 TLS, 네트워크, 서비스 관리자, 복제본, 프로세스 모니터링을 설명합니다. 먼저 [설치](/ko/guide/gateway/installation)의 단계를 완료하세요.

## 요구 사항

- 게이트웨이 전용 PostgreSQL 데이터베이스가 필요합니다. 데이터베이스가 다른 호스트에 있으면 인증서를 검증하는 TLS를 사용하세요. `DATABASE_URL`에 `sslmode=verify-full`을 추가하면 됩니다.
- TLS 연결을 종료하는 리버스 프록시나 로드 밸런서가 필요합니다. 게이트웨이 자체는 HTTP만 제공합니다.
- `MASTER_KEY`, 데이터베이스 비밀번호, 연동 서비스의 토큰을 보관할 시크릿 관리자가 필요합니다.

## 게이트웨이 앞단에 TLS 설정 {#tls}

게이트웨이는 기본적으로 `127.0.0.1:8080`에서 수신 대기하므로 같은 호스트의 프록시에서 접근할 수 있습니다. 프록시가 다른 호스트에 있는 경우 `ADDR`을 `:8080` 등으로 설정하고 방화벽에서 프록시의 접근만 허용하세요.

다음 경로만 공개하세요.

| 경로                                    | 사용자                                                                    |
| --------------------------------------- | ------------------------------------------------------------------------- |
| `/v1/`, `/v1beta/`, `/api/v1/`          | 애플리케이션                                                              |
| `/`, `/console/`                        | 콘솔 사용자                                                               |
| `/delino.gateway.v1.ManagementService/` | 콘솔, CLI, 서비스 계정                                                    |
| `/status`                               | [상태를 공개](/ko/guide/gateway/monitoring#public-status)하는 경우 누구나 |
| `/llms.txt`                             | AI 에이전트. 설치 환경에 관한 데이터가 없는 고정된 공개 텍스트입니다      |

`/metrics`, `/livez`, `/readyz`는 비공개로 유지하세요. 이 경로들은 인증을 요구하지 않습니다.

다음은 Caddy 설정 예시입니다. 인증서를 발급받고 비공개 경로는 외부에 공개하지 않습니다.

```text
gateway.example.org {
  @private path /metrics /livez /readyz
  respond @private 404
  reverse_proxy 127.0.0.1:8080
}
```

다음 규칙에 따라 프록시를 설정하세요.

- 응답을 버퍼링하지 마세요. 스트림은 클라이언트에 즉시 전달되어야 합니다. Realtime을 사용하는 경우 WebSocket 연결을 허용하세요.
- 프록시의 시간 제한을 [게이트웨이의 시간 제한](/ko/guide/gateway/inference-api#limits)보다 길게 설정하세요.
- 애플리케이션이 파일이나 이미지를 보낸다면 최대 64 MiB의 요청 본문을 허용하세요.
- 본문, 쿼리 문자열 또는 `Authorization`, `X-Api-Key`, `X-Goog-Api-Key` 헤더를 로그에 기록하지 마세요.
- 클라이언트 네트워크를 제한하려면 프록시에서 설정하세요. 추론 IP 규칙은 [프록시 주소](/ko/guide/gateway/policies#access)를 사용합니다.

게이트웨이는 비밀번호 로그인, 초대 수락, 비밀번호 복구 시 이메일 주소 또는 티켓과 클라이언트 IP별로 시도 횟수를 집계합니다. 기본 설정에서는 루프백 연결에는 IP별 제한을 적용하지 않습니다. Docker Compose 설치의 호스트에서 실행되는 프록시처럼 프록시가 루프백 이외의 연결로 게이트웨이에 접속한다면 `TRUSTED_PROXY=true`를 설정하세요. 이 설정이 없으면 프록시를 사용하는 모든 사용자가 같은 IP 한도를 공유합니다. 신뢰할 수 있는 프록시만 게이트웨이의 수신 주소에 접속할 수 있게 하세요. 프록시가 확인한 클라이언트 IP를 `X-Forwarded-For`의 마지막 항목으로 설정하도록 구성하세요.

관리 API와 추론 API에 서로 다른 호스트 이름이나 네트워크를 사용할 수 있습니다. 예를 들어 추론 경로는 애플리케이션에 공개하고 나머지 경로는 사내 네트워크에만 공개할 수 있습니다.

게이트웨이는 제공업체와 직접 설정한 시크릿 저장소, 웹훅, ID 제공업체에 아웃바운드 HTTPS로 연결할 수 있어야 합니다. `MODELS_DEV_URL`을 설정하지 않으면 `https://models.dev`에서 공개 [모델 카탈로그](/ko/guide/gateway/providers#models)도 읽습니다.

## 서비스로 실행

다음은 systemd 유닛 예시입니다. 시스템 사용자 `delino-gateway`를 만들고 `/etc/delino-gateway/env` 파일의 권한을 `0600`으로 설정한 다음, 설정을 한 줄에 하나씩 `NAME=value` 형식으로 작성하세요. JSON 값은 작은따옴표로 감싸세요.

```ini
[Unit]
Description=Delino Gateway
After=network-online.target
Wants=network-online.target

[Service]
User=delino-gateway
EnvironmentFile=/etc/delino-gateway/env
ExecStart=/usr/local/bin/delino-gateway serve
Restart=on-failure
TimeoutStopSec=45

[Install]
WantedBy=multi-user.target
```

컨테이너를 사용한다면 플랫폼의 시크릿 기능으로 설정을 전달하세요. 컨테이너에는 볼륨이 필요하지 않습니다.

## 게이트웨이 중지 {#stop}

SIGTERM 또는 SIGINT를 받으면 게이트웨이는 새 연결을 거부하고 진행 중인 요청이 완료될 때까지 15초간 기다립니다. 아직 제공업체에 도달하지 않은 요청에는 상태 코드 503을 반환합니다.

15초가 지나면 게이트웨이는 남은 요청을 취소하고 `uncertain`으로 기록한 다음 상태 코드 1로 종료합니다. [이러한 요청을 정산하세요](/ko/guide/gateway/usage#settle). 모든 요청이 제한 시간 내에 완료되면 종료 상태 코드는 0입니다.

서비스 관리자가 프로세스를 강제 종료하기 전에 최소 35초의 유예 시간을 두세요.

- systemd: `TimeoutStopSec=45`.
- Docker: `docker stop -t 35 <container>`. 기본값인 10초는 너무 짧습니다.
- Kubernetes: `terminationGracePeriodSeconds: 45`.

## 여러 프로세스 실행 {#replicas}

같은 데이터베이스를 사용하는 게이트웨이 프로세스를 여러 개 실행할 수 있습니다. 모든 프로세스는 예산, 추론 요청 속도 제한, 세션, 대기열을 공유합니다. 비밀번호 관련 시도 횟수는 각 프로세스에서 집계하며 재시작하면 초기화됩니다. 각 프로세스는 최근 15분간의 실패 횟수와 진행 중인 시도의 합이 이메일 주소 또는 티켓별로, 그리고 클라이언트 IP별로 최대 10회가 되도록 제한합니다. 제한에 걸리면 게이트웨이는 `Retry-After` 헤더와 함께 HTTP 429를 반환합니다.

- 각 프로세스에 같은 버전, `DATABASE_URL`, `MASTER_KEY`, 설정을 사용하세요. 시크릿 저장소와 웹훅은 프로세스별로 설정하므로 설정이 서로 다르면 일부 요청에서만 오류가 발생합니다.
- 로드 밸런서에는 세션 어피니티가 필요하지 않습니다.
- 각 프로세스의 `/metrics`에서 지표를 수집하세요.

프로세스를 늘리면 가용성이 좋아집니다. 하지만 모든 프로세스가 같은 데이터베이스 행에 쓰므로 초당 쓰기 작업 수는 늘어나지 않습니다. 추론 요청마다 여러 번의 쓰기 작업이 발생하며, 보관된 요청, 사용량 기록, 감사 항목이 많아질수록 각 쓰기 작업에 걸리는 시간이 늘어납니다. 게이트웨이가 느려지면 [`REQUEST_TTL`, `USAGE_TTL`, `AUDIT_TTL`](/ko/guide/gateway/settings) 값을 줄이고 실제 환경과 유사한 부하로 테스트하세요.

## 프로세스 상태 확인 {#health}

| 엔드포인트    | 성공 | 용도                                                                                                                                                |
| ------------- | ---- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /livez`  | 204  | 프로세스가 실행 중입니다. 재시작 여부를 결정할 때 사용하세요.                                                                                       |
| `GET /readyz` | 204  | 게이트웨이가 데이터베이스를 읽을 수 있으며, Hybrid를 사용하는 경우 유효한 정책이 있습니다. 로드 밸런서에 사용하세요. 실패 시 상태 코드는 503입니다. |

제공업체의 상태는 이 결과에 영향을 주지 않습니다. [요청 및 모니터링](/ko/guide/gateway/monitoring)에서 지표, 트레이스, 알림을 설명합니다.

## 프로덕션 환경 체크리스트

1. `MASTER_KEY`를 시크릿 관리자에, 데이터베이스 백업과 분리해 보관했습니다.
2. 데이터베이스를 매일 백업하며 [복원](/ko/guide/gateway/backup-upgrade#disaster)을 테스트했습니다.
3. TLS가 활성화되어 있고 `/metrics`는 외부에 공개되지 않습니다.
4. 워크스페이스에 [예산](/ko/guide/gateway/policies#budgets)이, 각 가상 키에 한도가 설정되어 있습니다.
5. 모델 목록이 있는 제공업체에는 [상태 프로브](/ko/guide/gateway/routing#health)가 켜져 있습니다. 0.7.1 이하 버전에서는 그 밖의 제공업체에 `Failures`도 설정했습니다.
6. 예산과 장애 [알림](/ko/guide/gateway/monitoring#alerts)이 팀에 전달됩니다.
7. 애플리케이션은 결과가 불확실한 요청을 자동으로 [재시도](/ko/guide/gateway/applications#retries)하지 않습니다.

## 게이트웨이 제거 {#removal}

1. 애플리케이션에서 다른 엔드포인트를 사용하도록 바꾸고 가상 키를 폐기하세요.
2. 각 제공업체에서 해당 제공업체의 키를 폐기하세요.
3. 게이트웨이를 중지하고 실행 파일 또는 컨테이너 이미지를 제거하세요.
4. 사용량과 감사 기록이 더 이상 필요하지 않으면 데이터베이스와 백업을 삭제하세요. 그런 다음 설치 키를 삭제하세요.

## 다음 단계

- [백업 및 업그레이드](/ko/guide/gateway/backup-upgrade)
- [설정 참조](/ko/guide/gateway/settings)
