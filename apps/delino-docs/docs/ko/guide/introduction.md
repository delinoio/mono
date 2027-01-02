# 소개

Delino를 사용하면 모델 제공업체를 연결하고, 보유한 하드웨어에서 빌드와 코딩 에이전트를 실행하거나, 개인 메모를 남기고 할 일을 관리할 수 있습니다. 하려는 작업에 맞는 제품부터 시작하세요.

## 제품

| 제품                                       | 용도                                                                                                                   |
| ------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/ko/guide/gateway)        | 애플리케이션에서 하나의 엔드포인트로 여러 모델 제공업체에 접근할 수 있습니다. 라우팅 경로, 키, 예산은 직접 관리합니다. |
| [OwnSand](/ko/guide/ownsand)               | 보유한 Linux, macOS, Windows 기기로 프라이빗 샌드박스 클라우드를 구축합니다.                                           |
| [SandRun](/ko/guide/sandrun)               | OwnSand 조직의 기기에서 GitHub Actions 작업과 개발 세션을 실행합니다.                                                  |
| [SandCrew](/ko/guide/sandcrew)             | 샌드박스에서 코딩 에이전트와 함께 작업하고 채팅에서 변경 사항을 검토합니다.                                            |
| [SandFlow](/ko/guide/sandflow)             | 명령어, 에이전트, 승인 절차를 조합해 반복 실행할 수 있는 워크플로를 만듭니다.                                          |
| [DeliDev](/ko/guide/delidev)               | 데스크톱에서 세션, 실행 내역, 환경을 관리합니다.                                                                       |
| [Lino](/ko/guide/lino)                     | 기억을 저장하고 할 일을 추적합니다(Lino 접근 권한이 있는 사용자 대상).                                                 |
| [BYOA](/ko/guide/byoa)                     | 데스크톱 애플리케이션에 코딩 에이전트를 추가합니다. 에이전트는 사용자의 로그인 정보와 요금제를 사용해 실행됩니다.      |
| [계정 및 결제](/ko/guide/accounts-billing) | 하나의 계정으로 호스팅 서비스를 이용하고 선불 크레딧으로 사용료를 결제합니다.                                          |

### Delino Gateway

여러 애플리케이션이나 팀에서 모델 제공업체를 호출하는 경우 Delino Gateway를 사용하세요. 각 애플리케이션은 워크스페이스 키를 받아 모델 별칭으로 호출합니다. 애플리케이션을 변경하지 않고도 별칭에 연결된 제공업체, 모델 또는 자격 증명을 변경할 수 있습니다. 예산을 설정하고 개별 요청을 확인할 수도 있습니다.

Delino Gateway는 개발 프리뷰 단계입니다. PostgreSQL 데이터베이스를 갖춘 Linux 서버에서 직접 호스팅합니다. Delino는 호스팅형 프리뷰인 [Gateway Cloud](/ko/guide/gateway/cloud)도 제공합니다. 이 서비스를 이용하려면 Delino 계정이 필요합니다.

### OwnSand

사용자나 프로그램이 잠시 사용할 격리된 머신이 필요하고 보유한 컴퓨터에 여유 용량이 있다면 OwnSand를 사용하세요. 각 샌드박스는 보유한 기기 중 한 대에서 실행되는 가상 머신입니다. 콘솔, 명령줄 도구 또는 SDK로 샌드박스를 만들고 사용하고 삭제할 수 있습니다.

Delino는 각 샌드박스를 실행할 기기를 선택하고 접근을 제어하는 컨트롤 플레인을 호스팅합니다. 샌드박스 자체는 항상 사용자가 보유한 기기에서 실행됩니다.

### SandRun

보유한 기기에서 대기열에 쌓인 CI 작업과 다른 운영 체제에서 실행할 빌드를 처리해야 할 때 SandRun을 사용하세요. SandRun은 작업이나 세션마다 OwnSand 샌드박스를 하나씩 만들고 작업이 끝나면 삭제합니다.

### SandCrew와 SandFlow

에이전트 하나와 대화하려면 SandCrew를 사용하세요. 여러 에이전트, 명령어 또는 의사 결정이 필요할 수 있는 절차에는 SandFlow를 사용하세요. 예를 들어, 검사를 실행하도록 워크플로를 예약하고 검사에 실패하면 에이전트가 원인을 조사하기 전에 승인을 요청하도록 설정할 수 있습니다.

### DeliDev와 Lino

데스크톱 앱에서 팀의 작업을 관리하려면 DeliDev를 사용하세요. Lino는 별도의 개인 비서입니다. 작업을 실행하지 않고 자료를 저장만 해 둘 수도 있습니다. Lino가 작업을 실행하도록 하려면 컴퓨터를 설정하세요.

### BYOA

Codex나 Claude Code 같은 코딩 에이전트를 실행해야 하는 데스크톱 애플리케이션을 개발할 때는 BYOA by Delino("Bring Your Own Agent")를 사용하세요. BYOA는 사용자의 컴퓨터에서 에이전트를 찾아 실행하고 에이전트의 권한 요청을 표시합니다. 명령줄 도구, Tauri 플러그인, React 컴포넌트를 제공합니다.

## 제품 간 연동 방식

- Delino Gateway는 독립적으로 작동합니다. 직접 호스팅하는 게이트웨이에는 Delino 계정이 필요하지 않습니다.
- OwnSand도 독립적으로 작동합니다. Delino 계정, 조직, 결제 계정, 기기 한 대 이상이 필요합니다.
- SandRun은 OwnSand를 사용합니다. 모든 작업을 하나의 대기열에서 관리하므로 CI 작업과 개발 세션이 같은 기기를 사용할 수 있습니다.
- SandCrew는 OwnSand 샌드박스 또는 SandRun 개발 세션에서 실행됩니다. SandFlow는 OwnSand에서 직접 또는 SandRun을 통해 명령과 스크립트를 실행하고 SandCrew 에이전트 작업을 요청할 수 있습니다. 진행 상황을 확인하려면 작업을 시작한 제품을 여세요.
- [Delino Console](/ko/guide/getting-started/console)에서 팀의 접근 권한을 관리합니다. [Delino CLI](/ko/guide/getting-started/cli)를 사용하면 스크립트에서 OwnSand, SandRun, SandCrew, SandFlow 및 공용 MCP 서버에 접근할 수 있습니다.
- BYOA는 독립적으로 작동합니다. Delino 계정이 필요하지 않습니다.

### 예시: Linux 서버 한 대와 Mac 두 대

한 팀이 Linux 서버 한 대와 Mac 두 대를 보유하고 있습니다. 이 팀은 이 기기들을 CI, 코딩 에이전트 실행, 데스크톱 앱 테스트에 사용하려고 합니다.

1. 소유자가 Delino Console에서 팀을 만들고 OwnSand와 SandRun에 사용할 [결제 계정을 연결](/ko/guide/accounts-billing#set-up-billing)한 다음, 컴퓨터 세 대를 추가하고 각 컴퓨터의 사용 한도를 설정합니다.
2. 소유자가 팀 멤버 한 명에게 SandRun 관리자 권한을 부여합니다. 관리자는 같은 조직에서 GitHub를 연결합니다.
3. 관리자가 러너 프로필을 만듭니다. 예를 들어 `linux-build`에는 높은 우선순위를, `mac-test`에는 낮은 우선순위를 설정합니다.
4. 개발자가 커밋을 푸시합니다. 워크플로에서 `sandrun-linux-build` 레이블을 사용하므로 SandRun은 Linux 서버에 샌드박스를 만들고 그 안에서 작업을 실행합니다.
5. 노트북에서 실행 중인 코딩 에이전트가 macOS에서 변경 사항을 테스트해야 합니다. 에이전트는 개발 세션을 만들고 프로젝트를 샌드박스에 복사한 다음 Mac 한 대에서 테스트를 실행합니다.
6. Mac 두 대가 모두 사용 중이므로 이후 요청은 같은 대기열에서 기다립니다. SandRun은 우선순위가 가장 높은 요청부터 실행합니다.
7. 팀은 자체 서버에서 Delino Gateway도 실행합니다. 코딩 에이전트들은 하나의 모델 별칭으로 호출하고, 관리자는 에이전트들의 예산을 설정합니다. SandRun과 OwnSand에는 게이트웨이가 필요하지 않으며, 게이트웨이에도 두 제품이 필요하지 않습니다.

월말에는 결제 계정에서 이 모든 작업에 대한 OwnSand 사용량과 CI 작업에 대한 SandRun 요금을 확인할 수 있습니다. OwnSand는 기기, 멤버 또는 샌드박스 실행 시간에 대해 요금을 부과하지 않습니다. [요금 및 사용량](/ko/guide/accounts-billing/prices)을 참고하세요.

## 데이터 보관 위치

| 데이터                                                          | 위치                                                                                                                                            |
| --------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| 자체 호스팅 Gateway 데이터베이스, 사용자 계정 정보, 제공업체 키 | 사용자의 Delino Gateway 설치 환경에 보관됩니다. 호스팅 모드와 하이브리드 모드는 [Gateway Cloud](/ko/guide/gateway/cloud)를 참고하세요.          |
| BYOA 에이전트의 프롬프트와 세션                                 | 사용자의 컴퓨터와 에이전트의 모델 제공업체에 보관됩니다. Delino는 아무 데이터도 받지 않습니다.                                                  |
| 샌드박스 디스크와 로컬 스냅샷                                   | 샌드박스를 실행하는 기기에 보관됩니다.                                                                                                          |
| 내보낸 스냅샷                                                   | Delino가 관리하는 스토리지에 보관됩니다. 스냅샷은 내보낼 때만 기기 외부로 전송됩니다.                                                           |
| OwnSand 대화형 명령어의 출력과 파일                             | 네트워크 환경이 허용하는 경우 사용자의 컴퓨터와 기기 간에 직접 전송됩니다. 그렇지 않으면 Delino 릴레이가 데이터를 전달하며 저장하지는 않습니다. |
| SandCrew 대화와 채팅에 표시된 파일 변경 사항                    | SandCrew는 샌드박스가 종료된 후에도 [대화 기록](/ko/guide/sandcrew/sessions)을 보관합니다. 에이전트는 모델 제공업체에도 컨텍스트를 전송합니다.  |
| SandFlow 워크플로 정의, 메모리, 단계별 결과                     | SandFlow는 워크플로 소유자를 위해 [실행 기록](/ko/guide/sandflow/runs)을 보관합니다.                                                            |
| Lino 원본 자료와 생성된 문서                                    | Lino는 사용자의 계정에 저장합니다. 모델 요청 시 제공업체에 [발췌문](/ko/guide/lino/memories)이 전송될 수 있습니다.                              |
| 조직, 멤버, 기기, 샌드박스 목록                                 | Delino Accounts 및 사용 중인 제품 서비스(OwnSand, SandRun, SandCrew, SandFlow, Gateway Cloud)                                                   |
| 결제 계정, 사용량, 크레딧, 청구서                               | Delino Accounts에 보관됩니다. Paddle이 결제를 처리하고 결제 정보를 보관합니다.                                                                  |

## 소스 코드 및 라이선스

소스 코드는 [delinoio/mono](https://github.com/delinoio/mono) 저장소에 있습니다.

| 구성 요소                                          | 라이선스                                   |
| -------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                     | Apache License 2.0                         |
| Delino CLI 및 SDK                                  | Apache License 2.0                         |
| BYOA                                               | Apache License 2.0                         |
| 웹 콘솔, DeliDev 및 Lino 앱                        | Apache License 2.0                         |
| 호스팅 서버                                        | Functional Source License (`FSL-1.1-ALv2`) |
| OwnSand 기기 에이전트 및 샌드박스 내 보조 프로그램 | Functional Source License (`FSL-1.1-ALv2`) |

Functional Source License가 적용되는 각 버전의 라이선스는 Delino가 해당 버전을 공개한 날로부터 2년 후에 Apache License 2.0으로 변경됩니다. 전체 약관은 각 릴리스의 라이선스 파일에 있습니다.

## 다음 단계

- [시작하기](/ko/guide/getting-started)로 이동해 제품을 선택하고 계정을 준비하세요.
- 문제를 제보하거나 도움이 필요하시면 [support@delino.io](mailto:support@delino.io)로 이메일을 보내거나 [도움 받기](/ko/guide/getting-started#get-help)를 참고하세요.
