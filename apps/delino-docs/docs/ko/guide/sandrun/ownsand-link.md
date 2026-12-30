# OwnSand 기기 사용

SandRun은 같은 조직의 OwnSand 기기를 사용합니다. SandRun에 OwnSand API 키를 전달할 필요가 없습니다.

[Delino Console](https://console.delino.io)에 로그인하세요. 개인 조직이 자동으로 생성됩니다. 기기를 소유한 조직을 선택하세요.

소유자는 모든 제품의 관리자입니다. 조직 관리자를 포함한 다른 멤버에게는 소유자가 **설정** → **권한**에서 제품별로 접근 권한을 부여합니다.

1. Delino Accounts에서 결제 계정을 연결한 다음 OwnSand에서 기기를 추가하세요. [OwnSand 빠른 시작](/ko/guide/ownsand/quickstart)과 [계정 및 결제](/ko/guide/accounts-billing)를 참조하세요.
2. **SandRun** → **개요**를 열고 기기 풀을 확인합니다.

## SandRun의 기기 사용 방식

- 각 러너를 실행할 기기는 OwnSand가 선택합니다. SandRun에서 이름으로 기기를 지정할 수는 없습니다.
- SandRun은 다른 사람이나 프로그램이 만든 샌드박스를 포함해 OwnSand 조직에 있는 모든 샌드박스의 리소스를 집계합니다. SandRun이 만들지 않은 샌드박스는 절대 삭제하지 않습니다.
- 기기 한도와 vCPU 초과 할당은 OwnSand 콘솔에서 변경합니다. SandRun은 이 값을 **개요** 페이지의 **기기 풀**에 표시합니다.
- 러너의 샌드박스는 직접 만든 샌드박스와 분리되어 있습니다. OwnSand 목록에 표시되지 않으며, 조직의 멤버와 API 키는 이 샌드박스에서 명령을 실행할 수 없습니다.

**경고:** 기기의 관리자 권한이 있는 사람은 SandRun 러너의 샌드박스를 포함해 그 기기의 샌드박스를 읽을 수 있습니다. 모든 작업을 봐도 되는 사람에게만 이 권한을 주세요.

## 다음 단계

- [러너 이미지](/ko/guide/sandrun/images)
- [러너 프로필](/ko/guide/sandrun/profiles)
