# macOS 기기

Mac은 Apple의 Virtualization 프레임워크를 사용하여 Linux 샌드박스와 macOS 샌드박스를 실행합니다.

## 요구 사항

| 항목          | 요구 사항                                                                              |
| ------------- | -------------------------------------------------------------------------------------- |
| Mac           | Apple Silicon 탑재 모델. Intel Mac용 에이전트는 없습니다                               |
| 호스트 시스템 | macOS 15 이상                                                                          |
| 권한          | 관리자 계정. 서비스는 root로 실행됩니다                                                |
| 디스크        | 기본 이미지와 모든 샌드박스의 디스크를 저장할 공간                                     |
| 네트워크      | [방화벽 표](/ko/guide/ownsand/networking#firewall)에 나열된 호스트로의 아웃바운드 연결 |

Firecracker나 다른 하이퍼바이저는 필요하지 않습니다.

## 에이전트 설치

1. 빠른 시작의 [1단계](/ko/guide/ownsand/quickstart#create-an-organization)와 [2단계](/ko/guide/ownsand/quickstart#link-billing)를 따라 조직을 선택하고 결제 계정을 연결합니다.
2. 최신 [기기 에이전트 릴리스](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)에서 `ownsand-agent-darwin-arm64`와 `SHA256SUMS`를 다운로드합니다.
3. 파일을 검증하고 설치합니다.

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   첫 번째 명령은 `ownsand-agent-darwin-arm64: OK`를 출력합니다. 파일은 Developer ID로 서명되었으며 공증을 받았습니다. 서명에 가상 머신을 시작할 수 있는 권한이 포함되어 있으므로 다시 서명하지 마세요.

4. 콘솔에서 **등록 토큰**을 열고 **토큰 만들기**를 선택합니다. 그런 다음 아래 명령으로 Mac 등록을 시작하고 토큰을 붙여 넣은 후 Enter 키를 누릅니다.

   ```sh
   sudo ownsand-agent enroll
   ```

5. 다음 섹션을 참고하여 기본 이미지를 하나 이상 설치합니다.
6. 서비스를 설치하고 시작합니다.

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. `sudo ownsand-agent status`로 기기 상태를 확인합니다. 연결 상태는 `connected`입니다.
8. 콘솔에서 **기기**를 열고 Mac을 선택한 다음 한도를 설정합니다.

## Linux 기본 이미지 추가

[Delino가 제공하는 이미지](/ko/guide/ownsand/base-images#download-the-linux-image)를 사용하려면 `sudo ownsand-agent image install`을 실행하고 아래 두 단계는 건너뛰세요. 작은 이미지를 직접 빌드하려면 다음 단계를 따르세요.

1. 이 Mac이나 다른 컴퓨터에서 `arm64` 이미지를 빌드합니다. 빌드하려면 Git, Go 1.26 이상, Docker가 필요합니다.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. 이미지를 상태 디렉터리에 복사합니다.

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

전체 Linux 배포판을 사용하려면 [더 큰 Linux 이미지](/ko/guide/ownsand/larger-linux-image)를 만드세요.

## macOS 기본 이미지 추가 {#macos-base-image}

에이전트는 새 디스크 이미지에 macOS를 설치합니다. 복원 이미지를 직접 제공하지 않으면 이 Mac이 지원하는 최신 macOS 버전을 Apple에서 다운로드합니다. macOS 라이선스 약관을 준수할 책임은 조직에 있습니다.

1. 사용 중인 에이전트 버전의 소스에서 게스트 도우미를 빌드합니다. 에이전트가 이미지에 게스트 도우미를 설치합니다. 이 단계에는 Git과 Go 1.26 이상이 필요합니다.

   ```sh
   git clone --depth 1 --branch "ownsand-agent@$(ownsand-agent version)" https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   go build -o ../ownsand-guest ./cmds/ownsand-guest
   cd ..
   ```

2. 이미지를 빌드합니다.

   ```sh
   sudo ownsand-agent image build --guest-binary ./ownsand-guest
   ```

빌드 진행 상황은 JSON 형식으로 한 줄씩 출력됩니다. 빌드가 끝나면 `Built the macOS base image`가 출력됩니다. 실행 중인 에이전트가 새 이미지를 OwnSand에 보고하므로 에이전트를 다시 시작할 필요는 없습니다.

| 플래그           | 기본값                                                                   | 설명                          |
| ---------------- | ------------------------------------------------------------------------ | ----------------------------- |
| `--os`           | Mac에서는 `macos`                                                        | 게스트 운영 체제              |
| `--ipsw`         | 지원되는 최신 버전을 Apple에서 다운로드                                  | 복원 이미지 파일              |
| `--guest-binary` | 에이전트와 같은 디렉터리에서 `ownsand-guest`를 찾은 다음 `PATH`에서 검색 | `arm64` macOS용 게스트 도우미 |
| `--disk-gib`     | `64`                                                                     | 이미지 디스크 크기            |
| `--cpus`         | `4`                                                                      | 빌드용 가상 머신의 vCPU 수    |
| `--memory-mib`   | `8192`, 단 최대 호스트 메모리의 절반                                     | 빌드용 가상 머신의 메모리     |

macOS 샌드박스의 디스크는 이미지의 디스크보다 작을 수 없습니다. 기본값을 사용하는 경우 macOS 샌드박스의 디스크를 64GiB 이상으로 설정하세요. 복원 이미지에 따라 최소 vCPU 수와 최소 메모리 크기가 정해져 있을 수도 있습니다.

macOS 샌드박스는 root로 명령을 실행하며 로그인용 사용자 계정이 없습니다. 빌드 과정에서 잠자기, Spotlight 인덱싱, macOS 업데이트 자동 확인 기능이 비활성화됩니다. 게스트에서 macOS를 업데이트할 수 없습니다. 새 버전을 사용하려면 이미지를 다시 빌드하세요.

## 서비스 {#service}

| 작업               | 명령                                                                                   |
| ------------------ | -------------------------------------------------------------------------------------- |
| 시작               | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist` |
| 중지               | `sudo launchctl bootout system/io.delino.ownsand-agent`                                |
| 다시 시작          | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                           |
| 로그 보기          | `sudo tail -f /Library/Logs/ownsand-agent.log`                                         |
| 에이전트 상태 확인 | `sudo ownsand-agent status`                                                            |

서비스는 Mac이 켜질 때, 사용자가 로그인하기 전에 시작됩니다. Mac이 잠자기 상태로 전환되지 않도록 설정하세요. 잠자기 상태인 Mac은 오프라인입니다.

**경고:** 서비스를 중지하거나 다시 시작하면 Mac의 모든 샌드박스가 종료됩니다. 예정된 작업을 하기 전에 [기기를 비우세요](/ko/guide/ownsand/manage-devices#drain).

## 제한 사항

- Mac 한 대에는 macOS 샌드박스가 동시에 최대 2개까지 있을 수 있습니다. 일시 중지된 샌드박스는 포함되고, Linux 샌드박스는 포함되지 않습니다.
- 에이전트는 자체 네트워크 프로그램으로 샌드박스를 네트워크에 연결합니다. Mac에 네트워크 인터페이스나 방화벽 규칙을 만들지 않습니다.
- macOS 스냅샷은 해당 스냅샷의 하드웨어 모델을 지원하는 Mac에서만 실행됩니다.

## 다음 단계

- [기기 관리](/ko/guide/ownsand/manage-devices): 한도, 업데이트, 제거.
- [스냅샷과 템플릿](/ko/guide/ownsand/snapshots-and-templates): 준비한 macOS 디스크 보관.
