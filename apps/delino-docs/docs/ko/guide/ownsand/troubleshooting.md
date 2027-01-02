# 문제 해결

메시지나 증상을 찾아 해결 방법을 적용하세요. 먼저 다음 명령을 실행하세요.

- 기기에서: 루트 또는 관리자 권한으로 `ownsand-agent status`를 실행하세요. 그런 다음 [에이전트 로그](/ko/guide/ownsand/agent#files)를 확인하세요.
- 내 컴퓨터에서: `--verbose`를 추가해 CLI 명령을 다시 실행하세요.

## 등록 {#enrollment}

| 메시지                                                              | 원인 및 해결 방법                                                                                                                                                              |
| ------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `invalid enrollment token`                                          | 토큰이 잘못되었거나, 만료되었거나, 폐기되었거나, 이미 사용되었습니다. 새 토큰을 만드세요                                                                                       |
| `the enrollment token is empty`                                     | 토큰을 입력하지 않고 Enter 키를 눌렀거나 토큰 파일이 비어 있습니다                                                                                                             |
| `enrollment link expired or closed. Run ownsand-agent enroll again` | 10분 이내에 링크를 승인하지 않았거나 링크를 더 이상 사용할 수 없습니다. 명령을 다시 실행하고 새 링크를 승인하세요                                                              |
| `this device is already enrolled; run ... reset first`              | 기기가 이미 조직에 속해 있습니다. 그 조직에서 기기를 제거하고 [기기를 초기화](/ko/guide/ownsand/manage-devices#reset)하세요                                                    |
| `billing account required` 또는 `billing blocked`                   | 지금은 조직에 기기를 추가할 수 없습니다. [결제](#billing)를 참고하세요                                                                                                         |
| `enrollment timed out`, `connection refused` 또는 `no such host`    | 기기가 TCP 포트 443을 통해 `ownsand-relay.api.delino.io`에 연결할 수 없습니다. [방화벽](/ko/guide/ownsand/networking#firewall)을 확인하고 같은 토큰으로 명령을 다시 실행하세요 |
| 상태 디렉터리에 대한 `permission denied`                            | 루트 또는 관리자 권한으로 명령을 실행하세요                                                                                                                                    |

## 기기가 오프라인인 경우 {#offline}

1. 서비스가 실행 중인지 확인하세요. [Linux](/ko/guide/ownsand/linux-devices#service), [macOS](/ko/guide/ownsand/macos-devices#service) 또는 [Windows](/ko/guide/ownsand/windows-devices#service)에 해당하는 명령을 사용하세요.
2. 로그의 마지막 부분을 확인하세요.

| 로그 메시지 또는 증상                         | 원인 및 해결 방법                                                                                                                           |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is not enrolled`                  | 등록 정보가 없거나 기기가 제거되었습니다. 서비스가 코드 3으로 종료됩니다. 기기를 등록하고 서비스를 시작하세요                               |
| `open state directory failed`                 | 에이전트가 데이터 디렉터리를 사용할 수 없습니다. 디렉터리가 사용 가능한 디스크에 있는지, 루트나 관리자만 소유하고 있는지 확인하세요         |
| `sandbox runtime unavailable`                 | 메시지의 `error` 필드를 확인하세요. `OWNSAND_AGENT_RUNTIME`을 설정했다면 해당 설정을 제거하고 서비스를 다시 설치하세요                      |
| `invalid OWNSAND_AGENT_LOG_LEVEL`             | `debug`, `info`, `warn` 또는 `error`를 사용하고 서비스를 다시 설치하세요                                                                    |
| 연결 오류가 반복됨                            | 방화벽이 TCP 포트 443을 차단하거나 프록시가 연결 전 구간에서 HTTP/2를 지원하지 않습니다                                                     |
| 기기의 연결과 연결 해제가 반복됨              | 디스크를 복사한 경우 등으로 두 기기의 ID가 같을 수 있습니다. 한 기기를 [초기화](/ko/guide/ownsand/manage-devices#reset)하고 다시 등록하세요 |
| 기기가 절전 모드로 전환되는 노트북 또는 Mac임 | 절전 모드를 끄세요                                                                                                                          |

## 기기 검사 {#device-checks}

`ownsand-agent status`는 기기의 검사 항목을 나열합니다. 검사 결과가 `failed`인 항목이 있으면 기기에서 실행할 수 있는 샌드박스가 제한됩니다.

| 검사 항목                    | 기기    | 해결 방법                                                                                                                                                        |
| ---------------------------- | ------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `kvm-access`                 | Linux   | `/dev/kvm`이 없거나 접근할 수 없습니다. 펌웨어에서 가상화를 활성화하거나 클라우드 환경에서 중첩 가상화를 활성화하세요. KVM 커널 모듈이 로드되었는지 확인하세요   |
| `firecracker-binary`         | Linux   | `/usr/local/bin`과 같이 서비스의 `PATH`에 포함된 디렉터리에 Firecracker `v1.17.0`을 설치하세요                                                                   |
| `firecracker-jail`           | Linux   | 에이전트가 Firecracker를 격리할 수 없습니다. [제공된 서비스 정의](/ko/guide/ownsand/linux-devices#service)처럼 모든 capability를 가진 루트로 서비스를 실행하세요 |
| `outbound-network`           | Linux   | 세부 정보에 표시된 프로그램(`ip` 또는 `nft`)을 설치하고 루트 권한으로 서비스를 실행하세요. 네트워크 모드가 `none`인 샌드박스는 여전히 작동합니다                 |
| `linux-base-image`           | 전체    | `ownsand-agent image install`을 실행하거나 직접 준비한 `vmlinux`와 `rootfs.ext4`를 [이미지 디렉터리](/ko/guide/ownsand/base-images#linux-image)에 복사하세요     |
| `virtualization-framework`   | macOS   | Mac에서 가상 머신을 시작할 수 없습니다. 예를 들어 Mac 자체가 가상 머신인 경우입니다                                                                              |
| `virtualization-entitlement` | macOS   | 에이전트의 서명이 없거나 변경되었습니다. 릴리스의 원본 파일을 다시 설치하세요                                                                                    |
| `macos-base-image`           | macOS   | macOS 샌드박스에만 필요합니다. [이미지를 빌드](/ko/guide/ownsand/macos-devices#macos-base-image)하세요                                                           |
| `hyper-v`                    | Windows | Hyper-V를 활성화하고 컴퓨터를 다시 시작하세요. 에이전트를 서비스로 실행하거나 관리자 권한으로 연 명령 프롬프트에서 실행하세요                                    |
| `windows-base-image`         | Windows | Windows 샌드박스에만 필요합니다. [이미지를 빌드](/ko/guide/ownsand/windows-devices#windows-base-image)하세요                                                     |

상태에 `Capabilities: unknown`이 표시되면 실행 중인 에이전트가 아직 연결되지 않은 것입니다.

## 샌드박스를 실행할 수 있는 기기가 없는 경우 {#placement-errors}

메시지는 `no device can run the sandbox:`로 시작하고 사유로 끝납니다. 기기가 여러 대여도 메시지에는 사유가 하나만 표시됩니다.

다음 사유의 오류 코드는 `failed_precondition`입니다. 요청이나 기기를 변경하세요.

| 사유                                                                                                                                                                | 해결 방법                                                                                              |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `no enrolled device`                                                                                                                                                | 기기를 추가하세요                                                                                      |
| `the request has more vCPUs than the device vCPU limit`, `the request needs more memory than the device limit`, `the request needs more disk than the device limit` | 요청량을 줄이거나 [한도](/ko/guide/ownsand/manage-devices#limits)를 늘리세요. 새 기기의 한도는 0입니다 |
| `the device has not built the base image`                                                                                                                           | 기기에 기본 이미지를 설치하세요                                                                        |
| `the device does not support the guest OS`, `the device does not support macOS guests`                                                                              | [지원 기기 목록](/ko/guide/ownsand)에 있는 기기를 사용하거나 실패한 검사를 해결하세요                  |
| `the request needs more disk than a Hyper-V Linux guest supports`, `the request needs more disk than a Hyper-V Windows guest supports`                              | 더 작은 디스크를 요청하세요. Windows 기기에서 Linux 샌드박스의 디스크는 최대 2040 GiB입니다            |
| `the device cannot provide outbound networking`                                                                                                                     | `outbound-network` 검사를 해결하거나 `--network none`을 사용하세요                                     |
| `Windows guests require NONE networking`                                                                                                                            | `--network none`을 사용하세요                                                                          |
| `macOS guests need an Apple silicon Mac`                                                                                                                            | Mac 기기를 사용하세요                                                                                  |
| `host OS does not match`, `architecture does not match`                                                                                                             | `--os` 또는 `--arch`를 변경하세요                                                                      |
| `the snapshot is not on this device and is not exported`                                                                                                            | 스냅샷을 내보내거나 `--device`를 제거하세요                                                            |
| `the snapshot needs a device with the same OS and architecture`                                                                                                     | 원래 기기와 OS, 아키텍처가 같은 기기를 사용하세요                                                      |
| `the device does not support the snapshot's macOS hardware model`                                                                                                   | 원래 Mac을 사용하거나 다른 Mac에서 스냅샷을 만드세요                                                   |
| `the device lacks the virtualization entitlement`                                                                                                                   | macOS용 원본 에이전트를 다시 설치하세요                                                                |

다음 사유의 오류 코드는 `unavailable`입니다. 나중에 다시 시도하세요.

| 사유                                                                                                                                 | 해결 방법                                                                                                                                              |
| ------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `the device is offline`                                                                                                              | [기기가 오프라인인 경우](#offline)를 참고하세요                                                                                                        |
| `the device paused new work`                                                                                                         | 기기에서 새 작업 수락이 로컬로 일시 중지되었습니다(예: Lino 같은 로컬 데스크톱 앱에서 중지). 샌드박스를 다시 받을 준비가 되면 해당 기기에서 재개하세요 |
| `running sandboxes hold the vCPU capacity`, `running sandboxes hold the memory capacity`, `running sandboxes hold the disk capacity` | 기다리거나 샌드박스를 삭제하세요. 일시 중지된 샌드박스도 용량을 사용합니다                                                                             |
| `the device does not have enough free disk space`                                                                                    | 스냅샷을 삭제하거나 기기의 디스크 공간을 확보하세요                                                                                                    |
| `the host has insufficient available memory`                                                                                         | 컴퓨터의 여유 메모리가 샌드박스에 필요한 양보다 적습니다. 기기의 프로그램을 종료하거나 메모리를 더 적게 요청하세요                                     |
| `the device already runs two macOS guests`                                                                                           | 기다리거나 macOS 샌드박스를 삭제하세요                                                                                                                 |
| `a running sandbox uses the macOS machine identifier of the snapshot`                                                                | 동일한 원본에서 만든 macOS 샌드박스는 한 번에 하나만 실행할 수 있습니다. 기다리거나 다른 샌드박스를 삭제하세요                                         |
| `the device has not reported its capabilities`                                                                                       | 에이전트가 연결된 지 얼마 되지 않았습니다. 1분 후에 다시 시도하세요                                                                                    |
| `the device is draining for an agent update`, `the device is installing an agent update`, `the device runs a revoked agent version`  | 실행 중인 샌드박스가 종료되고 [업데이트](/ko/guide/ownsand/manage-devices#updates)가 설치될 때까지 기다리세요                                          |

`device not found` 오류는 `--device`로 지정한 기기가 이 조직에 없다는 뜻입니다.

## 샌드박스가 "생성 실패"로 종료된 경우 {#create-failed}

OwnSand는 콘솔이나 CLI에 원인을 표시하지 않습니다. 에이전트 로그에서 `sandbox create failed`와 샌드박스 ID를 검색하세요. Linux 기기에서는 다음 명령을 사용하세요.

```sh
sudo journalctl -u ownsand-agent | grep 'sandbox create failed' | tail
```

일반적인 원인은 다음과 같습니다.

- **디스크가 너무 작습니다.** 로그에 `the Linux base image needs at least` 또는 `the snapshot disk needs at least`와 함께 크기가 표시됩니다. 더 큰 디스크를 요청하세요. macOS 또는 Windows 샌드박스의 경우 디스크 크기와 이미지 크기를 비교하세요.
- **게스트가 응답하지 않습니다.** 샌드박스가 한동안 생성 중 상태에 머물다가 실패합니다. 직접 만든 Linux 이미지에서는 `/sbin/init`이 게스트 도우미인지, 도우미가 기기 아키텍처에 맞는 정적 실행 파일인지, 이미지에 파티션 테이블이 없는지 확인하세요.
- **jail을 구성할 수 없습니다.** Linux에서 상태 디렉터리가 `noexec`나 `nodev`로 마운트된 파일 시스템에 있거나 Firecracker가 정적 실행 파일이 아닌 경우입니다. [Firecracker jail](/ko/guide/ownsand/linux-devices#jail)을 참고하세요.
- **네트워크를 시작할 수 없습니다.** Linux에서는 기기의 인터페이스가 `172.30.0.0/16` 범위의 주소를 사용 중이거나 `nft`가 오류를 보고한 경우입니다. `--network none`으로 테스트하세요.
- **기기에 여유 디스크 공간이 없거나 한도가 변경되었습니다.** 디스크 여유 공간과 기기 한도를 확인하세요.
- **내보낸 스냅샷을 다운로드하지 못했습니다.** 기기가 `*.r2.cloudflarestorage.com`에 연결할 수 있는지 확인하세요.

## 샌드박스가 예기치 않게 종료된 경우 {#ended}

| 사유                | 원인 및 해결 방법                                                                                                                                             |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **유휴 TTL 만료**   | 일정 시간 동안 실행된 명령이나 복사된 파일이 없었습니다. 백그라운드 프로세스는 활동으로 간주되지 않습니다. 유휴 TTL을 늘리거나 명령을 계속 실행 상태로 두세요 |
| **최대 TTL 만료**   | 샌드박스가 최대 수명에 도달했습니다. 일시 중지된 시간도 포함됩니다                                                                                            |
| **기기에서 유실됨** | 에이전트나 기기가 다시 시작되었거나, 운영 체제 업데이트로 컴퓨터가 다시 시작되었거나, 샌드박스의 시스템이 비정상 종료되었거나 꺼졌습니다                      |
| **기기 제거됨**     | 관리자가 기기를 제거했습니다                                                                                                                                  |

## 명령 및 파일 {#operations}

| 메시지                                                                                                        | 원인 및 해결 방법                                                                                                                            |
| ------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| `the command could not start (program-not-found)`                                                             | 프로그램이 샌드박스에 없거나 `PATH`에 포함되어 있지 않습니다. 작은 Linux 이미지에는 BusyBox만 있습니다                                       |
| `program interpreter is not available`                                                                        | 프로그램에 필요한 공유 라이브러리나 인터프리터가 이미지에 없습니다. [더 큰 이미지](/ko/guide/ownsand/larger-linux-image)를 사용하세요        |
| `the command could not start (permission-denied)`                                                             | 파일에 실행 권한이 없습니다. `file write --mode 0755`로 권한을 설정하세요                                                                    |
| `sandbox is not in a state that allows this request`                                                          | 샌드박스가 일시 중지되었거나 종료 중입니다. 일시 중지되었다면 재개하세요                                                                     |
| `Sandbox <id> is paused; waiting until it resumes. ...`                                                       | `sandbox exec`가 일시 중지된 샌드박스를 기다리는 중입니다. 샌드박스를 재개하거나 Ctrl+C를 누르세요                                           |
| `operation expired, or the caller's clock may be behind`, `operation ID is more than 5 minutes in the future` | 내 컴퓨터와 기기의 시각이 다릅니다. 내 컴퓨터의 시각은 기기보다 최대 15분 늦거나 5분 빠른 범위까지 허용됩니다. 양쪽 시각을 모두 바로잡으세요 |
| `write: parent directory does not exist`                                                                      | 먼저 명령을 실행해 디렉터리를 만드세요                                                                                                       |
| `write: target is a directory`                                                                                | 디렉터리가 아닌 파일의 전체 경로를 지정하세요                                                                                                |
| `read: path is not a regular file`                                                                            | 디렉터리는 `tar`로 묶어 아카이브를 읽으세요                                                                                                  |
| `no space left on the guest disk`                                                                             | 파일을 삭제하거나 더 큰 디스크로 샌드박스를 만드세요. 읽기 작업에도 복사본을 위한 공간이 필요합니다                                          |
| `warning: output was lost`                                                                                    | 명령의 출력량이 연결을 통해 전송할 수 있는 양을 초과했습니다. 출력을 파일에 기록하세요                                                       |
| `data path: ...` 및 종료 상태 255                                                                             | 연결에 실패했습니다. 명령을 다시 실행하기 전에 샌드박스에서 이미 실행되었는지 확인하세요                                                     |
| 각 명령이 약 10초 후에 시작됨                                                                                 | 직접 연결이 실패한 뒤에야 릴레이가 사용됩니다. UDP를 허용하거나 `OWNSAND_TRANSPORT=relay`를 설정하세요                                       |

## 일시 중지, 재개, 스냅샷 및 템플릿 {#snapshots}

| 메시지                                                                                                   | 원인 및 해결 방법                                                                |
| -------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------- |
| `the agent did not confirm the sandbox command`, `the agent did not confirm the requested sandbox state` | 기기가 60초 이내에 응답하지 않았습니다. 샌드박스 상태를 확인하고 다시 시도하세요 |
| `the sandbox's device is offline`, `the sandbox's device has no live agent channel`                      | [기기가 오프라인인 경우](#offline)를 참고하세요                                  |
| `PauseSandbox is not allowed in state ...` 및 유사한 메시지                                              | 샌드박스가 실행 중 또는 일시 중지 상태가 아닙니다                                |
| `only a ready snapshot can be exported`, `only a ready snapshot can back a template`                     | 스냅샷이 준비될 때까지 기다리세요. 실패했다면 새 스냅샷을 만드세요               |
| `a template references the snapshot`                                                                     | 먼저 템플릿을 삭제하세요                                                         |
| `a template with this name already exists`                                                               | 다른 이름을 사용하세요                                                           |
| `no device that holds the snapshot has a live agent channel`                                             | 스냅샷이 있는 기기가 오프라인 상태입니다                                         |
| `invalid resources.disk_gib: must be at least the snapshot's disk size`                                  | 더 큰 디스크를 요청하세요                                                        |

## 접근 권한 {#access}

| 메시지                                                     | 원인 및 해결 방법                                                                                                     |
| ---------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'delino login' or set OWNSAND_API_KEY` | [`OWNSAND_API_KEY`](/ko/guide/ownsand/cli#sign-in)를 설정하세요                                                       |
| `this command needs an organization`                       | `OWNSAND_ORG`를 설정하거나 `--org`를 사용하세요                                                                       |
| `invalid organization_id: must be a canonical UUID v7`     | **설정**에서 조직 ID를 복사하세요. 조직 이름은 사용할 수 없습니다                                                     |
| `unauthenticated: invalid API key`                         | 키가 잘못되었거나 폐기되었습니다. 개인 키는 소유자가 조직에서 나가면 OwnSand가 폐기합니다                             |
| `not_found: organization not found`                        | 키가 `OWNSAND_ORG`에 지정된 조직과 다른 조직에 속해 있거나, 개인 키의 소유자에게 더 이상 OwnSand 접근 권한이 없습니다 |
| `permission_denied: API keys cannot perform this action`   | 로그인한 사용자만 실행할 수 있는 명령입니다. 콘솔을 사용하세요                                                        |
| `rate limit exceeded`                                      | 잘못된 요청이 너무 많거나 요청이 너무 빠릅니다. 잠시 기다리고 키를 확인하세요                                         |

## 결제 {#billing}

| 메시지                     | 원인                                                                                                                      | 영향                                                                                                                    |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `billing account required` | 연결된 결제 계정이 없습니다                                                                                               | 샌드박스 생성 및 재개, 웜 풀 생성 및 목표 수 증가, 스냅샷·템플릿·토큰 생성, 스냅샷 내보내기, 기기 추가를 할 수 없습니다 |
| `billing blocked`          | 구독이 활성 상태가 아니거나 잔액이 0 이하입니다                                                                           | 위와 동일합니다                                                                                                         |
| `billing suspended`        | 위 원인 중 하나가 3일 동안 지속되었습니다. 또는 이전 연결 해제 후 30일이 지나기 전에 결제 계정 연결이 다시 해제되었습니다 | 추가로 OwnSand가 실행 중인 샌드박스를 일시 중지하고 명령과 파일 작업을 거부합니다                                       |

[Delino Accounts](https://accounts.delino.io)에서 조직에 결제 계정을 연결하거나 구독을 갱신하고 크레딧을 충전하세요. OwnSand는 약 1분 후에 변경 사항을 인식합니다. 그런 다음 일시 중지했던 샌드박스를 재개합니다. 단, 최대 TTL에 도달한 샌드박스는 재개하지 않습니다. 읽기와 삭제는 항상 가능합니다. 결제 문제가 해결되기 전에는 거부된 요청을 다시 시도하지 마세요.

`delino ownsand billing status`로 현재 상태를 확인할 수 있습니다.

## 도움받기

문제를 해결할 수 없다면 [GitHub 저장소](https://github.com/delinoio/mono/issues)에 이슈를 등록하세요. 에이전트와 운영 체제의 버전, 메시지, 샌드박스나 기기의 ID를 함께 적어 주세요. API 키나 등록 토큰은 포함하지 마세요.
