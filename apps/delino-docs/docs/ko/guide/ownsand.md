# OwnSand

OwnSand는 팀이 소유한 기기를 프라이빗 샌드박스 클라우드로 전환합니다. 사용자와 프로그램은 이러한 기기에서 격리된 샌드박스를 생성하고 사용하고 삭제할 수 있습니다.

## 사용 대상

격리된 머신이 단기간 필요하고 자체 하드웨어에서 실행하려는 경우 OwnSand를 사용하세요. 테스트 환경, 코딩 에이전트, 신뢰할 수 없는 코드를 실행하는 작업 등에 사용할 수 있습니다. [SandRun](/ko/guide/sandrun)은 OwnSand를 사용하여 GitHub Actions 작업과 에이전트 세션을 실행합니다.

OwnSand는 컴퓨터를 제공하지 않습니다. 샌드박스를 생성하려면 먼저 Linux, macOS 또는 Windows 기기를 하나 이상 추가해야 합니다.

## OwnSand 작동 방식

- **조직**에는 기기, 샌드박스, 구성원, API 키가 속합니다. 조직 간에는 아무것도 공유되지 않습니다.
- **기기**는 OwnSand 기기 에이전트를 실행하는 머신입니다. 하나의 조직에 속합니다.
- **컨트롤 플레인**은 Delino가 호스팅하는 서비스입니다. 각 샌드박스를 실행할 기기를 선택하고 액세스 권한을 확인합니다. 샌드박스를 직접 실행하지는 않습니다.
- **기본 이미지**는 새 샌드박스를 시작할 때 사용하는 디스크입니다. 직접 빌드하며 기기에 보관됩니다.
- **샌드박스**는 한 기기에서 실행되는 가상 머신입니다. 종료될 때까지 해당 기기에 유지됩니다.
- **스냅샷**은 샌드박스의 디스크를 저장합니다. **템플릿**은 스냅샷에 이름을 지정하여 해당 스냅샷으로 샌드박스를 생성할 수 있게 합니다.

OwnSand는 [콘솔](https://ownsand.delino.io), `ownsand` 명령줄 도구 또는 Go SDK를 통해 사용할 수 있습니다. 콘솔에서는 샌드박스 내에서 명령을 실행하거나 파일을 볼 수 없습니다. 이러한 작업에는 명령줄 도구나 SDK를 사용하세요.

## 샌드박스 수명

샌드박스를 생성할 때 시간 제한을 설정합니다. **유휴 TTL**은 아무도 사용하지 않는 샌드박스를 종료합니다. **최대 TTL**은 생성 시점으로부터 최대 7일 이내의 지정된 시점에 샌드박스를 종료합니다. 두 시간 제한 중 하나에 도달하면 OwnSand가 샌드박스와 해당 디스크를 삭제합니다. 최대 TTL은 선택 사항입니다. 최대 TTL을 설정하지 않은 샌드박스는 직접 삭제하거나 유휴 TTL이 만료될 때까지 실행할 수 있습니다.

## 지원 기기

| 기기    | 샌드박스       | 요구 사항                                                                    |
| ------- | -------------- | ---------------------------------------------------------------------------- |
| Linux   | Linux          | `/dev/kvm`에 액세스할 수 있는 `amd64` 또는 `arm64`                           |
| macOS   | Linux, macOS   | macOS 15 이상을 실행하는 Apple Silicon                                       |
| Windows | Linux, Windows | Hyper-V가 활성화된 Windows Server 또는 Windows 11 Pro, Enterprise, Education |

- 샌드박스의 프로세서 아키텍처는 기기와 동일합니다. OwnSand는 다른 아키텍처를 에뮬레이션하지 않습니다.
- Mac 한 대에서 동시에 실행할 수 있는 macOS 샌드박스는 최대 2개입니다.
- Windows 샌드박스에는 x64 기기가 필요합니다. 이 버전에서는 Windows 샌드박스가 네트워크에 액세스할 수 없습니다.

## 이 버전의 제한 사항

- Delino는 기본 이미지를 제공하지 않습니다. 직접 빌드해야 합니다.
- 샌드박스는 네트워크에서 들어오는 연결을 허용하지 않습니다. 명령과 파일을 통해서만 사용할 수 있습니다.
- 명령에 표준 입력이 제공되지 않으므로 대화형 프로그램은 작동하지 않습니다.
- 기기 에이전트를 중지하거나 다시 시작하면 일시 중지된 샌드박스를 포함하여 해당 기기의 모든 샌드박스가 종료됩니다.
- 샌드박스는 다른 기기로 이동하지 않습니다.
- TypeScript SDK는 아직 배포되지 않았습니다.

## OwnSand 설정

- [빠른 시작](/ko/guide/ownsand/quickstart): Linux 기기를 사용하여 빈 계정에서 시작해 샌드박스에서 명령을 실행하기까지의 과정입니다.
- [Linux 기기](/ko/guide/ownsand/linux-devices), [macOS 기기](/ko/guide/ownsand/macos-devices), [Windows 기기](/ko/guide/ownsand/windows-devices): 요구 사항 및 설치 방법입니다.
- [기본 이미지](/ko/guide/ownsand/base-images): 각 이미지의 구성 요소와 빌드 또는 교체 방법입니다.
- [더 큰 Linux 이미지](/ko/guide/ownsand/larger-linux-image): 패키지 관리자가 포함된 Linux 배포판을 사용하는 방법입니다.
- [기기 관리](/ko/guide/ownsand/manage-devices): 제한 설정, 드레인, 업데이트 및 제거 방법입니다.

## 샌드박스 사용

- [샌드박스](/ko/guide/ownsand/sandboxes): 생성 옵션, 상태, 시간 제한, 일시 중지 및 재개 방법입니다.
- [명령과 파일](/ko/guide/ownsand/commands-and-files): 명령 실행 및 파일 복사 방법입니다.
- [스냅샷과 템플릿](/ko/guide/ownsand/snapshots-and-templates): 준비된 샌드박스를 저장하고 이를 기반으로 새 샌드박스를 시작하는 방법입니다.
- [네트워킹](/ko/guide/ownsand/networking): 네트워크 모드, 연결 및 방화벽 규칙입니다.

## 관리 및 참조

- [조직 및 액세스](/ko/guide/ownsand/organizations): 구성원, 역할 및 API 키입니다.
- [명령줄 도구](/ko/guide/ownsand/cli), [기기 에이전트](/ko/guide/ownsand/agent) 및 [Go SDK](/ko/guide/ownsand/go-sdk).
- [보안 및 데이터](/ko/guide/ownsand/security): 데이터별 저장 위치와 자격 증명 교체 방법입니다.
- [문제 해결](/ko/guide/ownsand/troubleshooting): 메시지, 원인 및 해결 방법입니다.

[계정 및 결제](/ko/guide/accounts-billing)에서 OwnSand 요금을 확인할 수 있습니다.
