# 결제 문제 해결

이 페이지에서는 Delino Accounts의 메시지와 OwnSand의 결제 관련 메시지를 원인, 해결 방법과 함께 설명합니다.

## 로그인

| 메시지                                                              | 원인                                                      | 해결 방법                                                                                      |
| ------------------------------------------------------------------- | --------------------------------------------------------- | ---------------------------------------------------------------------------------------------- |
| `Sign-in is unavailable because your browser blocks local storage.` | 브라우저가 로그인에 필요한 저장소를 차단합니다.           | 이 사이트의 사이트 데이터를 허용하거나 다른 브라우저 프로필을 사용하세요.                      |
| `Sign-in did not start. Check your connection and try again.`       | 로그인 서비스가 응답하지 않았습니다.                      | 네트워크와 콘텐츠 차단기를 확인한 후 다시 시도하세요.                                          |
| `The sign-in could not be completed. Sign in again.`                | 로그인 과정이 중단되었거나 시작한 지 너무 오래되었습니다. | **Delino로 로그인**을 다시 선택하세요. 초대 링크를 사용한 경우 로그인한 후 링크를 다시 여세요. |
| `Your session ended. Sign in again.`                                | 세션이 더 이상 유효하지 않습니다.                         | 다시 로그인하세요.                                                                             |

## 초대

| 메시지                                                                                                                                                                               | 원인                                                                                 | 해결 방법                                                                                                                                    |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------- |
| `the invitation was sent to another email address`                                                                                                                                   | 내 계정의 기본 이메일 주소가 초대받은 주소와 다릅니다.                               | 올바른 계정으로 로그인하거나, 내 이메일 주소로 초대해 달라고 요청하세요.                                                                     |
| `the invitation is no longer valid`                                                                                                                                                  | 초대가 만료되었거나 취소되었거나 이미 사용되었습니다.                                | 소유자 또는 관리자에게 새 초대를 요청하세요.                                                                                                 |
| `the caller is already a member of the billing account`                                                                                                                              | 이전에 초대를 수락했습니다.                                                          | **결제**를 열어 결제 계정을 확인하세요.                                                                                                      |
| `This page needs the link from an invitation email.`                                                                                                                                 | 주소에 초대 정보가 포함되어 있지 않습니다.                                           | 이메일에 있는 전체 링크를 여세요.                                                                                                            |
| `a pending invitation for this email address already exists`                                                                                                                         | 이미 이 주소로 초대했습니다.                                                         | 기다리거나, **초대 취소**를 선택한 후 다시 초대하세요.                                                                                       |
| `too many invitations; try again later`                                                                                                                                              | 24시간 동안 내가 보낸 초대가 30건을 넘었거나 한 주소로 보낸 초대가 5건을 넘었습니다. | 이전 초대를 보낸 시점부터 24시간이 지날 때까지 기다리세요.                                                                                   |
| 초대할 때 `We could not confirm that the invitation to <email address> was sent. If the address is in the pending list, revoke that invitation before you invite the address again.` | 서버가 이메일을 보냈는지 확인하지 못했습니다.                                        | **대기 중인 초대**를 확인하세요. 초대가 목록에 있으면 상대방에게 이메일을 확인해 달라고 하거나 초대를 취소하세요. 그런 다음 다시 시도하세요. |

## 구독 및 결제

| 메시지 또는 문제                                                                            | 원인                                                                                                  | 해결 방법                                                                                                |
| ------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| 상태가 계속 **결제 대기 중**으로 표시됨                                                     | 결제 페이지가 닫혔거나 Polar가 아직 결제를 확인하지 않았습니다.                                       | **결제 계속하기**를 선택하세요. 이미 결제했다면 기다리세요.                                              |
| `the billing account already has a subscription`                                            | 페이지에 이전 상태가 표시되고 있습니다.                                                               | 페이지를 새로고침하세요.                                                                                 |
| `add an email address to your Delino account before you start a subscription`               | Delino 계정에 이메일 주소가 없습니다. Polar가 영수증을 보내려면 이메일 주소가 필요합니다.             | Delino Accounts의 **프로필** 페이지에서 **이메일 변경**으로 이메일 주소를 추가한 다음 구독을 시작하세요. |
| 구독 상태가 **활성**이지만 크레딧이 없음                                                    | Polar는 크레딧을 따로 확인합니다.                                                                     | 몇 분 기다린 후 페이지를 새로고침하세요. 전액 할인된 결제에는 크레딧이 추가되지 않습니다.                |
| **충전**을 사용할 수 없음, `Top-ups need an active subscription.`                           | 구독이 활성 상태가 아닙니다.                                                                          | 구독을 시작하거나 결제 수단의 문제를 해결하세요.                                                         |
| `the payment provider rejected the top-up`                                                  | Polar가 결제 수단으로 요금을 청구하지 못했습니다.                                                     | 결제 수단을 확인한 후 다시 시도하세요.                                                                   |
| `a payment on the billing account is disputed; you can top up after the dispute is decided` | 이전 결제의 차지백이 아직 진행 중입니다.                                                              | 은행의 결정을 기다리세요. 결정이 나면 충전할 수 있습니다.                                                |
| `The payment result is unknown. Retry this top-up to check its result.`                     | Polar가 제때 응답하지 않았습니다.                                                                     | **충전 다시 시도**를 선택하세요. 두 번 청구되지 않습니다.                                                |
| `The safe retry period has ended.`                                                          | 처음 시도한 지 24시간이 넘었습니다.                                                                   | 먼저 **청구서**를 확인하세요. 해당 결제 내역이 없으면 **추가로 충전하기**를 선택하세요.                  |
| `This top-up can no longer be retried, and the retry started no charge.`                    | 첫 요청이 Delino에 도달하지 않았거나, 재시도가 24시간이 지난 후 도착했습니다.                         | **청구서**를 확인하세요. 해당 결제 내역이 없으면 **추가로 충전하기**를 선택하세요.                       |
| 자동 충전을 켰지만 꺼져 있음                                                                | 자동 충전이 두 번 연속 실패했습니다.                                                                  | 결제 수단의 문제를 해결한 후 자동 충전을 다시 켜세요.                                                    |
| 잔액이 부족한데도 자동으로 충전되지 않음                                                    | 월 한도에 도달했거나, 구독이 활성 상태가 아니거나, 자동 충전을 켠 후 사용 요금이 발생하지 않았습니다. | **월 한도 사용량**을 한도와 비교하세요. 지금 수동으로 크레딧을 충전하세요.                               |
| `the transaction has no invoice yet`                                                        | Polar가 아직 PDF를 만들지 않았습니다.                                                                 | 나중에 다시 시도하세요.                                                                                  |
| `Enter a credit amount, for example 25,000.`                                                | 크레딧 수량에 문자나 잘못된 구분 기호가 있습니다.                                                     | `25,000`처럼 10크레딧 단위로 입력하세요.                                                                 |

## 멤버 및 삭제

| 메시지                                                                | 원인                                                       | 해결 방법                                                                                         |
| --------------------------------------------------------------------- | ---------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| `the caller's role in the billing account does not allow this action` | 역할이 바뀌었거나, 현재 역할로는 이 작업을 할 수 없습니다. | 소유자 또는 관리자에게 문의하세요. [역할](/ko/guide/accounts-billing/members#roles)을 참조하세요. |
| `This item was not found, or you no longer have access to it.`        | 결제 계정이 삭제되었거나, 더 이상 멤버가 아닙니다.         | 소유자 또는 관리자에게 초대를 요청하세요.                                                         |
| `a billing account that owes $0.01 or more cannot be deleted`         | 결제 계정에 미납액이 있습니다.                             | 미납액이 $0.01(10크레딧) 미만이 될 때까지 크레딧을 충전하세요.                                    |
| `a billing account with linked organizations cannot be deleted`       | 아직 연결된 조직이 있습니다.                               | [각 조직의 연결을 해제하세요](/ko/guide/accounts-billing#change-link).                            |
| `a top-up payment is still awaiting confirmation`                     | Polar가 아직 충전 결제를 확인하지 않았습니다.              | 결제가 확인될 때까지 기다린 후 다시 시도하세요.                                                   |

## OwnSand 조직

결제 상태 때문에 작업이 허용되지 않으면 OwnSand가 다음 메시지 중 하나와 함께 작업을 거부합니다. 명령줄 도구와 SDK에는 두 번째 열의 문구가 표시되며, 메시지 끝에 Delino Accounts 주소가 붙습니다. 결제 문제를 해결하기 전에는 같은 요청을 다시 보내지 마세요.

| 콘솔 메시지의 시작 문구                                                | CLI 및 SDK 메시지의 시작 문구 | 원인                                                   | 해결 방법                                                                                                                       |
| ---------------------------------------------------------------------- | ----------------------------- | ------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------- |
| `No billing account is linked to this organization.`                   | `billing account required`    | 연결된 결제 계정이 없습니다.                           | 조직 소유자가 [결제 계정을 연결](/ko/guide/accounts-billing#set-up-billing)해야 합니다.                                         |
| `The linked billing account has no active subscription or no balance.` | `billing blocked`             | 구독이 활성 상태가 아니거나 잔액이 0크레딧 이하입니다. | [결제 계정을 복구하세요](/ko/guide/accounts-billing/non-payment#recover).                                                       |
| `This organization is suspended`                                       | `billing suspended`           | 조직이 3일 동안 차단되었습니다.                        | [결제 계정을 복구하세요](/ko/guide/accounts-billing/non-payment#recover). 그러면 OwnSand가 일시 중지했던 샌드박스를 재개합니다. |

콘솔에서 결제 계정을 연결할 때 다음 메시지가 표시될 수 있습니다.

| 메시지                                                       | 원인                                                 | 해결 방법                                            |
| ------------------------------------------------------------ | ---------------------------------------------------- | ---------------------------------------------------- |
| `You are not an owner or admin of any billing account.`      | 연결할 수 있는 결제 계정이 없습니다.                 | 결제 계정을 만들거나 **관리자** 역할을 요청하세요.   |
| `the organization is linked to another billing account`      | 조직 하나에는 결제 계정을 하나만 연결할 수 있습니다. | 먼저 현재 결제 계정의 연결을 해제하세요.             |
| `OwnSand is not available right now. Try again in a moment.` | OwnSand가 연결 여부를 확인하지 못했습니다.           | 1분 정도 기다린 후 같은 결제 계정을 다시 연결하세요. |

조직의 사용량을 찾을 수 없으면 조회하는 달(UTC 기준)을 확인하고 10분 동안 기다리세요. 결제 계정을 연결하기 전의 사용량은 표시되지 않으며 요금도 부과되지 않습니다.

위 방법으로 해결되지 않으면 [도움을 요청하세요](/ko/guide/getting-started#get-help). 결제 문제라면 거래 ID를 포함하되, 청구서나 결제 정보는 포함하지 마세요.
