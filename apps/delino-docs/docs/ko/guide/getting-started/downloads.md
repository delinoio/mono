# 다운로드

명령줄 도구와 OwnSand 디바이스 에이전트는 GitHub Releases에서 각각 단일 실행 파일로 제공됩니다. 이 페이지에서는 파일을 선택하고 검증하고 설치하고 업데이트하고 제거하는 방법을 설명합니다.

## 파일 선택

이 페이지에서는 `byoa` 명령을 다루지 않습니다. 설치 방법은 [BYOA 가이드](/ko/guide/byoa/command-line)를 참조하세요.

각 도구는 별도로 릴리스됩니다. 릴리스 이름은 도구 이름, `@` 문자, 버전 순으로 구성됩니다. 예를 들어 `ownsand-cli@<version>`과 같습니다. GitHub의 **Latest** 레이블은 모든 도구의 릴리스 중 가장 최근 릴리스에만 표시되므로 필요한 도구의 릴리스를 선택하세요.

| 도구                      | 릴리스                                                                                     | 라이선스                                   |
| ------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| OwnSand CLI               | [ownsand-cli](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)       | Apache License 2.0                         |
| OwnSand 디바이스 에이전트 | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| SandRun CLI               | [sandrun-cli](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)       | Apache License 2.0                         |
| Delino Gateway            | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Apache License 2.0                         |

Intel 및 AMD 프로세서에는 `amd64`를 사용하세요. Apple Silicon 및 기타 64비트 ARM 프로세서에는 `arm64`를 사용하세요.

| 시스템           | OwnSand CLI                 | SandRun CLI                 | OwnSand 디바이스 에이전트         |
| ---------------- | --------------------------- | --------------------------- | --------------------------------- |
| Linux, `amd64`   | `ownsand-linux-amd64`       | `sandrun-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `ownsand-linux-arm64`       | `sandrun-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `ownsand-darwin-amd64`      | `sandrun-darwin-amd64`      | 제공되지 않음                     |
| macOS, `arm64`   | `ownsand-darwin-arm64`      | `sandrun-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `ownsand-windows-amd64.exe` | `sandrun-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `ownsand-windows-arm64.exe` | `sandrun-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway는 Linux에서만 사용할 수 있습니다.

- **압축 파일:** `delino-gateway-v<version>-linux-amd64.tar.gz` 또는 `delino-gateway-v<version>-linux-arm64.tar.gz`. 압축 파일에는 실행 파일 `delino-gateway`와 라이선스 파일이 들어 있습니다.
- **컨테이너 이미지:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. Docker가 아키텍처를 선택합니다.

각 릴리스에는 라이선스 파일과 체크섬 목록인 `SHA256SUMS`도 포함되어 있습니다. 이 도구들은 Homebrew, WinGet 또는 Linux 패키지 저장소에서 제공되지 않습니다.

## 파일 및 체크섬 다운로드

동일한 릴리스에서 시스템에 맞는 파일과 `SHA256SUMS`를 같은 디렉터리에 다운로드하세요. 브라우저나 명령을 사용할 수 있습니다. 다음 예시에서는 Apple Silicon이 탑재된 Mac용 OwnSand CLI를 다운로드합니다. `<version>`을 릴리스 페이지에 표시된 버전으로 바꾸세요.

```sh
release="https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
curl -fLO "$release/ownsand-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

Windows의 PowerShell에서는 다음 명령을 실행하세요.

```powershell
$release = "https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
Invoke-WebRequest "$release/ownsand-windows-amd64.exe" -OutFile ownsand-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## 다운로드한 파일 검증 {#check}

체크섬으로 파일이 온전히 다운로드되었으며 릴리스에 나열된 파일과 일치하는지 확인할 수 있습니다.

Linux:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

macOS:

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

명령을 실행하면 파일 이름과 `OK`가 출력되어야 합니다. 예를 들어 `ownsand-darwin-arm64: OK`와 같이 표시됩니다. `FAILED`가 출력되면 파일을 삭제하고 다시 다운로드하세요.

Windows에서는 첫 번째 줄에 파일 이름을 지정하세요.

```powershell
$file = "ownsand-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

마지막 명령을 실행하면 `True`가 출력되어야 합니다.

## Linux 및 macOS에 설치

`PATH`에 포함된 디렉터리에 파일을 짧은 이름으로 설치하세요. 이 단계를 마치면 다운로드한 파일의 원래 이름은 더 이상 중요하지 않습니다.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 ownsand-darwin-arm64 /usr/local/bin/ownsand
```

다른 파일에도 같은 명령을 사용하세요.

| 다운로드한 파일          | 설치 경로                      |
| ------------------------ | ------------------------------ |
| `ownsand-<system>`       | `/usr/local/bin/ownsand`       |
| `sandrun-<system>`       | `/usr/local/bin/sandrun`       |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Delino Gateway의 경우 먼저 압축을 푸세요.

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

설치를 확인하려면 새 터미널을 열고 다음 명령 중 하나를 실행하세요.

```sh
ownsand help
sandrun version
ownsand-agent version
```

`ownsand help`는 명령 목록을 출력합니다. OwnSand CLI에는 버전을 출력하는 명령이 없습니다.

### macOS 및 Gatekeeper {#gatekeeper}

macOS용 파일은 Apple Developer ID로 서명되었으며 Apple의 공증을 받았습니다. 브라우저로 파일을 다운로드하면 macOS가 해당 파일에 다운로드 표시를 추가하고, 파일을 처음 실행할 때 Gatekeeper가 검사합니다. 이 파일들은 검사를 통과하므로 다운로드 표시를 제거하거나 보안 설정을 변경할 필요가 없습니다. 처음 실행할 때는 macOS가 Apple에 공증 기록을 요청하므로 인터넷 연결이 필요할 수 있습니다.

macOS에서 파일을 확인할 수 없다는 메시지가 표시되면 **그래도 열기**를 선택하지 마세요. 체크섬을 다시 비교하고 릴리스 페이지에서 다운로드한 파일이 맞는지 확인하세요.

터미널에 `permission denied`가 표시되면 파일에 실행 권한이 없는 것입니다. 위의 `install` 명령을 사용하거나 해당 파일에 `chmod +x`를 실행하세요.

## Windows에 설치

다음 명령은 현재 사용자 계정에 OwnSand CLI를 설치하고 설치 디렉터리를 `Path`에 추가합니다.

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force ownsand-windows-amd64.exe "$dir\ownsand.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

새 터미널을 열고 `ownsand help`를 실행하세요. SandRun CLI의 경우 파일을 `$dir\sandrun.exe`로 이동하세요. 디렉터리를 `Path`에 다시 추가하지 마세요.

Windows용 파일에는 코드 서명이 없으므로 브라우저로 다운로드한 파일을 열 때 Windows에서 경고가 표시될 수 있습니다. 먼저 체크섬을 확인하세요. 다운로드 표시를 제거하려면 해당 파일에 `Unblock-File`을 실행하세요.

디바이스 에이전트는 Windows 서비스로 실행됩니다. 설치 방법은 [OwnSand 가이드](/ko/guide/ownsand)를 참조하세요.

## 도구에 액세스 권한 부여 {#access}

명령줄 도구는 API 키를 사용합니다.

- **OwnSand CLI:** [OwnSand 콘솔](https://ownsand.delino.io)의 **API 키**에서 조직 키를 생성하고 `OWNSAND_API_KEY`로 설정하세요.
- **SandRun CLI:** [SandRun 콘솔](https://sandrun.delino.io)의 **API 키**에서 개인 키를 생성하고 `SANDRUN_API_KEY`로 설정하세요. 이 키는 개발 세션과 MCP 서버에서만 작동합니다.

Bash에서는 다음 명령으로 키를 화면에 표시하지 않고 입력받을 수 있습니다.

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

도구에는 `ownsand login` 및 `sandrun login` 명령도 있습니다. 이 명령들은 아직 릴리스된 파일에서 작동하지 않으며 `logto: the tenant endpoint and the application ID are required`로 시작하는 오류와 함께 중단됩니다. API 키를 사용하거나 콘솔에서 작업하세요.

## 업데이트 {#update}

명령줄 도구는 자동으로 업데이트되지 않으며 새 버전이 나와도 알리지 않습니다. 도구를 업데이트하려면 새 파일을 다운로드하고 검증한 다음 기존 파일을 덮어쓰도록 설치하세요.

Linux에서 디바이스 에이전트를 업데이트하려면 새 파일을 설치하고 서비스를 다시 시작하세요.

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**경고:** 에이전트를 다시 시작하면 디바이스에서 실행 중인 모든 샌드박스가 종료됩니다. 디바이스에서 실행 중인 샌드박스가 없을 때까지 기다리세요. OwnSand 조직 설정의 **에이전트 버전 정책**에 따라 조직의 디바이스에 설치되는 버전이 결정됩니다. 에이전트에 대한 설명은 [OwnSand 가이드](/ko/guide/ownsand)를 참조하세요.

Delino Gateway를 업데이트하려면 먼저 [Delino Gateway 가이드](/ko/guide/gateway)를 읽어보세요.

## 제거 {#uninstall}

1. 실행 파일을 삭제하세요. Linux 및 macOS에서는 다음 명령을 실행하세요.

   ```sh
   sudo rm /usr/local/bin/ownsand
   sudo rm /usr/local/bin/sandrun
   ```

   Windows에서는 `%LOCALAPPDATA%\Programs\Delino`에서 `ownsand.exe` 또는 `sandrun.exe`를 삭제하세요.

2. 도구의 설정 디렉터리가 있으면 삭제하세요.

   | 시스템  | OwnSand CLI                             | SandRun CLI                             |
   | ------- | --------------------------------------- | --------------------------------------- |
   | Linux   | `~/.config/ownsand`                     | `~/.config/sandrun`                     |
   | macOS   | `~/Library/Application Support/ownsand` | `~/Library/Application Support/sandrun` |
   | Windows | `%AppData%\ownsand`                     | `%AppData%\sandrun`                     |

3. 콘솔에서 **API 키**를 열고 도구에서 사용한 키를 폐기하세요.

디바이스 에이전트를 제거하기 전에 OwnSand 콘솔에서 디바이스를 제거하세요. 디바이스에 대한 설명은 [OwnSand 가이드](/ko/guide/ownsand)를 참조하세요.

## 다음 단계

- [OwnSand 설정](/ko/guide/ownsand).
- [SandRun 설정](/ko/guide/sandrun).
- [Delino Gateway 시작](/ko/guide/gateway).
