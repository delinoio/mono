# macOS 기기

Mac에서는 Apple의 Virtualization 프레임워크를 사용하여 Linux 샌드박스와 macOS 샌드박스를 실행합니다.

## 요구 사항

| 항목          | 요구 사항                                                                              |
| ------------- | -------------------------------------------------------------------------------------- |
| Mac           | Apple Silicon 탑재 Mac. Intel Mac용 에이전트는 없습니다                                |
| 호스트 시스템 | macOS 15 이상                                                                          |
| 권한          | 관리자 계정. 서비스는 root 권한으로 실행됩니다                                         |
| 디스크        | 기본 이미지와 모든 샌드박스의 디스크를 저장할 공간                                     |
| 네트워크      | [방화벽 표](/ko/guide/ownsand/networking#firewall)에 나열된 호스트로의 아웃바운드 연결 |

Firecracker나 다른 하이퍼바이저는 필요하지 않습니다.

## 에이전트 설치

최신 [기기 에이전트 릴리스](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)에서 서명된 macOS 패키지(`ownsand-agent-darwin-arm64.pkg`) 또는 독립 실행 파일(`ownsand-agent-darwin-arm64`)을 설치할 수 있습니다.

### macOS 패키지로 설치

1. 빠른 시작 가이드의 [1단계](/ko/guide/ownsand/quickstart#create-an-organization)와 [2단계](/ko/guide/ownsand/quickstart#link-billing)에 따라 조직을 선택하고 결제 계정을 연결하세요.
2. `ownsand-agent-darwin-arm64.pkg`를 다운로드하고 관리자 계정으로 로그인한 상태에서 시동 볼륨에서 여세요. 설치 프로그램은 에이전트를 `/Library/PrivilegedHelperTools/io.delino.ownsand-agent`에 설치하고 `launchd` 서비스(`/Library/LaunchDaemons/io.delino.ownsand-agent.plist`)를 구성합니다. 설치 프로그램은 `ownsand-agent`를 `PATH`에 추가하지 않으며 Mac을 등록하지도 않습니다. 동일하거나 더 최신 버전의 패키지로 다시 설치하거나 복구해도 기존 등록, 샌드박스, 이미지, 스냅샷이 유지됩니다.
3. `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent enroll`을 실행하여 Mac을 등록하세요.
4. 다음 섹션을 참고하여 기본 이미지를 하나 이상 설치하세요. 패키지는 `ownsand-agent`를 `PATH`에 추가하지 않으므로 아래의 `image install`, `version`, `image build`, `status` 명령을 실행할 때 `ownsand-agent` 대신 `/Library/PrivilegedHelperTools/io.delino.ownsand-agent`를 사용하세요.
5. `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status`로 기기 상태를 확인한 다음 콘솔에서 **기기**를 열고 Mac을 선택하여 한도를 설정하세요.

나중에 패키지 설치를 제거하려면 관리자 권한으로 `/Library/PrivilegedHelperTools/io.delino.ownsand-uninstall`을 실행하세요(`sudo /Library/PrivilegedHelperTools/io.delino.ownsand-uninstall`).

### 독립 실행 파일로 설치

1. 빠른 시작 가이드의 [1단계](/ko/guide/ownsand/quickstart#create-an-organization)와 [2단계](/ko/guide/ownsand/quickstart#link-billing)에 따라 조직을 선택하고 결제 계정을 연결하세요.
2. 최신 [기기 에이전트 릴리스](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)에서 `ownsand-agent-darwin-arm64`와 `SHA256SUMS`를 다운로드하세요.
3. 파일을 검증한 후 설치하세요.

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   첫 번째 명령은 `ownsand-agent-darwin-arm64: OK`를 출력합니다. 이 파일은 Developer ID로 서명되었으며 공증을 받았습니다. 서명에 가상 머신을 시작할 수 있는 권한이 포함되어 있으므로 다시 서명하지 마세요.

4. 다음 명령을 실행하고 터미널을 열어 두세요. 10분 이내에 휴대전화나 컴퓨터에서 링크를 여세요. 로그인한 후 조직을 선택하고 Mac 이름을 확인한 다음 터미널에 표시된 코드를 입력하여 등록을 승인하세요.

   ```sh
   sudo ownsand-agent enroll
   ```

5. 다음 섹션을 참고하여 기본 이미지를 하나 이상 설치하세요.
6. 서비스를 설치하고 시작하세요.

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. `sudo ownsand-agent status`로 기기 상태를 확인하세요. 연결 상태는 `connected`로 표시됩니다.
8. 콘솔에서 **기기**를 열고 Mac을 선택한 후 한도를 설정하세요.

## Linux 기본 이미지 추가

[Delino에서 제공하는 이미지](/ko/guide/ownsand/base-images#download-the-linux-image)를 사용하려면 `sudo ownsand-agent image install`(macOS 패키지로 설치한 경우 `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent image install`)을 실행하고 아래 두 단계를 건너뛰세요. 대신 용량이 작은 이미지를 직접 빌드하려면 다음 단계를 따르세요.

1. 이 Mac이나 다른 컴퓨터에서 `arm64` 이미지를 빌드하세요. 빌드에는 Git, Go 1.26.1 이상, Docker가 필요합니다.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. 이미지를 상태 디렉터리에 복사하세요.

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

전체 Linux 배포판을 사용하려면 [더 큰 Linux 이미지](/ko/guide/ownsand/larger-linux-image)를 만드세요.

## macOS 기본 이미지 추가 {#macos-base-image}

에이전트는 새 디스크 이미지에 macOS를 설치합니다. 복원 이미지를 직접 제공하지 않으면 에이전트가 이 Mac에서 지원하는 최신 macOS 버전을 Apple에서 다운로드합니다. macOS 라이선스 약관을 준수할 책임은 조직에 있습니다.

macOS 패키지로 설치한 경우 아래의 `version` 및 `image build` 명령에서 `ownsand-agent` 대신 `/Library/PrivilegedHelperTools/io.delino.ownsand-agent`를 사용하세요.

1. 사용 중인 에이전트 버전의 소스 코드에서 게스트 도우미를 빌드하세요. 에이전트가 이 도우미를 이미지에 설치합니다. 이 단계에는 Git과 Go 1.26.1 이상이 필요합니다.

   ```sh
   git clone --depth 1 --branch "ownsand-agent@$(ownsand-agent version)" https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   go build -o ../ownsand-guest ./cmds/ownsand-guest
   cd ..
   ```

2. 이미지를 빌드하세요.

   ```sh
   sudo ownsand-agent image build --guest-binary ./ownsand-guest
   ```

빌드 진행 상황은 JSON Lines 형식으로 출력됩니다. 빌드가 완료되면 `Built the macOS base image`가 출력됩니다. 실행 중인 에이전트가 새 이미지 정보를 OwnSand에 보고합니다. 에이전트를 다시 시작할 필요는 없습니다.

| 플래그           | 기본값                                                                      | 설명                          |
| ---------------- | --------------------------------------------------------------------------- | ----------------------------- |
| `--os`           | Mac에서는 `macos`                                                           | 게스트 운영 체제              |
| `--ipsw`         | Apple에서 지원되는 최신 버전 다운로드                                       | 복원 이미지 파일              |
| `--guest-binary` | 에이전트와 같은 디렉터리에서 `ownsand-guest`를 먼저 찾은 후 `PATH`에서 검색 | `arm64` macOS용 게스트 도우미 |
| `--disk-gib`     | `64`                                                                        | 이미지 디스크 크기            |
| `--cpus`         | `4`                                                                         | 빌드용 가상 머신의 vCPU 수    |
| `--memory-mib`   | `8192`(단, 호스트 메모리의 절반 이하)                                       | 빌드용 가상 머신의 메모리     |

macOS 샌드박스에는 이미지의 디스크 크기 이상의 디스크가 필요합니다. 기본값을 사용하는 경우 macOS 샌드박스를 만들 때 디스크 크기를 64 GiB 이상으로 설정하세요. 복원 이미지에 따라 최소 vCPU 수와 최소 메모리 용량이 요구될 수도 있습니다.

macOS 샌드박스는 root 권한으로 명령을 실행하며 로그인할 수 있는 사용자 계정이 없습니다. 빌드 과정에서 잠자기 모드, Spotlight 인덱싱, macOS 업데이트 자동 확인 기능을 끕니다. 게스트에서는 macOS를 업데이트할 수 없습니다. 새 버전을 사용하려면 이미지를 다시 빌드하세요.

## 서비스 {#service}

| 작업               | 명령                                                                                                                          |
| ------------------ | ----------------------------------------------------------------------------------------------------------------------------- |
| 시작               | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist`                                        |
| 중지               | `sudo launchctl bootout system/io.delino.ownsand-agent`                                                                       |
| 다시 시작          | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                                                                  |
| 로그 확인          | `sudo tail -f /Library/Logs/ownsand-agent.log`                                                                                |
| 에이전트 상태 확인 | `sudo ownsand-agent status` (macOS 패키지로 설치한 경우 `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status`) |

서비스는 Mac이 시동될 때 사용자가 로그인하기 전에 시작됩니다. Mac이 잠자기 모드로 전환되지 않도록 설정하세요. 잠자기 모드에 있는 Mac은 오프라인 상태입니다.

**경고:** 기본적으로 서비스를 중지하거나 다시 시작하면 [일시 중지된 샌드박스](/ko/guide/ownsand/sandboxes#pause)를 포함하여 Mac의 모든 샌드박스가 종료됩니다. 예정된 작업을 시작하기 전에 [기기를 비우세요](/ko/guide/ownsand/manage-devices#drain).

## 제한 사항

- Mac 한 대에 동시에 둘 수 있는 macOS 샌드박스는 최대 2개입니다. 일시 중지된 샌드박스도 이 한도에 포함되지만 Linux 샌드박스는 포함되지 않습니다.
- 에이전트는 자체 네트워크 프로그램을 사용하여 샌드박스를 네트워크에 연결합니다. Mac에 네트워크 인터페이스나 방화벽 규칙을 만들지 않습니다.
- macOS 스냅샷은 해당 스냅샷의 하드웨어 모델을 지원하는 Mac에서만 실행할 수 있습니다.

## 다음 단계

- [기기 관리](/ko/guide/ownsand/manage-devices): 한도 설정, 업데이트 및 기기 제거
- [스냅샷과 템플릿](/ko/guide/ownsand/snapshots-and-templates): 미리 준비한 macOS 디스크 보존
