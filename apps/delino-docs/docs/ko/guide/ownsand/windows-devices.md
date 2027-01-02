# Windows 기기

Windows 기기에서는 Hyper-V를 사용하여 Linux 샌드박스와 Windows 샌드박스를 실행합니다.

## 요구 사항

| 항목     | 요구 사항                                                                                                |
| -------- | -------------------------------------------------------------------------------------------------------- |
| Windows  | Windows Server 또는 Windows 11 Pro, Enterprise, Education. Windows 11 Home은 Hyper-V를 지원하지 않습니다 |
| 프로세서 | x64 또는 Arm64(`amd64` 또는 `arm64`). Windows 샌드박스와 Windows 이미지 빌드에는 x64가 필요합니다        |
| Hyper-V  | 활성화 필요                                                                                              |
| 권한     | 모든 에이전트 명령을 관리자 권한으로 실행해야 합니다. 서비스는 `SYSTEM` 계정으로 실행됩니다              |
| 네트워크 | [방화벽 표](/ko/guide/ownsand/networking#firewall)에 나열된 호스트로의 아웃바운드 연결                   |

Hyper-V를 활성화하려면 관리자 권한으로 PowerShell을 열고 사용 중인 Windows 에디션에 맞는 명령을 실행한 다음 컴퓨터를 다시 시작하세요.

Windows 11의 경우:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

Windows Server의 경우:

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## 에이전트 설치

모든 단계를 관리자 권한으로 실행한 PowerShell에서 진행하세요.

1. 빠른 시작 가이드의 [1단계](/ko/guide/ownsand/quickstart#create-an-organization)와 [2단계](/ko/guide/ownsand/quickstart#link-billing)에 따라 조직을 선택하고 결제 계정을 연결하세요.
2. 최신 [기기 에이전트 릴리스](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)에서 `ownsand-agent-windows-amd64.exe`(Arm용 Windows에서는 `ownsand-agent-windows-arm64.exe`)와 `SHA256SUMS`를 다운로드하세요.
3. 해시를 `SHA256SUMS`의 해당 항목과 비교하세요. Arm용 Windows에서는 이 단계와 다음 단계의 `ownsand-agent-windows-amd64.exe`를 `ownsand-agent-windows-arm64.exe`로 바꾸어 실행하세요.

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. 파일 이름을 변경하고 관리자만 수정할 수 있는 폴더로 파일을 이동하세요. 다음 단계에서는 현재 폴더에 있는 `ownsand-agent.exe`를 사용합니다.

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. 다음 명령을 실행하고 터미널을 열어 두세요. 10분 이내에 휴대전화나 컴퓨터에서 링크를 여세요. 로그인한 다음 조직을 선택하고 기기 이름을 확인한 후 터미널에 표시된 코드를 입력하여 등록을 승인하세요.

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. 다음 섹션을 참고하여 기본 이미지를 하나 이상 설치하세요.
7. 서비스를 설치하고 시작하세요.

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. `.\ownsand-agent.exe status`로 기기 상태를 확인하세요. 연결 상태는 `connected`이고 `hyper-v` 검사 결과는 `passed`입니다.
9. 콘솔에서 **기기**를 열고 해당 기기를 선택한 다음 한도를 설정하세요.

`service install`은 `C:\Program Files\OwnSand Agent`에 복구 실행기(`ownsand-service.exe`)와 버전이 지정된 에이전트 복사본을 설치합니다. 서비스는 이 실행기를 시작하며, 업데이트 시 에이전트 페이로드가 교체됩니다.

## Linux 기본 이미지 추가

[Delino에서 제공하는 이미지](/ko/guide/ownsand/base-images#download-the-linux-image)를 사용하려면 `.\ownsand-agent.exe image install`을 실행하세요. Windows 기본 이미지도 필요하면 [Windows 기본 이미지](#windows-base-image) 섹션으로 이동하세요.

셸 스크립트로 작은 이미지를 직접 빌드할 수도 있습니다. Docker가 설치된 Linux, Mac 또는 WSL에서 아키텍처를 `amd64`(Arm용 Windows에서는 `arm64`)로 지정하여 스크립트를 실행하세요.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

그런 다음 `vmlinux`와 `rootfs.ext4`를 기기에 복사하세요. 관리자 권한으로 실행한 PowerShell에서 두 파일이 있는 폴더로 이동한 후 다음 명령을 실행하세요.

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

기기를 등록할 때 올바른 접근 권한이 설정된 상태 디렉터리가 생성되므로 이 폴더를 만들기 전에 기기를 등록하세요.

완전한 Linux 배포판을 사용하려면 [더 큰 Linux 이미지](/ko/guide/ownsand/larger-linux-image)를 만드세요.

## Windows 기본 이미지 추가 {#windows-base-image}

에이전트는 x64용 Windows 설치 ISO로 이미지를 빌드합니다. ISO는 직접 준비해야 합니다. Windows 라이선스 약관을 준수할 책임은 사용자 조직에 있습니다. Delino는 ISO나 제품 키를 제공하지 않습니다.

1. Git과 Go 1.26.1 이상이 설치된 컴퓨터에서 사용 중인 에이전트 버전의 소스 코드로 게스트 도우미를 빌드하세요. `bash` 셸에서 다음 명령을 실행하세요.

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. `ownsand-guest.exe`를 에이전트가 있는 폴더에 복사하세요.
3. 이미지를 빌드하세요.

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

명령 실행이 끝나면 `Built the Windows base image`가 출력됩니다. 실행 중인 에이전트가 새 이미지를 OwnSand에 보고합니다. 에이전트를 다시 시작할 필요는 없습니다.

| 플래그           | 기본값                                                                      | 설명                                           |
| ---------------- | --------------------------------------------------------------------------- | ---------------------------------------------- |
| `--os`           | Windows 기기에서는 `windows`                                                | 게스트 운영 체제                               |
| `--iso`          | 없음, 필수                                                                  | 설치 ISO                                       |
| `--edition`      | `1`                                                                         | ISO에 포함된 Windows 에디션의 인덱스 또는 이름 |
| `--guest-binary` | 에이전트와 같은 폴더에서 `ownsand-guest.exe`를 먼저 찾은 후 `PATH`에서 검색 | x64 Windows용 게스트 도우미                    |
| `--disk-gib`     | `32`, 최소 `16`                                                             | 이미지 디스크 크기                             |
| `--cpus`         | `2`                                                                         | 빌드용 가상 머신의 vCPU 수                     |
| `--memory-mib`   | `4096`                                                                      | 빌드용 가상 머신의 메모리                      |

하나의 ISO에 데스크톱이 있는 에디션과 없는 에디션 등 여러 에디션이 포함될 수 있습니다. 인덱스 목록을 확인하려면 ISO를 탑재하고 해당 드라이브 문자를 사용하여 다음 명령을 실행하세요.

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Windows 샌드박스는 `LocalSystem` 계정으로 명령을 실행합니다. Windows 클라이언트 에디션 이미지로 만든 샌드박스에는 vCPU 2개 이상과 메모리 4096 MiB 이상이 필요합니다.

**경고:** 이 버전에서는 Windows 샌드박스가 네트워크에 접근할 수 없습니다. 콘솔의 **샌드박스 만들기** 양식은 Windows 기본 이미지와 Windows 스냅샷에 대해 **네트워크 없음**을 자동으로 선택합니다. Windows 샌드박스로 만든 템플릿을 사용할 때는 **네트워크 없음**을 직접 선택하세요. CLI에서는 `--network none`을 사용하세요. OwnSand는 아웃바운드 접근이 설정된 Windows 샌드박스를 거부합니다.

## 서비스 {#service}

| 작업               | 명령                                                         |
| ------------------ | ------------------------------------------------------------ |
| 시작               | `sc.exe start ownsand-agent`                                 |
| 중지               | `sc.exe stop ownsand-agent`                                  |
| 로그 읽기          | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| 에이전트 상태 확인 | `.\ownsand-agent.exe status`                                 |

서비스는 Windows가 시작될 때 함께 시작되며, 오류로 중단되면 5초 후에 다시 시작됩니다. 로그를 열 수 없는 경우 Windows 응용 프로그램 이벤트 로그에 `ownsand-agent`를 원본으로 하여 오류를 기록합니다.

**경고:** 기본적으로 서비스를 중지하거나 다시 시작하면 [일시 중지된 샌드박스](/ko/guide/ownsand/sandboxes#pause)를 포함하여 기기의 모든 샌드박스가 종료됩니다. 예정된 작업을 시작하기 전에 [기기를 비우세요](/ko/guide/ownsand/manage-devices#drain).

## 제한 사항

- Linux 샌드박스의 디스크 크기는 최대 2040 GiB입니다.
- Hyper-V에서는 메모리 크기가 MiB 단위로 짝수여야 합니다. 홀수 크기의 메모리를 요청하면 OwnSand는 기기 한도에서 1 MiB를 추가로 차감합니다.
- Windows 기기에 있는 샌드박스의 스냅샷에는 디스크만 포함되며 메모리는 포함되지 않습니다.

## 다음 단계

- [기기 관리](/ko/guide/ownsand/manage-devices): 한도, 업데이트 및 제거
- [스냅샷과 템플릿](/ko/guide/ownsand/snapshots-and-templates): 준비된 디스크 보관
