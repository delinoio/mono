# Linux 기기

Linux 기기는 각 샌드박스를 KVM에서 Firecracker microVM으로 실행합니다. 이 페이지에서는 요구 사항과 에이전트가 기기에서 변경하는 사항을 설명합니다. 설치 단계는 [빠른 시작](/ko/guide/ownsand/quickstart#install-the-agent)을 참조하세요.

## 요구 사항

| 항목          | 요구 사항                                                                             |
| ------------- | ------------------------------------------------------------------------------------- |
| 프로세서      | 하드웨어 가상화를 지원하는 `amd64` 또는 `arm64`                                       |
| KVM           | `/dev/kvm`에 대한 읽기 및 쓰기 권한                                                   |
| Firecracker   | `v1.17.0`, 서비스의 `PATH`에 있어야 함. 릴리스 파일처럼 정적 실행 파일이어야 함       |
| 네트워크 도구 | 아웃바운드 네트워크 접근이 필요한 샌드박스용 `ip`와 `nft`                             |
| 권한          | 서비스는 루트로 실행됩니다. Linux capability만 있는 사용자로는 부족합니다             |
| 사용자 ID     | 사용자 ID와 그룹 ID `2000000000`~`2000016383`이 비어 있어야 하며, 샌드박스 전용입니다 |
| 상태 디렉터리 | 프로그램 실행, 하드 링크, 장치 파일을 허용하는 파일 시스템                            |
| 서비스 관리자 | 제공된 서비스 정의를 사용하려면 `systemd` 필요                                        |
| 디스크        | 기본 이미지와 모든 샌드박스의 디스크 전체를 동시에 저장할 수 있는 공간                |

다른 버전의 Firecracker를 사용해도 에이전트가 시작되지만, 에이전트 상태에 `v1.17.0`으로 테스트되었다는 안내가 표시됩니다.

각 샌드박스의 디스크는 기본 이미지의 복사본입니다. reflink를 지원하는 XFS나 Btrfs처럼 쓰기 시 복사(copy-on-write)를 지원하는 파일 시스템에서는 복사 속도가 빠릅니다. 다른 파일 시스템에서는 에이전트가 데이터를 복사합니다. 이런 파일 시스템에서 [메모리 상태](/ko/guide/ownsand/snapshots-and-templates#contents)가 포함된 스냅샷을 복원하려면 메모리 복사본을 저장할 여유 공간도 필요합니다.

## 설치 준비

빠른 시작을 따라 하기 전에 다음 사항을 확인하세요.

1. 기기에서 [방화벽 표](/ko/guide/ownsand/networking#firewall)에 있는 호스트로 연결할 수 있어야 합니다. 인바운드 포트를 열 필요는 없습니다.
2. 기기의 네트워크 인터페이스가 `172.30.0.0/16` 범위의 주소를 사용하지 않아야 합니다. 에이전트는 샌드박스와 연결하는 데 이 범위를 예약해 둡니다. 이 범위의 주소가 사용 중이면 아웃바운드 접근이 필요한 샌드박스는 시작되지 않습니다. 네트워크를 사용하지 않는 샌드박스는 영향을 받지 않습니다.
3. 기기의 시계가 정확해야 합니다. 기기와 호출자의 시계가 몇 분 이상 차이 나면 OwnSand가 명령을 거부합니다.

## Firecracker jail {#jail}

에이전트는 각 샌드박스의 Firecracker 프로세스를 별도의 jail에서 실행합니다.

- 프로세스는 루트가 아니라 예약된 ID 범위의 별도 사용자와 그룹으로 실행됩니다.
- `chroot`가 프로세스를 해당 샌드박스의 파일이 있는 전용 디렉터리로 제한합니다.
- 네트워크 모드가 `none`인 샌드박스에서는 프로세스도 네트워크를 사용할 수 없습니다.

jail은 에이전트가 직접 구성하므로 Firecracker의 `jailer` 프로그램은 필요하지 않습니다. 에이전트가 jail을 구성하지 못하면 샌드박스가 시작되지 않습니다.

jail은 에이전트 버전 0.4.0 이상에서 사용합니다. Linux capability를 가진 다른 사용자로 서비스를 실행하도록 변경했다면 업데이트하기 전에 루트로 되돌리세요.

## 서비스 {#service}

`sudo ownsand-agent service install`은 `/etc/systemd/system/ownsand-agent.service` 파일을 작성합니다. 이 명령은 실행한 파일의 경로를 사용하므로 먼저 에이전트를 최종 위치에 설치하세요. 아무것도 변경하지 않고 서비스 정의만 확인하려면 `ownsand-agent service print`를 실행하세요.

| 작업                     | 명령어                                      |
| ------------------------ | ------------------------------------------- |
| 시작 및 자동 시작 활성화 | `sudo systemctl enable --now ownsand-agent` |
| 중지                     | `sudo systemctl stop ownsand-agent`         |
| 다시 시작                | `sudo systemctl restart ownsand-agent`      |
| 로그 확인                | `sudo journalctl -u ownsand-agent`          |
| 에이전트 상태 확인       | `sudo ownsand-agent status`                 |

`systemd`는 에이전트가 중지되면 5초 후에 다시 시작합니다. 단, 기기가 등록되지 않은 경우에는 다시 시작하지 않습니다.

**경고:** 기본적으로 서비스를 중지하거나 다시 시작하면 [일시 중지된 샌드박스](/ko/guide/ownsand/sandboxes#pause)를 포함하여 기기의 모든 샌드박스가 종료됩니다. 예정된 작업을 하기 전에 [기기를 비우세요](/ko/guide/ownsand/manage-devices#drain).

## 다른 경로 사용

에이전트는 환경 변수에서 설정을 읽습니다. `service install` 명령을 실행할 때 환경 변수를 설정하면 해당 명령이 환경 변수를 서비스 정의에 복사합니다. 다음 예시에서는 모든 에이전트 데이터를 다른 디스크에 저장합니다. 이 디스크를 `noexec`나 `nodev` 옵션으로 마운트하지 마세요.

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

이후 `status` 등 에이전트 명령을 실행할 때마다 동일한 값을 사용하세요. [에이전트 참조](/ko/guide/ownsand/agent#environment-variables)에는 `PATH`에 없는 Firecracker 파일을 지정하는 `OWNSAND_AGENT_FIRECRACKER_BINARY` 등 모든 변수가 나열되어 있습니다.

## 기기 네트워크 변경 사항

아웃바운드 접근이 필요한 샌드박스를 위해 에이전트는 다음 작업을 합니다.

- 샌드박스마다 네트워크 장치를 하나씩 만듭니다. 장치 이름은 `osb-`로 시작합니다.
- IPv4 포워딩이 꺼져 있으면 아웃바운드 접근이 가능한 샌드박스가 실행되는 동안 활성화하고, 그 후에는 이전 설정을 복원합니다. 에이전트가 포워딩을 켠 동안에는 기기의 다른 네트워크 인터페이스 사이에서 새로 라우팅하는 것을 차단합니다. VPN이나 컨테이너 런타임처럼 기기에서 트래픽을 라우팅해야 한다면 샌드박스를 만들기 전에 `net.ipv4.ip_forward=1`을 영구적으로 설정하세요.
- `inet ownsand`라는 이름의 `nftables` 테이블 하나를 관리합니다. 이 테이블은 샌드박스의 인터넷 접근을 허용하고 기기와 사설 네트워크로의 접근을 차단합니다. 에이전트는 다른 테이블을 변경하지 않습니다.
- 샌드박스의 DNS 질의를 기기의 `/etc/resolv.conf`에 있는 첫 번째 네임 서버로 전달합니다.

에이전트는 30초마다 자체 테이블이 있는지 확인하고, 다른 프로그램이 테이블을 삭제한 경우 다시 만듭니다. 자체 방화벽 규칙이 포워딩되는 트래픽을 차단하는 경우 `osb-*` 장치에서 오는 트래픽을 허용하세요.

## 다음 단계

- [기본 이미지](/ko/guide/ownsand/base-images): Linux 샌드박스를 시작하는 데 사용하는 파일입니다.
- [기기 관리](/ko/guide/ownsand/manage-devices): 한도, 업데이트, 제거 방법을 설명합니다.
