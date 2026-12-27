# Windows 기기

Windows 기기는 Hyper-V를 사용하여 Linux 샌드박스와 Windows 샌드박스를 실행합니다.

## 요구 사항

| 항목     | 요구 사항                                                                                            |
| -------- | ---------------------------------------------------------------------------------------------------- |
| Windows  | Windows Server 또는 Windows 11 Pro, Enterprise, Education. Windows 11 Home은 Hyper-V를 지원하지 않음 |
| 프로세서 | x64. Arm용 Windows에서는 Windows 샌드박스 실행 및 Windows 이미지 빌드 불가                           |
| Hyper-V  | 활성화됨                                                                                             |
| 권한     | 모든 에이전트 명령에 관리자 권한으로 실행한 명령 프롬프트 필요. 서비스는 `SYSTEM`으로 실행됨         |
| 네트워크 | [방화벽 표](/ko/guide/ownsand/networking#firewall)에 나열된 호스트로의 아웃바운드 연결               |

Hyper-V를 활성화하려면 관리자 권한으로 PowerShell을 열고 사용 중인 에디션에 맞는 명령을 실행한 후 컴퓨터를 다시 시작합니다.

Windows 11의 경우:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

Windows Server의 경우:

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## 에이전트 설치

모든 단계를 관리자 권한으로 실행한 PowerShell에서 진행합니다.

1. 빠른 시작의 [1단계](/ko/guide/ownsand/quickstart#create-an-organization)와 [2단계](/ko/guide/ownsand/quickstart#link-billing)를 따라 조직을 선택하고 결제 계정을 연결합니다.
2. 최신 [기기 에이전트 릴리스](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)에서 `ownsand-agent-windows-amd64.exe`와 `SHA256SUMS`를 다운로드합니다.
3. 파일의 해시를 `SHA256SUMS`의 해당 항목과 비교합니다.

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. 파일 이름을 변경하고 관리자만 수정할 수 있는 폴더로 옮깁니다. 다음 단계에서는 현재 폴더에 있는 `ownsand-agent.exe`를 사용합니다.

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. 콘솔에서 **등록 토큰**을 열고 **토큰 만들기**를 선택합니다. 그런 다음 기기 등록 명령을 실행하고 토큰을 붙여 넣은 후 Enter 키를 누릅니다.

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. 다음 섹션을 참조하여 기본 이미지를 하나 이상 설치합니다.
7. 서비스를 설치하고 시작합니다.

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. `.\ownsand-agent.exe status`로 기기 상태를 확인합니다. 연결 상태는 `connected`이고 `hyper-v` 검사 결과는 `passed`여야 합니다.
9. 콘솔에서 **기기**를 열고 해당 기기를 선택한 후 한도를 설정합니다.

`service install`은 에이전트를 `C:\Program Files\OwnSand Agent`에 복사합니다. 서비스는 이 복사본을 실행하며, 업데이트 시 이 복사본이 교체됩니다.

## Linux 기본 이미지 추가

[Delino가 제공하는 이미지](/ko/guide/ownsand/base-images#download-the-linux-image)를 사용하려면 `.\ownsand-agent.exe image install`을 실행하세요. Windows 기본 이미지가 필요하면 [Windows 기본 이미지](#windows-base-image)로 넘어가세요.

작은 이미지는 셸 스크립트로 직접 빌드할 수도 있습니다. Docker가 설치된 Linux, Mac 또는 WSL에서 스크립트를 실행하고 아키텍처로 `amd64`를 사용합니다.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

그런 다음 `vmlinux`와 `rootfs.ext4`를 기기로 복사합니다. 관리자 권한으로 실행한 PowerShell에서 두 파일이 있는 폴더로 이동한 후 다음 명령을 실행합니다.

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

등록 과정에서 올바른 접근 권한으로 상태 디렉터리가 만들어지므로, 이 폴더를 만들기 전에 기기를 등록하세요.

전체 Linux 배포판을 사용하려면 [더 큰 Linux 이미지](/ko/guide/ownsand/larger-linux-image)를 만드세요.

## Windows 기본 이미지 추가 {#windows-base-image}

에이전트는 x64용 Windows 설치 ISO에서 이미지를 빌드합니다. ISO는 직접 준비해야 합니다. Windows 라이선스 약관을 준수할 책임은 조직에 있습니다. Delino는 ISO나 제품 키를 제공하지 않습니다.

1. Git과 Go 1.26 이상이 설치된 컴퓨터에서 사용 중인 에이전트 버전의 소스 코드로 게스트 도우미를 빌드합니다. `bash` 셸에서 다음 명령을 실행합니다.

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. `ownsand-guest.exe`를 에이전트가 있는 폴더로 복사합니다.
3. 이미지를 빌드합니다.

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

명령 실행이 완료되면 `Built the Windows base image`가 출력됩니다. 실행 중인 에이전트가 새 이미지를 OwnSand에 보고하므로 에이전트를 다시 시작할 필요는 없습니다.

| 플래그           | 기본값                                                                 | 설명                                           |
| ---------------- | ---------------------------------------------------------------------- | ---------------------------------------------- |
| `--os`           | Windows 기기에서는 `windows`                                           | 게스트 운영 체제                               |
| `--iso`          | 없음, 필수                                                             | 설치 ISO                                       |
| `--edition`      | `1`                                                                    | ISO에 포함된 Windows 에디션의 인덱스 또는 이름 |
| `--guest-binary` | 에이전트와 같은 폴더에서 `ownsand-guest.exe`를 찾은 후 `PATH`에서 검색 | x64 Windows용 게스트 도우미                    |
| `--disk-gib`     | `32`, 최소 `16`                                                        | 이미지 디스크 크기                             |
| `--cpus`         | `2`                                                                    | 빌드용 가상 머신의 vCPU 수                     |
| `--memory-mib`   | `4096`                                                                 | 빌드용 가상 머신의 메모리                      |

ISO 하나에 여러 에디션이 들어 있을 수 있습니다. 예를 들어 데스크톱 환경이 있는 에디션과 없는 에디션이 함께 들어 있을 수 있습니다. 인덱스 목록을 확인하려면 ISO를 탑재하고 해당 드라이브 문자를 사용하여 다음 명령을 실행합니다.

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Windows 샌드박스는 `LocalSystem`으로 명령을 실행합니다. Windows 클라이언트 에디션 이미지로 만든 샌드박스에는 최소 2개의 vCPU와 4096MiB의 메모리가 필요합니다.

**경고:** 이 버전에서는 Windows 샌드박스가 네트워크에 접근할 수 없습니다. 콘솔에서 항상 **네트워크 없음**을 선택하거나 CLI에서 `--network none`을 사용하세요. OwnSand는 아웃바운드 접근이 허용된 Windows 샌드박스를 거부합니다.

## 서비스 {#service}

| 작업               | 명령                                                         |
| ------------------ | ------------------------------------------------------------ |
| 시작               | `sc.exe start ownsand-agent`                                 |
| 중지               | `sc.exe stop ownsand-agent`                                  |
| 로그 읽기          | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| 에이전트 상태 확인 | `.\ownsand-agent.exe status`                                 |

서비스는 Windows와 함께 시작되며, 장애가 발생하면 5초 후에 다시 시작됩니다. 로그를 열 수 없으면 Windows 애플리케이션 이벤트 로그에 `ownsand-agent`라는 원본 이름으로 오류를 기록합니다.

**경고:** 서비스를 중지하거나 다시 시작하면 기기의 모든 샌드박스가 종료됩니다. 예정된 작업을 하기 전에 [기기를 비우세요](/ko/guide/ownsand/manage-devices#drain).

## 제한 사항

- Linux 샌드박스의 디스크 크기는 최대 2040GiB입니다.
- Hyper-V에서는 메모리 크기가 MiB 단위로 짝수여야 합니다. 홀수 크기의 메모리를 요청하면 OwnSand는 기기 한도에서 1MiB를 추가로 차감합니다.
- Windows 기기에서 생성한 샌드박스 스냅샷에는 디스크만 포함되며 메모리는 포함되지 않습니다.

## 다음 단계

- [기기 관리](/ko/guide/ownsand/manage-devices): 한도, 업데이트, 제거.
- [스냅샷과 템플릿](/ko/guide/ownsand/snapshots-and-templates): 준비한 디스크 보관.
