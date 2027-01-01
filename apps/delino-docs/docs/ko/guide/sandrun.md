# SandRun

SandRun은 OwnSand 조직의 기기에서 GitHub Actions 작업과 개발 세션을 실행합니다. 작업이나 세션마다 새 샌드박스를 사용하고, 끝나면 SandRun이 그 샌드박스를 삭제합니다.

SandRun은 이미 기기를 여러 대 보유하고 있고 모든 기기를 모든 유형의 작업에 활용하려는 팀을 위한 서비스입니다. CI 작업과 빌드가 하나의 대기열을 함께 쓰므로, 한 유형의 작업이 기다리는 동안 다른 유형에 배정된 기기가 놀고 있는 일이 없습니다.

## 작업 유형

| 작업                | 시작 방법                                                                         |
| ------------------- | --------------------------------------------------------------------------------- |
| GitHub Actions 작업 | 워크플로 작업에서 러너 프로필의 레이블을 사용합니다.                              |
| 개발 세션           | 멤버나 코딩 에이전트가 다른 시스템에서 빌드하고 테스트하려고 샌드박스를 만듭니다. |

SandRun 개발 세션은 호환성을 위해 계속 지원됩니다. 새로운 개발 워크플로에는 [OwnSand 샌드박스](/ko/guide/ownsand/sandboxes)를 직접 사용하거나 [SandCrew 세션](/ko/guide/sandcrew) 또는 [SandFlow 워크플로](/ko/guide/sandflow)를 사용하세요.

## 개념

- **조직**에는 멤버, 설정, 대기열이 있습니다. SandRun은 같은 조직의 OwnSand 기기를 사용하므로 SandRun에 OwnSand API 키를 전달할 필요가 없습니다.
- **러너 프로필**은 러너 한 종류의 작업 유형, 게스트 운영 체제, 이미지, 리소스, 시간 제한, 우선순위를 정의합니다.
- **요청**은 작업 또는 개발 세션 하나에 해당하는 작업 단위입니다. 여유가 있는 기기가 생길 때까지 대기열에서 기다립니다.
- **러너**는 SandRun이 러너 프로필에 따라 만드는 OwnSand 샌드박스 하나입니다. 요청을 최대 하나만 처리하며 다시 사용하지 않습니다.

모든 작업은 다음 과정을 거칩니다.

1. 이벤트가 발생하면 해당 러너 프로필의 요청이 만들어져 대기열에 들어갑니다.
2. SandRun이 OwnSand에 샌드박스를 요청합니다. OwnSand는 가용 리소스가 충분한 기기를 선택합니다.
3. SandRun이 샌드박스를 준비하고 작업을 시작합니다.
4. 작업이 끝나면 SandRun이 샌드박스와 그 안의 모든 파일을 삭제합니다.

## 지원 플랫폼

| 항목                    | 지원 범위                                                                                       |
| ----------------------- | ----------------------------------------------------------------------------------------------- |
| 러너의 게스트 운영 체제 | Linux, macOS                                                                                    |
| 기기                    | 모든 [OwnSand 기기](/ko/guide/ownsand). macOS 러너에는 Apple Silicon이 탑재된 Mac이 필요합니다. |
| Delino CLI              | `amd64`와 `arm64` 아키텍처의 Linux, macOS, Windows                                              |
| 러너 아키텍처           | 러너가 실행되는 기기의 아키텍처와 동일                                                          |

## 현재 제한 사항

- 러너에서는 아직 Windows를 사용할 수 없습니다. SandRun에는 아웃바운드 네트워크가 필요한데 OwnSand의 Windows 게스트는 이를 지원하지 않으므로, 러너 프로필에서는 Linux와 macOS만 선택할 수 있습니다.
- GitHub Actions 작업에는 github.com의 GitHub 조직이 필요합니다. SandRun은 개인 계정의 저장소나 GitHub Enterprise Server를 지원하지 않습니다.
- CLI는 개인 API 키를 사용하며, 이 키는 개발 세션에만 사용할 수 있습니다. 그 밖의 작업은 모두 콘솔에서 하세요. [CLI 레퍼런스](/ko/guide/sandrun/cli)를 참조하세요.
- 개발 세션에는 대화형 터미널과 표준 입력이 없습니다. 포트를 포워딩할 수도 없습니다.
- SandRun은 우선순위가 더 높은 작업에 자리를 내주려고 실행 중인 작업을 중지하지 않습니다.
- SandRun은 알림을 보내지 않으며 공개 웹훅을 제공하지 않습니다.

## 비용

SandRun은 SandRun 러너에서 시작하는 CI 작업당 5크레딧을 부과합니다. 작업을 실행하기 전에 [결제 계정을 연결하세요](/ko/guide/accounts-billing#set-up-billing). OwnSand는 SandRun이 만드는 샌드박스에 일반 [사용 요금](/ko/guide/accounts-billing/prices)을 적용합니다. SandRun은 Delino 릴레이를 통해 샌드박스에 연결하므로 개발 세션의 명령 출력과 파일 전송은 릴레이 데이터로 집계됩니다.

## 페이지 찾기

| 작업                                               | 페이지                                              |
| -------------------------------------------------- | --------------------------------------------------- |
| SandRun을 설정하고 첫 명령어 실행                  | [빠른 시작](/ko/guide/sandrun/quickstart)           |
| 기기 풀 확인                                       | [OwnSand 기기 사용](/ko/guide/sandrun/ownsand-link) |
| 작업에 필요한 도구가 포함된 이미지 빌드            | [러너 이미지](/ko/guide/sandrun/images)             |
| 리소스, 시간 제한, 우선순위 설정                   | [러너 프로필](/ko/guide/sandrun/profiles)           |
| CI 작업 실행                                       | [GitHub Actions](/ko/guide/sandrun/github-actions)  |
| 내 컴퓨터에서 다른 시스템으로 빌드하고 테스트      | [개발 세션](/ko/guide/sandrun/dev-sessions)         |
| 코딩 에이전트가 개발 세션을 사용하도록 설정        | [MCP 서버](/ko/guide/sandrun/mcp)                   |
| 작업이 대기하거나 끝난 이유 파악                   | [대기열과 러너](/ko/guide/sandrun/queue)            |
| 멤버, 키, 설정 관리                                | [조직](/ko/guide/sandrun/organization)              |
| 명령어와 플래그 찾아보기                           | [CLI 레퍼런스](/ko/guide/sandrun/cli)               |
| Go 프로그램에서 개발 세션 사용                     | [Go SDK](/ko/guide/sandrun/go-sdk)                  |
| SandRun이 무엇을 저장하고 누가 읽을 수 있는지 확인 | [보안 및 데이터](/ko/guide/sandrun/security)        |
| 문제 해결                                          | [문제 해결](/ko/guide/sandrun/troubleshooting)      |
