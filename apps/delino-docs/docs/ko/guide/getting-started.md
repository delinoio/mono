# 시작하기

작업에 맞는 제품을 선택하고 계정과 하드웨어를 준비한 다음 해당 제품의 가이드를 따라 진행하세요.

## 제품 선택

| 작업                                                     | 제품                                                                   |
| -------------------------------------------------------- | ---------------------------------------------------------------------- |
| 하나의 엔드포인트를 통해 모델 요청 전송                  | [Delino Gateway](/ko/guide/gateway)                                    |
| 호스팅형 게이트웨이 사용 또는 하이브리드 게이트웨이 관리 | [Gateway Cloud](/ko/guide/gateway/cloud)                               |
| 보유한 기기에 격리된 샌드박스 생성                       | [OwnSand](/ko/guide/ownsand)                                           |
| 기기에서 CI 작업 또는 개발 세션 실행                     | 먼저 [OwnSand](/ko/guide/ownsand), 그다음 [SandRun](/ko/guide/sandrun) |
| 샌드박스에서 코딩 에이전트에게 작업 요청                 | [SandCrew](/ko/guide/sandcrew)                                         |
| 작업 예약 또는 승인 대기                                 | [SandFlow](/ko/guide/sandflow)                                         |
| 데스크톱에서 에이전트와 기기 관리                        | [DeliDev](/ko/guide/delidev)                                           |
| 개인 메모 저장 및 미리 알림 관리                         | 접근 권한이 있는 사용자를 위한 [Lino](/ko/guide/lino)                  |
| 데스크톱 애플리케이션에 코딩 에이전트 추가               | [BYOA](/ko/guide/byoa)                                                 |

## 요구 사항 확인

| 제품           | Delino 계정 | 결제 계정            | 기타 요구 사항                                                                                                                                                                                       |
| -------------- | ----------- | -------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | 불필요      | 불필요               | Linux 호스트 및 PostgreSQL 데이터베이스                                                                                                                                                              |
| Gateway Cloud  | 필요        | 호스팅형 추론에 필요 | 호스팅형 추론에는 본인의 제공업체 자격 증명, 하이브리드 모드에는 로컬 게이트웨이 필요                                                                                                                |
| OwnSand        | 필요        | 필요                 | 하드웨어 가상화를 지원하는 Linux, macOS 또는 Windows 컴퓨터                                                                                                                                          |
| SandRun        | 필요        | OwnSand를 통해 사용  | 기기가 하나 이상 있는 OwnSand 조직이 필요합니다. GitHub Actions 작업에는 GitHub 조직과 [서비스 연결](/ko/guide/accounts-billing#set-up-billing)도 필요합니다.                                        |
| SandCrew       | 필요        | OwnSand를 통해 사용  | 공급업체 자격 증명과 허용된 SandRun 개발 세션 프로필 또는 OwnSand 샌드박스(CLI 또는 MCP 사용)                                                                                                        |
| SandFlow       | 필요        | OwnSand를 통해 사용  | [서비스 연결](/ko/guide/accounts-billing#set-up-billing), Linux 러너 프로필(TypeScript 워크플로용 SJE JavaScript 런타임이 포함된 Linux 이미지) 또는 OwnSand 직접 사용, 에이전트 작업용 SandCrew 설정 |
| DeliDev        | 필요        | 제품에 따라 다름     | 데스크톱 설치 프로그램 및 사용하는 제품에 대한 접근 권한                                                                                                                                             |
| Lino           | 필요        | AI 작업 시 필요      | Lino 빌드가 필요합니다. AI 작업을 실행할 컴퓨터를 설정하려면 OwnSand 결제 설정이 필요합니다.                                                                                                         |
| BYOA           | 불필요      | 불필요               | 코딩 에이전트가 설치되어 있어야 합니다. 애플리케이션을 빌드하려면 Rust, Node.js 및 Tauri 3도 필요합니다.                                                                                             |

결제 계정에는 월 $10의 구독이 필요합니다. [계정 및 결제](/ko/guide/accounts-billing)에서 결제 계정에 대한 설명을, [요금 및 사용량](/ko/guide/accounts-billing/prices)에서 요금 목록을 확인할 수 있습니다.

자체 호스팅 Gateway 또는 BYOA를 사용하려면 해당 제품 가이드로 바로 이동하세요. 호스팅형 제품을 사용하려면 [Delino Console 접근](/ko/guide/getting-started/console)을 확인하세요. 조직에서 OwnSand, SandRun, SandFlow 또는 Gateway Cloud 호스팅형 추론을 사용하는 경우에만 결제 설정 단계를 따르세요.

## 로그인 {#sign-in}

[Delino Console](https://console.delino.io)에 로그인하세요. Delino에서 개인 조직을 자동으로 생성합니다.

로그인하면 콘솔에서 개인 조직이 열립니다. 로그인 방법은 [Delino 계정](/ko/guide/accounts-billing/account)을 참조하세요.

## 조직 생성 또는 가입 {#organization}

조직은 모든 제품에서 하나의 멤버 목록을 공유합니다. OwnSand는 기기와 샌드박스를 관리합니다. SandRun은 러너 프로필과 연동을 관리합니다. 제품 링크를 열면 개인 조직으로 이동합니다. 팀과 함께 작업하려면 먼저 Delino Console에서 팀 조직을 선택한 다음 해당 조직에서 제품을 여세요.

- 팀을 만들려면 **조직 만들기**를 선택하고 이름과 URL을 입력하세요. 조직을 만든 사람이 소유자가 됩니다.
- 팀 소유자 또는 관리자는 **설정** → **멤버**에서 초대할 이메일 주소를 입력해 초대 링크를 공유합니다. 초대받은 사람은 인증된 기본 이메일이 일치하는 계정으로 로그인해 7일 이내에 초대를 수락해야 합니다.
- 소유자는 모든 제품에 대한 관리자 권한을 갖습니다. 조직 관리자를 포함한 나머지 멤버에게는 소유자가 **설정** → **권한**에서 제품별로 접근 권한을 부여합니다.

OwnSand 조직에는 처음부터 결제 계정이 필요합니다. 결제 계정이 없으면 OwnSand에서 새 기기 등록과 샌드박스 및 스냅샷 생성을 거부합니다. 다음과 같이 결제 계정을 준비하세요.

1. [Delino Accounts](https://accounts.delino.io)에서 결제 계정을 생성하고 구독을 시작하세요.
2. Delino Accounts의 결제 계정에서 **조직**을 여세요. 조직 슬러그를 입력하고 **서비스 연결**을 선택하세요.

전체 절차는 [계정 및 결제](/ko/guide/accounts-billing#set-up-billing)를 참조하세요.

## 명령줄 도구 설치

대부분의 작업은 Delino Console에서 수행할 수 있습니다. 다음 도구는 필요할 때 다운로드하세요.

- **OwnSand 기기 에이전트:** 샌드박스를 실행하는 각 컴퓨터에 설치합니다.
- **[Delino CLI](/ko/guide/getting-started/cli):** 스크립트, 파일 전송, 개발 세션, SandCrew 세션, SandFlow 워크플로 및 Delino MCP 서버에 사용합니다.
- **Delino Gateway:** 게이트웨이를 실행하는 서버에 설치합니다.

[다운로드](/ko/guide/getting-started/downloads)에서 파일 목록과 파일을 확인, 설치, 업데이트 및 제거하는 방법을 확인할 수 있습니다.

## 제품별 가이드로 계속 진행

1. **OwnSand:** [기기 추가 및 샌드박스 생성](/ko/guide/ownsand).
2. **SandRun:** [러너 프로필 생성](/ko/guide/sandrun).
3. **Delino Gateway:** [게이트웨이 시작 및 테스트 요청 전송](/ko/guide/gateway).
4. **BYOA:** [에이전트를 실행하는 간단한 애플리케이션 빌드](/ko/guide/byoa/quickstart).
5. **SandCrew:** [프로필 사용 허용 및 코딩 에이전트 연결](/ko/guide/sandcrew/setup).
6. **SandFlow:** [워크플로 실행](/ko/guide/sandflow).
7. **DeliDev:** [데스크톱 앱 설치](/ko/guide/delidev/installation).
8. **Lino:** [첫 메모 저장](/ko/guide/lino).
9. **Gateway Cloud:** [호스팅형 추론 또는 하이브리드 모드 설정](/ko/guide/gateway/cloud).

## 도움 받기 {#get-help}

문제를 신고하려면 [GitHub 이슈를 등록하세요](https://github.com/delinoio/mono/issues/new). GitHub 이슈는 공개됩니다. 다음 정보를 포함하세요.

- 제품 이름과 버전 또는 콘솔 이름.
- 명령줄 도구나 에이전트를 사용하는 경우 운영 체제와 프로세서 아키텍처.
- 문제 재현 단계, 예상 결과 및 실제 결과.
- 전체 오류 메시지.

API 키, 토큰, 초대 링크, 청구서 또는 기타 비공개 데이터는 포함하지 마세요.

보안 문제는 공개 이슈로 등록하지 마세요. 대신 [GitHub에서 비공개로 신고하세요](https://github.com/delinoio/mono/security/advisories/new).
