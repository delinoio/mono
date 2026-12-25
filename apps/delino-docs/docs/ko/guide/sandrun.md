# SandRun

SandRun은 OwnSand 조직의 기기에서 GitHub Actions 작업, 코딩 에이전트 세션, 개발 세션을 실행합니다. 각 작업이나 세션은 새 샌드박스를 받습니다. 작업이 끝나면 SandRun이 샌드박스를 삭제합니다.

## 작업 종류

| 작업                | 시작 방식                                                                     |
| ------------------- | ----------------------------------------------------------------------------- |
| GitHub Actions 작업 | 워크플로 작업이 러너 프로필의 라벨을 사용합니다.                              |
| 에이전트 세션       | Claude Code, Cursor 또는 Devin이 세션에 쓸 러너를 요청합니다.                 |
| 개발 세션           | 멤버나 코딩 에이전트가 다른 시스템에서 빌드하고 테스트할 샌드박스를 만듭니다. |

모든 작업은 하나의 대기열에서 기다립니다. 기기에 여유가 생기면 SandRun은 우선순위가 가장 높은 요청부터 시작합니다.

이 버전의 SandRun에는 다음 제한이 있습니다.

- 러너는 Linux 또는 macOS를 사용합니다. Windows 러너는 사용할 수 없습니다.
- GitHub Actions 작업에는 github.com의 GitHub 조직이 필요합니다. 개인 계정의 저장소는 지원하지 않습니다.
- 에이전트 세션에는 자체 호스팅 러너를 포함하는 공급업체 요금제가 필요합니다. OpenAI Codex 세션은 사용할 수 없습니다.

## 샌드박스 이미지 준비

OwnSand용으로 빌드하는 Linux 기본 이미지는 SandRun 작업에 쓰기에는 너무 작습니다. 러너에는 더 많은 소프트웨어가 있는 이미지가 필요합니다.

- **GitHub Actions 작업과 에이전트 세션**: 패키지 관리자, `curl` 또는 `wget`, `tar`, `sha256sum`이 있는 Linux 배포판을 사용하세요. 러너가 시작될 때 SandRun이 러너 프로그램을 설치합니다.
- **개발 세션**: 프로젝트를 빌드하고 테스트하는 데 필요한 도구를 설치하세요.

먼저 [더 큰 Linux 이미지를 준비](/ko/guide/ownsand)하세요. 그런 다음 샌드박스를 만들어 도구를 설치하고, 스냅샷을 저장하고, 그 스냅샷으로 템플릿을 만듭니다. 러너 프로필을 만들 때 소스로 **OwnSand 템플릿**을 선택하고 템플릿 ID를 입력합니다.

## SandRun 설정

1. [OwnSand에 기기를 추가합니다](/ko/guide/ownsand). OwnSand 콘솔의 **API 키**에서 키를 만듭니다.
2. [SandRun 콘솔](https://sandrun.delino.io)에 로그인하고 조직을 만듭니다.
3. **연동**을 열고 **OwnSand 연결**을 선택합니다. OwnSand 조직 ID와 API 키를 입력합니다.
4. 같은 페이지에서 GitHub Actions 작업에는 **GitHub 연결**을, 에이전트 세션에는 **에이전트 연동 만들기**를 선택합니다. 개발 세션에는 둘 다 필요하지 않습니다.
5. **러너 프로필**을 열고 프로필을 만듭니다. 프로필은 작업 종류, 운영 체제, 리소스, 우선순위를 정합니다.

## GitHub Actions 작업 실행

프로필의 라벨은 `sandrun-` 뒤에 프로필 이름을 붙인 것입니다. 이름이 `linux-build`인 프로필이라면 워크플로에 다음 라벨을 사용하세요.

```yaml
jobs:
  build:
    runs-on: sandrun-linux-build
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

작업마다 SandRun 라벨을 하나만 사용하세요. `self-hosted`는 추가할 수 있지만, 다른 라벨이 있는 작업은 SandRun이 무시합니다.

## 개발 세션 사용

1. 개발 세션용 러너 프로필을 만듭니다.
2. SandRun 콘솔의 **API 키**에서 개인 키를 만듭니다. 이 키는 개발 세션에만 사용할 수 있습니다.
3. [SandRun CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)를 설치하고 키를 전달합니다.

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   export SANDRUN_ORG=<organization-id>
   ```

4. 세션을 만들고, 현재 디렉터리를 세션으로 복사하고, 명령을 실행합니다.

   ```sh
   sandrun session profiles
   sandrun session create --wait 10m <profile-name>
   sandrun session sync <session-id>
   sandrun session exec <session-id> -- make test
   ```

5. 필요한 결과를 다운로드하고 세션을 삭제합니다.

   ```sh
   sandrun session download <session-id> <guest-path> <local-path>
   sandrun session delete <session-id>
   ```

## 코딩 에이전트 연결

SandRun CLI에는 MCP 서버가 들어 있습니다. 이를 사용하면 컴퓨터의 코딩 에이전트가 개발 세션을 만들고, 파일을 복사하고, 다른 운영 체제에서 명령을 실행할 수 있습니다. `SANDRUN_API_KEY`가 설정된 셸에서 에이전트를 시작하고, 에이전트의 MCP 설정에 다음 서버를 추가하세요.

```json
{
  "mcpServers": {
    "sandrun": {
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"]
    }
  }
}
```

설정 파일의 이름과 형식은 에이전트마다 다릅니다.

## 비용

이 버전의 SandRun은 요금을 받지 않습니다. SandRun이 만드는 샌드박스에는 OwnSand의 일반 [사용 요금](/ko/guide/accounts-billing)이 청구됩니다.
