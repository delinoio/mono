# 기본 이미지

기본 이미지는 새 샌드박스를 시작할 때 사용하는 디스크입니다. 각 기기에는 Linux, macOS, Windows 기본 이미지를 각각 하나씩만 둘 수 있습니다. Delino는 서명된 Linux 이미지를 제공하며 `ownsand-agent image install`로 다운로드합니다. macOS와 Windows 이미지는 직접 빌드합니다. 이미지는 해당 기기에 보관되며, OwnSand는 한 기기에서 다른 기기로 기본 이미지를 복사하지 않습니다.

## 사용 가능한 이미지

| 이미지  | 기기                  | 출처                                                                                    | 최소 샌드박스 디스크 크기 |
| ------- | --------------------- | --------------------------------------------------------------------------------------- | ------------------------- |
| Linux   | Linux, macOS, Windows | `ownsand-agent image install`, 소스 저장소의 빌드 스크립트 또는 자체 디스크 이미지 사용 | 이미지 크기               |
| macOS   | macOS                 | [`ownsand-agent image build`](/ko/guide/ownsand/macos-devices#macos-base-image)         | 기본값 64 GiB             |
| Windows | Windows (x64)         | [`ownsand-agent image build`](/ko/guide/ownsand/windows-devices#windows-base-image)     | 기본값 32 GiB             |

샌드박스를 만들면 OwnSand가 이미지를 요청한 크기의 디스크로 복사하고, 샌드박스의 파일 시스템은 이 크기에 맞게 확장됩니다. 샌드박스의 디스크는 이미지보다 작을 수 없습니다.

## Linux 이미지 {#linux-image}

Linux 이미지는 두 파일로 구성됩니다.

- `vmlinux`는 기기의 프로세서에 맞는 압축되지 않은 Linux 커널입니다.
- `rootfs.ext4`는 ext4 파일 시스템이 하나 있고 파티션 테이블은 없는 디스크 이미지입니다. `/sbin/init`은 OwnSand 게스트 도우미입니다.

에이전트는 다음 디렉터리에서 두 파일을 읽습니다. 다른 경로를 사용하려면 `OWNSAND_AGENT_LINUX_KERNEL`과 `OWNSAND_AGENT_LINUX_ROOTFS` 변수를 설정하세요.

| 기기    | 디렉터리                                                   |
| ------- | ---------------------------------------------------------- |
| Linux   | `/var/lib/ownsand-agent/images/linux/`                     |
| macOS   | `/Library/Application Support/ownsand-agent/images/linux/` |
| Windows | `C:\ProgramData\ownsand-agent\images\linux\`               |

### 이미지 다운로드 {#download-the-linux-image}

기기에서 다음 명령을 실행하세요. Windows에서는 관리자 권한으로 실행한 PowerShell에서 `.\ownsand-agent.exe image install`을 실행합니다.

```sh
sudo ownsand-agent image install
```

에이전트는 기기의 프로세서에 맞는 이미지를 다운로드하여 검증한 후 `Linux base image ready`를 출력합니다. 기기에 이미 Linux 이미지가 있으면 `ownsand-agent image install`은 기존 이미지를 그대로 두며 제자리에서 업그레이드하지 않습니다. 이전 이미지를 새로 고치려면(예: Firecracker 디스크 전용 스냅샷의 게스트 파일 시스템 동결 지원 추가) 먼저 기존 파일을 교체하거나 삭제하세요.

이 이미지는 Bash, `apt-get`, Git, `curl`, TLS 인증서가 포함된 Debian 시스템입니다. 이 이미지로 샌드박스를 만들려면 디스크가 1 GiB 이상이어야 합니다.

### 작은 이미지 빌드

`build-image.sh` 스크립트는 Docker를 사용하여 두 파일을 모두 빌드합니다. Linux, macOS, WSL에서 실행할 수 있습니다.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh <amd64|arm64> <output-directory> [size-in-MiB]
```

- 루트 파일 시스템의 기본 크기는 256 MiB입니다. 세 번째 인수로 크기를 변경할 수 있습니다.
- 기기의 아키텍처를 사용하세요. 다른 아키텍처용으로도 빌드할 수 있지만, Docker에 에뮬레이션이 필요하며 빌드 속도가 느려집니다.
- 커널 소스는 `~/.cache/ownsand-kernel`에 보관되며 이후 빌드에서 다시 사용됩니다. 다른 디렉터리를 사용하려면 `OWNSAND_KERNEL_CACHE`를 설정하세요.

작은 이미지에는 BusyBox만 들어 있습니다. Bash, 패키지 관리자, 공유 라이브러리, TLS 인증서가 없습니다. 공유 라이브러리가 필요한 프로그램은 실행되지 않습니다. 대부분의 작업에는 [더 큰 Linux 이미지](/ko/guide/ownsand/larger-linux-image)를 사용하세요.

### Linux 샌드박스의 특징

다음 사항은 모든 Linux 이미지에 적용됩니다.

- 명령은 `root` 권한으로 실행됩니다. 게스트 도우미가 init 프로세스이므로 `systemd`와 해당 서비스는 실행되지 않습니다. 필요한 서비스는 직접 명령을 실행하여 시작하세요.
- 호스트 이름은 `sandbox`입니다.
- `/tmp`, `/run`, `/dev/shm`은 메모리에 있습니다. 이 디렉터리의 파일은 샌드박스의 메모리를 사용하며 디스크 스냅샷에 포함되지 않습니다.
- 커널 버전은 6.18입니다. 이미지에 로드 가능한 커널 모듈이 없으므로 샌드박스에서는 Docker를 비롯한 컨테이너 엔진이 작동하지 않습니다.

## 이미지 교체 {#replace-an-image}

새 이미지는 새 샌드박스에만 사용됩니다. 기존 샌드박스, 스냅샷, 템플릿은 각자의 디스크를 그대로 유지합니다.

Linux 기기에서 Linux 이미지를 교체하려면 새 파일을 기존 파일과 같은 디렉터리에 복사한 다음 이름을 변경하세요. 이렇게 하면 같은 순간에 시작되는 샌드박스가 일부만 복사된 파일을 읽는 일이 없습니다.

```sh
sudo install -m 0600 "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

macOS 또는 Windows 이미지를 교체하려면 `ownsand-agent image build`를 다시 실행하세요. 에이전트는 새 이미지가 한 번 부팅되고 빌드가 완료될 때까지 기존 이미지를 유지합니다. 빌드에 실패하면 기존 이미지를 계속 사용합니다.

어떤 종류의 이미지를 처음 추가하면 에이전트를 다시 시작하지 않아도 새 이미지가 OwnSand에 보고됩니다. 보고가 도착하기 전까지는 샌드박스 생성이 `the device has not built the base image` 오류와 함께 실패합니다.

## 여러 기기에서 동일한 이미지 사용

OwnSand는 요청한 기본 이미지가 있는 기기를 선택하지만 이미지의 내용은 비교하지 않습니다. 기기마다 Linux 이미지가 다르면 샌드박스가 그중 어느 이미지로든 시작될 수 있습니다.

- 아키텍처가 동일한 모든 기기에 같은 `vmlinux`와 `rootfs.ext4`를 복사하세요.
- 또는 준비된 샌드박스 하나로 [템플릿](/ko/guide/ownsand/snapshots-and-templates)을 만들고 스냅샷을 내보내세요. 그러면 운영 체제와 아키텍처가 동일한 다른 기기에서 필요할 때 해당 스냅샷을 다운로드합니다.

## 다음 단계

- [더 큰 Linux 이미지](/ko/guide/ownsand/larger-linux-image): Linux 배포판으로 이미지를 빌드합니다.
- [스냅샷과 템플릿](/ko/guide/ownsand/snapshots-and-templates): 샌드박스에 도구를 설치하고 그 상태를 보관합니다.
