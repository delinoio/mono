# Delino Console

[Delino Console](https://console.delino.io)에 로그인하여 조직을 선택하고 제품을 여세요. Delino는 개인 조직을 자동으로 생성합니다. 마지막으로 팀에서 작업했더라도 다음 링크를 열면 항상 개인 조직으로 이동합니다.

- [OwnSand](https://console.delino.io/products/ownsand): 기기 및 샌드박스 관리
- [SandRun](https://console.delino.io/products/sandrun): 러너 프로필, GitHub Actions 및 개발 세션 관리
- [SandCrew](https://console.delino.io/products/sandcrew): 코딩 세션 및 에이전트 자격 증명 관리
- [SandFlow](https://console.delino.io/products/sandflow): 워크플로 및 실행 내역 관리
- [Gateway Cloud](https://console.delino.io/products/gateway): 호스팅형 및 하이브리드 게이트웨이 관리. [자체 호스팅 게이트웨이](/ko/guide/gateway)에는 별도의 콘솔과 사용자가 있습니다.

## 팀원에게 액세스 권한 부여하기

1. 팀을 선택하거나 **조직 만들기**를 선택하세요. 조직을 만든 사람이 소유자가 됩니다. 조직을 전환하기 전에 작업 내용을 저장하세요. 조직을 전환하면 콘솔이 새로고침됩니다.
2. **설정** → **멤버**에서 소유자 또는 조직 관리자가 초대할 사람의 이메일 주소를 입력하고 초대 링크를 비공개로 공유합니다. 초대를 받은 사람은 해당 주소를 인증된 기본 이메일 주소로 사용하여 로그인하고 7일 이내에 초대를 수락해야 합니다.
3. **설정** → **권한**에서 소유자가 필요한 각 제품에 대한 액세스 권한을 부여합니다. 소유자만 모든 제품에 대한 관리자 권한을 자동으로 받습니다. 조직 관리자도 제품별 권한을 별도로 받아야 합니다.
4. 초대를 받은 사람에게 팀을 선택하고 해당 팀의 카탈로그에서 제품을 열도록 안내하세요. 리소스가 보이지 않으면 새 리소스를 추가로 만들기 전에 계정, 조직 및 부여된 권한을 확인하세요.

예를 들어 개발자가 허용된 러너를 사용할 수 있도록 SandCrew 액세스 권한을 부여할 수 있습니다. 팀은 OwnSand API 키를 공유하거나 기기 관리 권한을 부여하지 않고도 같은 조직에서 [기기와 프로필을 준비](/ko/guide/sandcrew/setup)할 수 있습니다.

## 홈 화면에 콘솔 추가하기 {#home-screen}

브라우저의 **설치** 또는 **홈 화면에 추가** 메뉴에서 Delino Console을 설치할 수 있습니다. 제품 페이지나 초대 링크에서 설치했더라도 아이콘을 누르면 별도의 창에서 콘솔의 시작 페이지가 열립니다. 설치한 후에도 네트워크 연결이 필요하며, 평소처럼 로그인합니다.

## 멤버 및 결제 관리하기

조직 관리자는 일반 멤버를 초대하거나 제거할 수 있습니다. 소유자는 역할 변경, 소유권 이전, 팀 이름 변경 및 팀 삭제도 할 수 있습니다. 팀 소유자라면 팀을 떠나기 전에 소유권을 이전하세요. 먼저 [OwnSand 결제에 미치는 영향](/ko/guide/ownsand/organizations)을 확인하세요. OwnSand, SandRun, SandFlow, Gateway Cloud가 결제 계정에 연결되어 있다면 소유권을 이전하거나 팀을 삭제하기 전에 [연결을 해제하세요](/ko/guide/accounts-billing#change-link).

개인 계정과 결제 계정은 [Delino Accounts](https://accounts.delino.io)에서 관리하세요. 팀 초대는 [결제 계정 초대](/ko/guide/accounts-billing/members)와 다릅니다. 결제 설정을 여는 것만으로는 [결제 계정이 연결되지 않습니다](/ko/guide/accounts-billing#set-up-billing).
