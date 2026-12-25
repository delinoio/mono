# 시작하기

작업에 맞는 제품을 선택하고 계정과 하드웨어를 준비한 다음 해당 제품의 가이드를 따라 진행하세요.

## 제품 선택

| 작업                                                | 제품                                                                   |
| --------------------------------------------------- | ---------------------------------------------------------------------- |
| 단일 엔드포인트를 통해 모델 요청 전송               | [Delino Gateway](/ko/guide/gateway)                                    |
| 보유한 기기에 격리된 샌드박스 생성                  | [OwnSand](/ko/guide/ownsand)                                           |
| 기기에서 CI 작업, 코딩 에이전트 또는 개발 세션 실행 | 먼저 [OwnSand](/ko/guide/ownsand), 그다음 [SandRun](/ko/guide/sandrun) |
| 데스크톱 애플리케이션에 코딩 에이전트 추가          | [BYOA](/ko/guide/byoa)                                                 |

## 요구 사항 확인

| 제품           | Delino 계정 | 결제 계정           | 기타 요구 사항                                                                                           |
| -------------- | ----------- | ------------------- | -------------------------------------------------------------------------------------------------------- |
| Delino Gateway | 불필요      | 불필요              | Linux 호스트 및 PostgreSQL 데이터베이스                                                                  |
| OwnSand        | 필요        | 필요                | 하드웨어 가상화를 지원하는 Linux, macOS 또는 Windows 컴퓨터                                              |
| SandRun        | 필요        | OwnSand를 통해 사용 | 기기가 하나 이상 있는 OwnSand 조직. GitHub Actions 작업을 실행하려면 GitHub 조직도 필요합니다.           |
| BYOA           | 불필요      | 불필요              | 코딩 에이전트가 설치되어 있어야 합니다. 애플리케이션을 개발하려면 Rust, Node.js 및 Tauri 3이 필요합니다. |

결제 계정을 사용하려면 월 10달러의 구독이 필요합니다. [계정 및 결제](/ko/guide/accounts-billing)에서 결제 계정에 관한 설명을 확인하고 [요금 및 사용량](/ko/guide/accounts-billing/prices)에서 요금을 확인할 수 있습니다.

Delino Gateway 또는 BYOA를 선택했다면 지금 [Delino Gateway 가이드](/ko/guide/gateway) 또는 [BYOA 가이드](/ko/guide/byoa)로 이동하세요. 다음 섹션은 OwnSand와 SandRun에 해당합니다.

## 로그인 {#sign-in}

1. [OwnSand 콘솔](https://ownsand.delino.io) 또는 [SandRun 콘솔](https://sandrun.delino.io)을 엽니다.
2. 로그인 페이지가 열리지 않으면 **Delino로 로그인**을 선택합니다.
3. 로그인하거나 계정을 만듭니다. 두 콘솔과 [Delino Accounts](https://accounts.delino.io)에서 동일한 계정을 사용할 수 있습니다.

로그인하면 콘솔에 소속 조직이 표시됩니다. 로그인 방법은 [Delino 계정](/ko/guide/accounts-billing/account)을 참조하세요.

## 조직 만들기 또는 가입하기 {#organization}

조직은 기기 또는 러너와 구성원을 관리하는 단위입니다. OwnSand와 SandRun은 조직과 구성원 목록이 각각 별도로 관리됩니다.

- **조직을 만들려면:** **조직 만들기**를 선택하고 이름을 입력합니다. 조직을 만든 사용자가 소유자가 됩니다.
- **조직에 가입하려면:** 관리자가 보낸 초대 링크를 열고 초대를 수락합니다. 콘솔의 조직 목록에 링크를 붙여넣을 수도 있습니다.

OwnSand 조직에는 처음부터 결제 계정이 필요합니다. 결제 계정이 없으면 OwnSand에서 새 기기 추가, 샌드박스 생성 및 스냅샷 생성을 허용하지 않습니다. 다음과 같이 결제 계정을 준비하세요.

1. [Delino Accounts](https://accounts.delino.io)에서 결제 계정을 만들고 구독을 시작합니다.
2. OwnSand 콘솔에서 **설정**을 연 다음 **결제 및 사용량**을 엽니다. **결제 계정 연결**을 선택합니다.

전체 절차는 [계정 및 결제](/ko/guide/accounts-billing#set-up-billing)에서 확인할 수 있습니다.

## 명령줄 도구 설치

대부분의 작업은 명령줄 도구 없이 콘솔에서 수행할 수 있습니다. 다음과 같은 경우에는 해당 도구를 다운로드해야 합니다.

- **OwnSand 기기 에이전트:** 샌드박스를 실행하는 각 컴퓨터에 필요합니다.
- **OwnSand CLI 및 SandRun CLI:** 스크립트, 파일 전송, 개발 세션 및 SandRun의 MCP 서버에 필요합니다.
- **Delino Gateway:** 게이트웨이를 실행하는 서버에 필요합니다.

[다운로드](/ko/guide/getting-started/downloads)에서 파일 목록과 파일을 검증, 설치, 업데이트 및 제거하는 절차를 확인할 수 있습니다.

## 제품별 가이드로 계속 진행하기

1. **OwnSand:** [기기 추가 및 샌드박스 생성](/ko/guide/ownsand).
2. **SandRun:** [OwnSand 연결 및 러너 프로필 생성](/ko/guide/sandrun).
3. **Delino Gateway:** [게이트웨이 시작 및 테스트 요청 전송](/ko/guide/gateway).
4. **BYOA:** [에이전트를 실행하는 간단한 애플리케이션 만들기](/ko/guide/byoa/quickstart).

## 도움 받기 {#get-help}

문제를 신고하려면 [GitHub 이슈를 등록하세요](https://github.com/delinoio/mono/issues/new). GitHub 이슈는 공개됩니다. 다음 정보를 포함하세요.

- 제품 이름과 버전 또는 콘솔 이름.
- 명령줄 도구나 에이전트를 사용하는 경우 운영 체제와 프로세서 아키텍처.
- 문제 재현 단계, 예상 결과 및 실제 결과.
- 전체 오류 메시지.

API 키, 토큰, 초대 링크, 청구서 또는 기타 비공개 데이터는 포함하지 마세요.

보안 문제는 공개 이슈로 등록하지 마세요. 대신 [GitHub에서 비공개로 신고하세요](https://github.com/delinoio/mono/security/advisories/new).
