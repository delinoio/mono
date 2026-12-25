# 빠른 시작

이 가이드에서는 SandRun을 설정하고 개발 세션에서 명령을 실행합니다. 개발 세션에는 GitHub 조직이나 에이전트 제공업체가 필요하지 않으므로 전체 과정을 가장 빠르게 확인할 수 있습니다.

## 시작하기 전에

다음 항목이 필요합니다.

- 온라인 상태의 Linux 디바이스가 있는 OwnSand 조직. 디바이스에는 Linux 기본 이미지가 있어야 하며, 리소스 한도는 vCPU 2개, 메모리 2048MiB, 디스크 10GiB를 허용해야 합니다. [OwnSand 빠른 시작](/ko/guide/ownsand/quickstart)에서 디바이스를 추가하고 결제 계정을 연결하는 방법을 설명합니다.
- API 키를 생성하기 위한 OwnSand 조직의 소유자 또는 관리자 역할.
- 컴퓨터에 설치된 `git`.

## 1. 조직 생성

1. [SandRun 콘솔](https://sandrun.delino.io)을 열고 **Delino로 로그인**을 선택합니다.
2. **조직 생성**을 선택하고 이름을 입력한 다음 **생성**을 선택합니다.

새 조직의 소유자가 됩니다. **개요** 페이지의 **SandRun 설정** 카드에 다음 단계가 표시됩니다.

## 2. OwnSand 연결

1. [OwnSand 콘솔](https://ownsand.delino.io)에서 **API 키**를 열고 **API 키 생성**을 선택한 다음 키를 복사합니다. 키는 `osk_`로 시작합니다.
2. SandRun 콘솔에서 **통합**을 열고 **OwnSand 연결**을 선택합니다.
3. **OwnSand 조직 ID**와 **OwnSand API 키**를 입력하고 **연결**을 선택합니다. 조직 ID는 OwnSand 콘솔 주소에서 `/orgs/` 뒤에 있는 UUID입니다.

연결 상태가 **활성**으로 표시되고 **개요** 페이지의 **디바이스 풀**에 디바이스 목록이 표시됩니다.

## 3. 러너 프로필 생성

1. **러너 프로필**을 열고 **러너 프로필 생성**을 선택합니다.
2. 다음 값을 입력하고 나머지 항목은 기본값으로 유지합니다.

   | 필드               | 값                                  |
   | ------------------ | ----------------------------------- |
   | **이름**           | `linux-dev`                         |
   | **워크로드 유형**  | **개발 세션**                       |
   | **게스트 OS**      | **Linux**                           |
   | **작업 공간 경로** | `/root/work`                        |
   | **소스**           | **게스트 OS의 OwnSand 기본 이미지** |
   | **vCPU 수**        | `2`                                 |
   | **메모리(MiB)**    | `2048`                              |
   | **디스크(GiB)**    | `10`                                |

3. **프로필 생성**을 선택합니다.

OwnSand의 Linux 기본 이미지에는 BusyBox의 기본 명령만 포함되어 있습니다. 이 가이드를 따라 하기에는 충분합니다. 실제 작업에는 [더 큰 이미지를 빌드하세요](/ko/guide/sandrun/images).

## 4. 개인 API 키 생성

1. **API 키**를 열고 **API 키 생성**을 선택합니다.
2. 이름을 입력하고 **만료까지의 시간**에서 기간을 선택한 다음 **키 생성**을 선택합니다.
3. 키를 복사합니다. 콘솔에는 키가 한 번만 표시됩니다. 키는 `sandrun_`으로 시작합니다.

## 5. CLI 설치

[SandRun CLI 릴리스](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)에서 컴퓨터에 맞는 파일을 다운로드합니다. 파일 이름은 `sandrun-<system>-<architecture>` 형식입니다. 릴리스에는 다운로드한 파일을 검증하기 위한 `SHA256SUMS`도 포함되어 있습니다.

Linux 및 macOS에서는 다음과 같이 파일을 설치합니다.

```sh
sudo install -m 0755 sandrun-<system>-<architecture> /usr/local/bin/sandrun
sandrun version
```

Windows에서는 `sandrun-windows-<architecture>.exe`의 이름을 `sandrun.exe`로 변경하고 `PATH`에 포함된 디렉터리로 이동합니다.

`sandrun version`은 버전 번호를 출력합니다.

## 6. CLI에 키 전달

조직 ID는 SandRun 콘솔 주소에서 `/orgs/` 뒤에 있는 UUID입니다.

Bash에서는 다음과 같이 실행합니다.

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

macOS의 기본 셸인 zsh에서는 첫 번째 줄만 다릅니다.

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

PowerShell 7.1 이상에서는 다음과 같이 실행합니다.

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
sandrun org use <organization-id>
```

`sandrun org use`는 조직 ID를 기본값으로 저장합니다. 키가 담긴 변수는 현재 터미널에서만 사용할 수 있습니다.

## 7. 명령 실행

1. 개발 세션용 프로필 목록을 조회합니다. 출력에 `linux-dev`가 포함되어 있습니다.

   ```sh
   sandrun session profiles
   ```

2. 개발 세션을 생성하고 실행될 때까지 기다립니다.

   ```sh
   sandrun session create --wait 10m linux-dev
   ```

   명령은 세션 정보를 출력합니다. 상태는 `REQUEST_STATE_RUNNING`입니다. `dev_session_id` 값을 복사합니다.

3. Git 저장소의 디렉터리를 열고 해당 디렉터리의 파일을 세션으로 복사합니다.

   ```sh
   sandrun session sync <session-id>
   ```

   출력의 마지막 줄에 파일 수가 표시됩니다. 예: `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. 명령을 실행합니다. 작업 공간에서 실행되므로 파일 목록이 표시됩니다.

   ```sh
   sandrun session exec <session-id> -- ls -l
   ```

5. 세션을 삭제합니다.

   ```sh
   sandrun session delete <session-id>
   ```

어느 단계에서든 예상한 결과가 나오지 않으면 [문제 해결](/ko/guide/sandrun/troubleshooting)을 참조하세요.

## 다음 단계

- [러너 이미지](/ko/guide/sandrun/images)에서는 이미지에 도구를 추가하는 방법을 설명합니다.
- [GitHub Actions](/ko/guide/sandrun/github-actions)에서는 GitHub 조직을 연결합니다.
- [에이전트 세션](/ko/guide/sandrun/agent-sessions)에서는 Claude Code, Cursor 또는 Devin을 연결합니다.
- [MCP 서버](/ko/guide/sandrun/mcp)를 사용하면 코딩 에이전트가 개발 세션을 사용할 수 있습니다.
