# 다운로드

명령줄 도구와 OwnSand 기기 에이전트는 GitHub Releases에서 각각 단일 실행 파일로 제공됩니다. 이 페이지에서는 파일을 선택하고 검증하는 방법과 도구를 설치, 업데이트 및 제거하는 방법을 설명합니다.

## 파일 선택

데스크톱 앱에 대해서는 [DeliDev 설치](/ko/guide/delidev/installation)를 참조하세요. `byoa` 명령어에 대해서는 [BYOA 가이드](/ko/guide/byoa/command-line)를 참조하세요. [SandCrew](/ko/guide/sandcrew)와 [SandFlow](/ko/guide/sandflow)는 CLI를 설치하지 않고도 브라우저에서 사용할 수 있습니다.

도구마다 릴리스가 별도로 제공됩니다. 릴리스 이름은 도구 이름, `@` 문자, 버전으로 구성됩니다. 예를 들면 `delino-cli@<version>`입니다. GitHub에서는 모든 도구의 릴리스 중 가장 최근에 나온 릴리스에만 **Latest** 레이블이 표시되므로 필요한 도구의 릴리스를 선택하세요.

| 도구                  | 릴리스                                                                                     | 라이선스                                   |
| --------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| Delino CLI            | [delino-cli](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | Apache License 2.0                         |
| OwnSand 기기 에이전트 | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| Delino Gateway        | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Apache License 2.0                         |

Delino CLI는 `delino` 명령어로 실행합니다. OwnSand 명령어(`delino ownsand`), SandCrew 명령어(`delino sandcrew`), SandFlow 명령어(`delino sandflow`), SandRun 명령어(`delino sandrun`) 및 Delino MCP 서버(`delino mcp`)가 포함되어 있습니다. Delino CLI는 기존의 개별 도구인 `ownsand`와 `sandrun`을 대체하며, 두 개별 도구의 새 버전은 더 이상 출시되지 않습니다.

Intel 및 AMD 프로세서에는 `amd64`를 사용하세요. Apple Silicon 및 기타 64비트 ARM 프로세서에는 `arm64`를 사용하세요.

| 시스템           | Delino CLI                 | OwnSand 기기 에이전트             |
| ---------------- | -------------------------- | --------------------------------- |
| Linux, `amd64`   | `delino-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `delino-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `delino-darwin-amd64`      | 제공되지 않음                     |
| macOS, `arm64`   | `delino-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `delino-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `delino-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway는 Linux용으로만 제공됩니다.

- **압축 파일:** `delino-gateway-v<version>-linux-amd64.tar.gz` 또는 `delino-gateway-v<version>-linux-arm64.tar.gz`. 압축 파일에는 실행 파일 `delino-gateway`와 라이선스 파일이 포함되어 있습니다.
- **컨테이너 이미지:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. Docker가 아키텍처를 선택합니다.

각 릴리스에는 라이선스 파일과 체크섬 목록인 `SHA256SUMS`도 포함되어 있습니다. 이 도구들은 Homebrew, WinGet 또는 Linux 패키지 저장소에서 제공되지 않습니다.

## 파일 및 체크섬 다운로드

같은 릴리스에서 시스템에 맞는 파일과 `SHA256SUMS`를 같은 디렉터리에 다운로드하세요. 브라우저나 명령어를 사용할 수 있습니다. 다음은 Apple Silicon이 탑재된 Mac용 Delino CLI를 다운로드하는 예시입니다. `<version>`을 릴리스 페이지에 표시된 버전으로 바꾸세요.

```sh
release="https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
curl -fLO "$release/delino-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

Windows의 PowerShell에서는 다음 명령어를 사용하세요.

```powershell
$release = "https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
Invoke-WebRequest "$release/delino-windows-amd64.exe" -OutFile delino-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## 다운로드한 파일 검증 {#check}

체크섬을 통해 파일이 온전히 다운로드되었으며 릴리스에 나열된 파일과 일치하는지 확인할 수 있습니다.

Linux에서는 다음 명령어를 사용하세요.

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

macOS에서는 다음 명령어를 사용하세요.

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

명령어를 실행하면 `delino-darwin-arm64: OK`와 같이 파일 이름과 `OK`가 출력되어야 합니다. `FAILED`가 출력되면 파일을 삭제하고 다시 다운로드하세요.

Windows에서는 첫 번째 줄에 파일 이름을 지정하세요.

```powershell
$file = "delino-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

마지막 명령어를 실행하면 `True`가 출력되어야 합니다.

## Linux 및 macOS에 설치

`PATH`에 포함된 디렉터리에 짧은 이름으로 파일을 설치하세요. 이 단계를 마치면 다운로드한 파일의 원래 이름은 더 이상 중요하지 않습니다.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 delino-darwin-arm64 /usr/local/bin/delino
```

다른 파일에도 같은 명령어를 사용하세요.

| 다운로드한 파일          | 설치 경로                      |
| ------------------------ | ------------------------------ |
| `delino-<system>`        | `/usr/local/bin/delino`        |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Delino Gateway의 경우 먼저 압축을 해제하세요.

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

설치를 확인하려면 새 터미널을 열고 다음 명령어 중 하나를 실행하세요.

```sh
delino version
ownsand-agent version
```

`delino help`는 명령어와 서비스 목록을 출력합니다.

### macOS와 Gatekeeper {#gatekeeper}

macOS용 파일은 Apple Developer ID로 서명되었으며 Apple의 공증을 받았습니다. 브라우저로 파일을 다운로드하면 macOS가 해당 파일에 다운로드 표시를 추가하고, 파일을 처음 실행할 때 Gatekeeper가 파일을 검사합니다. 파일은 이 검사를 통과하므로 다운로드 표시를 제거하거나 보안 설정을 변경할 필요가 없습니다. 처음 실행할 때는 macOS가 Apple에 공증 기록을 요청하므로 인터넷 연결이 필요할 수 있습니다.

macOS에서 파일을 검사할 수 없다는 메시지가 표시되면 **그래도 열기**를 선택하지 마세요. 체크섬을 다시 비교하고 릴리스 페이지에서 다운로드한 파일이 맞는지 확인하세요.

터미널에 `permission denied`가 표시되면 파일에 실행 권한이 없는 것입니다. 위의 `install` 명령어를 사용하거나 해당 파일에 `chmod +x`를 실행하세요.

## Windows에 설치

다음 명령어는 현재 사용자 계정에 Delino CLI를 설치하고 설치 디렉터리를 `Path`에 추가합니다.

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force delino-windows-amd64.exe "$dir\delino.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

새 터미널을 열고 `delino help`를 실행하세요. 나중에 파일을 업데이트할 때는 디렉터리를 `Path`에 다시 추가하지 마세요.

Windows용 파일에는 코드 서명이 없으므로 브라우저로 다운로드한 파일을 열 때 Windows에서 경고가 표시될 수 있습니다. 먼저 체크섬을 확인하세요. 다운로드 표시를 제거하려면 해당 파일에 `Unblock-File`을 실행하세요.

기기 에이전트는 Windows 서비스로 실행됩니다. 설치 방법은 [OwnSand 가이드](/ko/guide/ownsand)를 참조하세요.

## 도구에 접근 권한 부여 {#access}

Delino CLI는 서비스별로 API 키를 사용합니다.

- **OwnSand:** [OwnSand 콘솔](https://console.delino.io/products/ownsand)에서 **API 키**를 여세요. [개인 또는 조직 키](/ko/guide/ownsand/organizations#api-keys)를 생성하고 `OWNSAND_API_KEY`에 설정하세요.
- **SandRun:** [SandRun 콘솔](https://console.delino.io/products/sandrun)의 **API 키**에서 개인 키를 생성하고 `SANDRUN_API_KEY`에 설정하세요. 이 키는 SandRun 개발 세션과 SandRun MCP 작업에만 사용할 수 있습니다.
- **SandCrew 및 SandFlow:** Delino Console에는 이 두 서비스의 **API 키** 페이지가 없습니다. 등록된 Logto 테넌트와 애플리케이션에 맞게 `DELINO_LOGTO_ENDPOINT`와 `DELINO_LOGTO_APP_ID`를 설정한 뒤 `delino login`으로 Logto 사용자로 로그인해 CLI에서 개인 키를 생성하세요(기존 API 키로는 키를 관리할 수 없습니다). `--org`, `SANDCREW_ORG` 또는 `SANDFLOW_ORG`로 조직을 선택한 다음 `delino sandcrew api-key create --name <name>` 또는 `delino sandflow api-key create --name <name>`을 실행하고, 반환된 시크릿을 `SANDCREW_API_KEY` 또는 `SANDFLOW_API_KEY`에 설정하세요. 키 목록 조회와 폐기는 같은 명령 그룹의 `api-key list`와 `api-key revoke <api-key-id>`로 수행합니다. `SANDCREW_API_KEY`와 `SANDFLOW_API_KEY`는 저장된 Logto 로그인보다 우선하므로 `api-key` 명령을 실행하기 전에 `SANDCREW_API_KEY` 또는 `SANDFLOW_API_KEY`를 임시로 해제하세요. 등록된 Logto CLI 애플리케이션이 없다면 [Delino Console](https://console.delino.io)에서 SandCrew와 SandFlow를 사용하세요.

Bash에서 다음 명령어를 사용하면 입력한 키가 화면에 표시되지 않습니다.

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

CLI에는 모든 서비스에 한 번에 로그인하는 `delino login` 명령어도 있습니다. 배포된 실행 파일에는 기본 Logto 설정이 포함되어 있지 않으므로, 등록된 테넌트와 애플리케이션에 맞게 `DELINO_LOGTO_ENDPOINT`와 `DELINO_LOGTO_APP_ID`를 설정하지 않으면 `delino login`은 `logto: the tenant endpoint and the application ID are required` 오류와 함께 중단됩니다. 그렇지 않으면 API 키를 사용하거나 콘솔에서 작업을 수행하세요.

## 업데이트 {#update}

명령줄 도구는 자동으로 업데이트되지 않으며 새 버전이 나와도 알림을 보내지 않습니다. 도구를 업데이트하려면 새 파일을 다운로드하고 검증한 다음 기존 파일을 덮어쓰도록 설치하세요.

Linux에서 기기 에이전트를 업데이트하려면 새 파일을 설치하고 서비스를 다시 시작하세요.

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**경고:** 에이전트를 다시 시작하면 기기에서 실행 중인 모든 샌드박스가 종료됩니다. 기기에서 실행 중인 샌드박스가 없을 때까지 기다리세요. OwnSand 조직 설정의 **에이전트 버전 정책**에 따라 해당 조직의 기기에 설치할 버전이 결정됩니다. 에이전트에 대한 자세한 내용은 [OwnSand 가이드](/ko/guide/ownsand)를 참조하세요.

Delino Gateway를 업데이트하려면 먼저 [Delino Gateway 가이드](/ko/guide/gateway)를 읽어 보세요.

## 제거 {#uninstall}

1. 도구에서 사용한 키를 폐기하세요. OwnSand와 SandRun은 콘솔에서 **API 키**를 열어 폐기합니다. SandCrew와 SandFlow는 실행 파일과 설정 디렉터리를 삭제하기 전에 Logto 사용자로 로그인한 상태에서 `SANDCREW_API_KEY` 또는 `SANDFLOW_API_KEY`를 임시로 해제한 뒤 `delino sandcrew api-key revoke <api-key-id>` 또는 `delino sandflow api-key revoke <api-key-id>`를 실행하세요.

2. 실행 파일을 삭제하세요. Linux 및 macOS에서는 다음 명령어를 사용하세요.

   ```sh
   sudo rm /usr/local/bin/delino
   ```

   Windows에서는 `%LOCALAPPDATA%\Programs\Delino`에서 `delino.exe`를 삭제하세요.

3. 설정 디렉터리가 있으면 삭제하세요.

   | 시스템  | 디렉터리                               |
   | ------- | -------------------------------------- |
   | Linux   | `~/.config/delino`                     |
   | macOS   | `~/Library/Application Support/delino` |
   | Windows | `%AppData%\delino`                     |

기기 에이전트를 제거하기 전에 OwnSand 콘솔에서 해당 기기를 제거하세요. 기기에 대한 자세한 내용은 [OwnSand 가이드](/ko/guide/ownsand)를 참조하세요.

## 다음 단계

- [OwnSand 설정](/ko/guide/ownsand)
- [SandRun 설정](/ko/guide/sandrun)
- [Delino Gateway 시작](/ko/guide/gateway)
