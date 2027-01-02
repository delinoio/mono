# OwnSand

OwnSand는 팀이 소유한 기기를 프라이빗 샌드박스 클라우드로 전환합니다. 사용자와 프로그램은 이 기기에서 격리된 샌드박스를 생성하고 사용하고 삭제할 수 있습니다.

## 사용 대상

테스트 환경, 코딩 에이전트, 신뢰할 수 없는 코드를 실행하는 작업 등 자체 하드웨어에서 단기간 사용할 격리된 환경이 필요할 때 OwnSand를 사용하세요. [SandRun](/ko/guide/sandrun)은 OwnSand를 사용해 GitHub Actions 작업과 개발 세션을 실행합니다.

OwnSand는 컴퓨터를 제공하지 않습니다. 샌드박스를 생성하려면 먼저 Linux, macOS 또는 Windows 기기를 한 대 이상 추가해야 합니다.

## OwnSand 작동 방식

- **조직**에는 기기, 샌드박스, 멤버, API 키가 속합니다. 조직 간에는 아무것도 공유되지 않습니다.
- **기기**는 OwnSand 기기 에이전트를 실행하는 컴퓨터입니다. 각 기기는 하나의 조직에 속합니다.
- **컨트롤 플레인**은 Delino가 호스팅하는 서비스입니다. 각 샌드박스에 사용할 기기를 선택하고 접근 권한을 확인합니다. 샌드박스를 직접 실행하지는 않습니다.
- **기본 이미지**는 새 샌드박스를 시작할 때 사용하는 디스크입니다. 직접 설치하거나 빌드하며, 기기에 보관됩니다.
- **샌드박스**는 한 기기에서 실행되는 가상 머신입니다. 종료될 때까지 같은 기기에 유지됩니다.
- **스냅샷**은 샌드박스의 디스크를 저장합니다. **템플릿**은 스냅샷에 이름을 지정해 해당 스냅샷에서 샌드박스를 생성할 수 있게 합니다.

[콘솔](https://console.delino.io/products/ownsand), `delino` 명령줄 도구 또는 Go SDK를 통해 OwnSand를 사용할 수 있습니다. 콘솔에서는 샌드박스 안에서 명령을 실행하거나 파일을 볼 수 없습니다. 이러한 작업에는 명령줄 도구나 SDK를 사용하세요.

## 샌드박스 수명

샌드박스를 생성할 때 시간 제한을 설정합니다. **유휴 TTL**은 아무도 샌드박스를 사용하지 않는 시간이 설정한 한도에 도달하면 샌드박스를 종료합니다. **최대 TTL**은 샌드박스를 생성한 시점부터 최대 7일 이내의 지정된 시점에 샌드박스를 종료합니다. 두 제한 중 하나에 도달하면 OwnSand는 샌드박스와 디스크를 함께 삭제합니다. 최대 TTL은 선택 사항입니다. 설정하지 않으면 직접 삭제하거나 유휴 TTL이 만료될 때까지 샌드박스를 실행할 수 있습니다.

## 지원 기기

| 기기    | 샌드박스       | 요구 사항                                                                    |
| ------- | -------------- | ---------------------------------------------------------------------------- |
| Linux   | Linux          | `/dev/kvm`에 접근할 수 있는 `amd64` 또는 `arm64`                             |
| macOS   | Linux, macOS   | macOS 15 이상을 실행하는 Apple Silicon 탑재 기기                             |
| Windows | Linux, Windows | Hyper-V가 활성화된 Windows Server 또는 Windows 11 Pro, Enterprise, Education |

- 샌드박스의 프로세서 아키텍처는 기기와 동일합니다. OwnSand는 다른 아키텍처를 에뮬레이션하지 않습니다.
- Mac 한 대에서 macOS 샌드박스를 동시에 최대 두 개까지 실행할 수 있습니다.
- Windows 샌드박스에는 x64 기기가 필요합니다. 이 버전에서는 Windows 샌드박스에 네트워크 접근 권한이 없습니다.

## 이 버전의 제한 사항

- Delino는 Linux 기본 이미지만 제공합니다. macOS와 Windows 기본 이미지는 직접 빌드해야 합니다.
- 샌드박스는 네트워크에서 들어오는 연결을 허용하지 않습니다. 명령과 파일을 통해서만 샌드박스를 사용할 수 있습니다.
- 명령에 표준 입력이 제공되지 않으므로 대화형 프로그램은 작동하지 않습니다.
- 기기 에이전트를 중지하거나 다시 시작하면 실행 중인 샌드박스가 종료되며, 기본적으로 [일시 중지된 샌드박스](/ko/guide/ownsand/sandboxes#pause)도 종료됩니다.
- 샌드박스는 다른 기기로 이동하지 않습니다.
- TypeScript SDK는 아직 공개되지 않았습니다.

## OwnSand 설정

- [빠른 시작](/ko/guide/ownsand/quickstart): 아무것도 설정하지 않은 계정으로 시작해 Linux 기기의 샌드박스에서 명령을 실행하기까지의 과정입니다.
- [Linux 기기](/ko/guide/ownsand/linux-devices), [macOS 기기](/ko/guide/ownsand/macos-devices), [Windows 기기](/ko/guide/ownsand/windows-devices): 요구 사항과 설치 방법을 안내합니다.
- [기본 이미지](/ko/guide/ownsand/base-images): 각 이미지의 구성과 이미지를 빌드하거나 교체하는 방법을 설명합니다.
- [더 큰 Linux 이미지](/ko/guide/ownsand/larger-linux-image): 패키지 관리자가 포함된 Linux 배포판을 사용하는 방법을 안내합니다.
- [기기 관리](/ko/guide/ownsand/manage-devices): 한도 설정, 기기 비우기, 업데이트, 제거 방법을 안내합니다.

## 샌드박스 사용

- [샌드박스](/ko/guide/ownsand/sandboxes): 생성 옵션, 상태, 시간 제한, 일시 중지 및 재개 방법을 설명합니다.
- [명령 및 파일](/ko/guide/ownsand/commands-and-files): 명령을 실행하고 파일을 복사하는 방법을 안내합니다.
- [스냅샷과 템플릿](/ko/guide/ownsand/snapshots-and-templates): 준비된 샌드박스를 저장하고 이를 기반으로 새 샌드박스를 시작하는 방법을 안내합니다.
- [네트워킹](/ko/guide/ownsand/networking): 네트워크 모드, 연결, 방화벽 규칙을 설명합니다.

## 관리 및 참조

- [조직 및 접근 권한](/ko/guide/ownsand/organizations): 멤버, 역할, API 키를 설명합니다.
- [명령줄 도구](/ko/guide/ownsand/cli), [기기 에이전트](/ko/guide/ownsand/agent), [Go SDK](/ko/guide/ownsand/go-sdk)의 사용법을 안내합니다.
- [보안 및 데이터](/ko/guide/ownsand/security): 어떤 데이터가 어디에 저장되는지 설명하고 자격 증명을 교체하는 방법을 안내합니다.
- [문제 해결](/ko/guide/ownsand/troubleshooting): 메시지, 원인, 해결 방법을 안내합니다.

[계정 및 결제](/ko/guide/accounts-billing)에서 OwnSand 요금을 확인할 수 있습니다.
