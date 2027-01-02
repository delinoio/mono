# 빠른 시작

이 가이드에서는 SandRun을 설정하고 개발 세션에서 명령을 실행합니다.

## 시작하기 전에

다음 항목이 필요합니다.

- 온라인 상태인 Linux 기기가 있는 OwnSand 조직. 기기에 Linux 기본 이미지가 있어야 하고, 기기의 한도가 vCPU 2개, 메모리 2048 MiB, 디스크 10 GiB를 허용해야 합니다. [OwnSand 빠른 시작](/ko/guide/ownsand/quickstart)에서 기기를 추가하고 결제 계정을 연결하는 방법을 설명합니다.
- 해당 조직의 SandRun 관리자 권한.
- 컴퓨터에 설치된 `git`.

## 1. 조직 선택

[Delino Console](https://console.delino.io)에 로그인하세요. 개인 조직이 자동으로 생성됩니다. 기기를 소유한 조직을 선택하세요.

소유자는 모든 제품의 관리자입니다. 조직 관리자를 포함한 다른 멤버에게는 소유자가 **설정** → **권한**에서 제품별로 접근 권한을 부여합니다.

## 2. 기기 풀 확인

SandRun은 같은 조직의 OwnSand 기기를 사용합니다. SandRun에 OwnSand API 키를 전달할 필요가 없습니다.

**SandRun** → **개요**를 열고 **기기 풀**에서 Linux 기기가 온라인인지 확인하세요.

## 3. 러너 프로필 생성

1. **러너 프로필**을 열고 **러너 프로필 만들기**를 선택하세요.
2. 다음 값을 입력하고 나머지 항목은 기본값으로 유지하세요.

   | 필드                  | 값                                  |
   | --------------------- | ----------------------------------- |
   | **이름**              | `linux-dev`                         |
   | **워크로드 유형**     | **개발 세션**                       |
   | **게스트 OS**         | **Linux**                           |
   | **워크스페이스 경로** | `/root/work`                        |
   | **소스**              | **게스트 OS의 OwnSand 기본 이미지** |
   | **vCPU 수**           | `2`                                 |
   | **메모리(MiB)**       | `2048`                              |
   | **디스크(GiB)**       | `10`                                |

3. **프로필 만들기**를 선택하세요.

OwnSand의 Linux 기본 이미지에는 BusyBox의 기본 명령만 있습니다. 이 가이드를 따라 하기에는 충분하지만, 실제 작업에는 [더 큰 이미지를 빌드하세요](/ko/guide/sandrun/images).

## 4. 개인 API 키 생성

1. **API 키**를 열고 **API 키 만들기**를 선택하세요.
2. 이름을 입력하고 **만료 기간**에서 기간을 선택한 다음 **키 만들기**를 선택하세요.
3. 키를 복사하세요. 콘솔은 키를 한 번만 보여 줍니다. 키는 `sandrun_`으로 시작합니다.

## 5. CLI 설치

[Delino CLI 릴리스](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)에서 컴퓨터에 맞는 파일을 다운로드합니다. 파일 이름은 `delino-<system>-<architecture>` 형식입니다. 릴리스에는 다운로드한 파일을 검증하는 데 쓰는 `SHA256SUMS`도 있습니다.

Linux와 macOS에서는 다음과 같이 파일을 설치합니다.

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
delino version
```

Windows에서는 `delino-windows-<architecture>.exe`의 이름을 `delino.exe`로 변경하고 `PATH`에 있는 디렉터리로 옮깁니다.

`delino version`은 버전 번호를 출력합니다.

## 6. CLI에 키 전달

**OwnSand** → **설정**에서 조직 ID를 복사하세요. SandRun도 같은 ID를 사용합니다. URL의 조직 이름은 ID가 아닌 슬러그입니다.

Bash에서는 다음과 같이 실행합니다.

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

macOS의 기본 셸인 zsh에서는 첫 번째 줄만 다릅니다.

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

PowerShell 7.1 이상에서는 다음과 같이 실행합니다.

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
delino sandrun org use <organization-id>
```

`delino sandrun org use`는 조직 ID를 기본값으로 저장합니다. 키가 담긴 변수는 현재 터미널에서만 사용할 수 있습니다.

## 7. 명령 실행

1. 개발 세션용 프로필 목록을 조회하세요. 출력에 `linux-dev`가 있습니다.

   ```sh
   delino sandrun session profiles
   ```

2. 개발 세션을 생성하고 실행될 때까지 기다리세요.

   ```sh
   delino sandrun session create --wait 10m linux-dev
   ```

   명령은 세션 정보를 출력합니다. 상태는 `REQUEST_STATE_RUNNING`입니다. `dev_session_id` 값을 복사하세요.

3. Git 저장소의 디렉터리를 열고 그 안의 파일을 세션으로 복사하세요.

   ```sh
   delino sandrun session sync <session-id>
   ```

   출력의 마지막 줄에 파일 수가 표시됩니다. 예: `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. 명령을 실행하세요. 명령은 워크스페이스에서 시작하므로 내 파일 목록이 나옵니다.

   ```sh
   delino sandrun session exec <session-id> -- ls -l
   ```

5. 세션을 삭제하세요.

   ```sh
   delino sandrun session delete <session-id>
   ```

결과가 다르게 나오는 단계가 있으면 [문제 해결](/ko/guide/sandrun/troubleshooting)을 참조하세요.

## 다음 단계

- [러너 이미지](/ko/guide/sandrun/images)에서는 이미지에 도구를 추가하는 방법을 설명합니다.
- [GitHub Actions](/ko/guide/sandrun/github-actions)에서는 GitHub 조직을 연결합니다.
- [MCP 서버](/ko/guide/sandrun/mcp)를 사용하면 코딩 에이전트가 개발 세션을 사용할 수 있습니다.
