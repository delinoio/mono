# 시작하기

작업에 맞는 제품을 선택하고 계정과 하드웨어를 준비한 다음 해당 제품의 가이드로 이어서 진행하세요.

## 제품 선택

| 작업                                       | 제품                                                                   |
| ------------------------------------------ | ---------------------------------------------------------------------- |
| 엔드포인트 하나로 모델 요청 전송           | [Delino Gateway](/ko/guide/gateway)                                    |
| 보유한 기기에 격리된 샌드박스 생성         | [OwnSand](/ko/guide/ownsand)                                           |
| 기기에서 CI 작업이나 개발 세션 실행        | 먼저 [OwnSand](/ko/guide/ownsand), 그다음 [SandRun](/ko/guide/sandrun) |
| 데스크톱 애플리케이션에 코딩 에이전트 추가 | [BYOA](/ko/guide/byoa)                                                 |

## 요구 사항 확인

| 제품           | Delino 계정 | 결제 계정           | 기타 요구 사항                                                                                         |
| -------------- | ----------- | ------------------- | ------------------------------------------------------------------------------------------------------ |
| Delino Gateway | 불필요      | 불필요              | Linux 호스트와 PostgreSQL 데이터베이스                                                                 |
| OwnSand        | 필요        | 필요                | 하드웨어 가상화를 지원하는 Linux, macOS 또는 Windows 컴퓨터                                            |
| SandRun        | 필요        | OwnSand를 통해 사용 | 기기가 하나 이상 있는 OwnSand 조직. GitHub Actions 작업을 실행하려면 GitHub 조직도 필요합니다.         |
| BYOA           | 불필요      | 불필요              | 코딩 에이전트가 설치되어 있어야 합니다. 애플리케이션을 개발하려면 Rust, Node.js, Tauri 3도 필요합니다. |

결제 계정에는 월 10달러의 구독이 필요합니다. 결제 계정에 대한 설명은 [계정 및 결제](/ko/guide/accounts-billing)에, 요금은 [요금 및 사용량](/ko/guide/accounts-billing/prices)에 있습니다.

Delino Gateway 또는 BYOA를 선택했다면 지금 [Delino Gateway 가이드](/ko/guide/gateway) 또는 [BYOA 가이드](/ko/guide/byoa)로 이동하세요. 다음 섹션은 OwnSand와 SandRun에 관한 내용입니다.

## 로그인 {#sign-in}

[Delino Console](https://console.delino.io)에 로그인하세요. 개인 조직이 자동으로 생성됩니다.

로그인하면 콘솔에 내 조직이 표시됩니다. 로그인 방법은 [Delino 계정](/ko/guide/accounts-billing/account)을 참조하세요.

## 조직 만들기 또는 가입하기 {#organization}

한 조직의 모든 제품이 멤버 목록을 공유합니다. OwnSand는 기기와 샌드박스를, SandRun은 러너 프로필과 통합을 관리합니다. 제품 링크는 개인 조직을 엽니다. 팀에서 작업하려면 Delino Console에서 팀 조직을 먼저 선택한 다음 해당 조직에서 제품을 여세요.

- 팀을 만들려면 **조직 만들기**를 선택하고 이름과 URL을 입력하세요. 조직을 만든 사람이 소유자가 됩니다.
- 팀 소유자나 관리자가 **설정** → **멤버**에서 멤버의 이메일 주소를 입력하고 초대 링크를 공유합니다. 받는 사람은 해당 주소를 인증된 기본 이메일로 사용하는 계정으로 로그인하고 7일 안에 초대를 수락해야 합니다.
- 소유자는 모든 제품의 관리자입니다. 조직 관리자를 포함한 다른 멤버에게는 소유자가 **설정** → **권한**에서 제품별로 접근 권한을 부여합니다.

OwnSand 조직에는 처음부터 결제 계정이 필요합니다. 결제 계정이 없으면 OwnSand가 새 기기, 샌드박스, 스냅샷을 거부합니다. 다음과 같이 결제 계정을 준비하세요.

1. [Delino Accounts](https://accounts.delino.io)에서 결제 계정을 만들고 구독을 시작합니다.
2. OwnSand 콘솔에서 **설정**, **결제 및 사용량**을 차례로 열고 **결제 계정 연결**을 선택합니다.

전체 절차는 [계정 및 결제](/ko/guide/accounts-billing#set-up-billing)를 참조하세요.

## 명령줄 도구 설치

대부분의 작업은 Delino Console에서 할 수 있습니다. 필요에 따라 다음 도구를 다운로드하세요.

- **OwnSand 기기 에이전트:** 샌드박스를 실행하는 각 컴퓨터에 필요합니다.
- **Delino CLI:** 스크립트, 파일 전송, 개발 세션, SandRun MCP 서버에 필요합니다.
- **Delino Gateway:** 게이트웨이를 실행하는 서버에 필요합니다.

파일 목록과 검증, 설치, 업데이트, 제거 방법은 [다운로드](/ko/guide/getting-started/downloads)를 참조하세요.

## 제품별 가이드로 계속 진행하기

1. **OwnSand:** [기기 추가 및 샌드박스 생성](/ko/guide/ownsand).
2. **SandRun:** [러너 프로필 만들기](/ko/guide/sandrun).
3. **Delino Gateway:** [게이트웨이 시작 및 테스트 요청 전송](/ko/guide/gateway).
4. **BYOA:** [에이전트를 실행하는 간단한 애플리케이션 만들기](/ko/guide/byoa/quickstart).

## 도움 받기 {#get-help}

문제를 신고하려면 [GitHub 이슈를 등록하세요](https://github.com/delinoio/mono/issues/new). GitHub 이슈는 공개됩니다. 다음 정보를 포함하세요.

- 제품 이름과 버전, 또는 콘솔 이름
- 명령줄 도구나 에이전트를 사용하는 경우 운영 체제와 프로세서 아키텍처
- 재현 단계, 예상한 결과, 실제 결과
- 전체 오류 메시지

API 키, 토큰, 초대 링크, 청구서 등 비공개 데이터는 포함하지 마세요.

보안 문제는 공개 이슈로 등록하지 마세요. 대신 [GitHub에서 비공개로 신고하세요](https://github.com/delinoio/mono/security/advisories/new).
