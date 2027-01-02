# 기기 에이전트

이 페이지에서는 `ownsand-agent`의 명령, 설정, 파일, 종료 코드를 설명합니다. Linux와 macOS에서는 루트 권한으로, Windows에서는 관리자 권한으로 연 명령 프롬프트에서 명령을 실행하세요.

## 명령

| 명령                            | 용도                                                                            |
| ------------------------------- | ------------------------------------------------------------------------------- |
| `ownsand-agent enroll`          | 브라우저 승인 또는 일회용 토큰으로 기기를 추가합니다                            |
| `ownsand-agent run`             | 에이전트를 실행합니다. 서비스에서 이 명령을 사용합니다                          |
| `ownsand-agent status`          | 등록, 연결, 검사, 샌드박스, 스냅샷, 업데이트 상태를 표시합니다                  |
| `ownsand-agent impact`          | 제거의 영향을 받는 샌드박스와 로컬 데이터를 JSON으로 나열합니다                 |
| `ownsand-agent image install`   | 서명된 Linux 이미지를 다운로드합니다. 완전한 이미지가 이미 있으면 그대로 둡니다 |
| `ownsand-agent image build`     | macOS 또는 Windows 기본 이미지를 빌드합니다                                     |
| `ownsand-agent reset --yes`     | 모든 로컬 데이터와 기기 키를 삭제합니다                                         |
| `ownsand-agent service print`   | 아무것도 변경하지 않고 서비스 정의를 출력합니다                                 |
| `ownsand-agent service install` | 서비스 정의를 설치합니다                                                        |
| `ownsand-agent version`         | 버전을 출력합니다                                                               |

모든 명령에서 `--state-dir <directory>`와 `--no-color`를 사용할 수 있습니다. `NO_COLOR` 변수로도 색상 표시를 끌 수 있습니다.

### enroll

터미널에서 `ownsand-agent enroll`을 실행하세요. 토큰 플래그를 지정하지 않으면 터미널 세션에서는 브라우저 승인이 시작되고, 리디렉션된 입력에서는 한 줄을 등록 토큰으로 읽습니다. 신뢰할 수 있는 기기에서 링크를 열고 로그인한 다음 조직을 선택하세요. 기기 이름과 플랫폼을 확인하세요. 터미널에 표시된 코드를 입력하고 10분 이내에 승인하세요. 직접 시작한 요청만 승인하세요. 소유자와 OwnSand [관리자](/ko/guide/ownsand/organizations#roles)만 기기를 승인할 수 있습니다. 링크가 만료되면 명령을 다시 실행하세요.

터미널 없이 SSH를 사용하는 경우 `--browser`로 링크를 출력하세요. 등록을 자동화하려면 **등록 토큰**에서 일회용 토큰을 생성한 다음 파이프를 통해 명령에 전달하거나 `--token-file`을 사용하세요. 터미널에 토큰을 붙여넣으려면 `--token-stdin`을 사용하세요.

| 플래그          | 기본값                                | 의미                               |
| --------------- | ------------------------------------- | ---------------------------------- |
| `--browser`     | 꺼짐                                  | 브라우저 승인을 강제하고 링크 출력 |
| `--token-stdin` | 꺼짐                                  | 표준 입력에서 등록 토큰 읽기       |
| `--token-file`  | 없음                                  | 토큰이 들어 있는 파일              |
| `--name`        | 컴퓨터의 호스트 이름                  | OwnSand에 표시할 기기 이름         |
| `--api-url`     | `https://ownsand-relay.api.delino.io` | 컨트롤 플레인 주소                 |

다른 로컬 사용자가 프로세스의 인수를 읽을 수 있으므로 토큰을 인수로 전달할 수 없습니다. 등록 중 네트워크 오류가 발생하면 같은 토큰으로 명령을 다시 실행하세요. 토큰 하나로 기기 한 대를 추가할 수 있습니다.

등록 후에는 기기 이름을 변경할 수 없습니다.

### image build

플래그는 [macOS 기기](/ko/guide/ownsand/macos-devices#macos-base-image)와 [Windows 기기](/ko/guide/ownsand/windows-devices#windows-base-image)에서 확인할 수 있습니다.

### status

`status`는 로컬 파일을 읽으므로 서비스가 실행 중이 아닐 때도 작동합니다. `Connection` 줄에는 데이터가 기록된 시각이 표시됩니다. Linux 기기의 출력 예시는 다음과 같습니다.

```text
Enrollment: enrolled (device <device-id>, organization <organization-id>)
Control plane: https://ownsand-relay.api.delino.io
Connection: connected (as of 2026-01-15 09:30:12)
Agent: 0.4.0, runtime firecracker
Update: up to date
Capabilities: guest OSes linux; base images linux (reported 2026-01-15 09:30:10)
  kvm-access: passed (/dev/kvm is readable and writable)
  firecracker-binary: passed (Firecracker v1.17.0)
  firecracker-jail: passed (Linux capabilities for per-VM chroot, namespaces and identity are present)
  linux-base-image: passed (kernel and root file system are present)
  outbound-network: passed (CAP_NET_ADMIN, ip and nft for tap devices and nftables)
Sandboxes: 2 records
Snapshots: 1
```

각 검사 항목에 대한 설명은 [문제 해결](/ko/guide/ownsand/troubleshooting#device-checks)을 참고하세요.

## 환경 변수 {#environment-variables}

`service install`을 실행할 때 환경 변수를 설정하세요. 이 명령은 값이 설정된 변수를 서비스 정의에 복사합니다. 나중에 값을 변경한 경우 `service install`을 다시 실행하고 서비스를 다시 시작하세요. Windows에서는 서비스가 이미 설치되어 있으면 `service install`을 다시 실행할 수 없으므로 먼저 서비스를 제거하세요.

| 변수                                 | 기본값                                                                          | 의미                                                                                                   |
| ------------------------------------ | ------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `OWNSAND_AGENT_STATE_DIR`            | [파일](#files) 참조                                                             | 모든 에이전트 데이터를 저장하는 디렉터리                                                               |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                          | `debug`, `info`, `warn` 또는 `error`                                                                   |
| `OWNSAND_AGENT_MEMORY_STATE_PAUSE`   | `false`                                                                         | [일시 중지 시 메모리를 디스크에 저장](/ko/guide/ownsand/sandboxes#pause)하도록 시도합니다(실험적 기능) |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `PATH`에 있는 `firecracker`                                                     | Firecracker 실행 파일(Linux)                                                                           |
| `OWNSAND_AGENT_LINUX_KERNEL`         | 상태 디렉터리의 `images/linux/vmlinux`                                          | Linux 이미지의 커널                                                                                    |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | 상태 디렉터리의 `images/linux/rootfs.ext4`                                      | Linux 이미지의 루트 파일 시스템                                                                        |
| `OWNSAND_AGENT_API_URL`              | 등록 시 사용한 주소                                                             | 컨트롤 플레인 주소                                                                                     |
| `OWNSAND_AGENT_RUNTIME`              | Linux에서는 `firecracker`, macOS에서는 `virtualization`, Windows에서는 `hyperv` | 가상 머신을 실행하는 프로그램                                                                          |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`                        | 업데이트용 릴리스 목록                                                                                 |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | 없음                                                                            | 업데이트용 추가 공개 키(쉼표로 구분)                                                                   |

마지막 변수 네 개는 변경할 필요가 없습니다. `OWNSAND_AGENT_RUNTIME`의 `process` 값은 OwnSand 자체를 테스트할 때 사용합니다. 이 값은 격리 없이 호스트에서 직접 명령을 실행하므로 에이전트의 개발 빌드에서만 사용할 수 있습니다. 릴리스된 에이전트는 이 값이 설정되어 있으면 시작되지 않습니다.

## 파일 {#files}

| 내용            | Linux                                       | macOS                                                  | Windows                          |
| --------------- | ------------------------------------------- | ------------------------------------------------------ | -------------------------------- |
| 에이전트 데이터 | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent`   |
| 에이전트 로그   | systemd 저널                                | `/Library/Logs/ownsand-agent.log`                      | 에이전트 데이터 내의 `agent.log` |
| 서비스          | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | `ownsand-agent` 서비스           |

에이전트 데이터에는 기기 키, 샌드박스 디스크, 스냅샷, 기본 이미지가 포함됩니다. 루트 사용자만 읽을 수 있으며, Windows에서는 `SYSTEM`과 관리자만 읽을 수 있습니다. 두 컴퓨터가 하나의 기기 ID를 함께 쓸 수 없으므로 `identity.json`을 백업해 다른 컴퓨터에 복원하지 마세요.

로그는 JSON 형식입니다. 명령, 명령 출력, 파일 내용, 자격 증명은 포함되지 않습니다.

## 종료 코드

| 코드 | 의미                                                                           |
| ---- | ------------------------------------------------------------------------------ |
| `0`  | 성공                                                                           |
| `1`  | 오류                                                                           |
| `2`  | 잘못된 명령, 플래그 또는 설정                                                  |
| `3`  | 기기가 등록되지 않았습니다. 이 코드로 종료되면 서비스가 다시 시작되지 않습니다 |
