# 러너 이미지

러너는 OwnSand 이미지에서 시작됩니다. 각 러너는 새 샌드박스에서 시작되고 작업이 끝나면 SandRun이 샌드박스를 삭제하므로, 이미지에 작업에 필요한 도구가 포함되어 있어야 합니다.

러너 프로필에는 다음 두 가지 소스 중 하나를 사용할 수 있습니다.

- **게스트 OS의 OwnSand 기본 이미지:** 기기에 설치한 이미지입니다.
- **OwnSand 템플릿:** 도구를 설치한 샌드박스의 디스크를 저장한 것입니다.

OwnSand용으로 빌드하는 Linux 기본 이미지에는 BusyBox만 포함되어 있습니다. 개발 세션을 테스트하기에는 충분하지만 GitHub Actions 작업, 에이전트 세션 또는 일반적인 빌드에는 부족합니다. 먼저 Debian이나 Ubuntu 등의 [더 큰 Linux 이미지를 준비하세요](/ko/guide/ownsand/larger-linux-image). 그런 다음 템플릿을 사용해 도구를 추가하세요.

## 작업 유형별 요구 사항

모든 러너에는 인터넷 액세스가 필요합니다. SandRun은 모든 샌드박스를 생성할 때 아웃바운드 네트워크 액세스를 허용합니다.

| 작업                | 이미지에 포함되어야 하는 항목                                                                                                                             | 없을 경우 SandRun이 설치하는 항목                |
| ------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------ |
| GitHub Actions 작업 | `/bin/sh`, `curl` 또는 `wget`, gzip을 지원하는 `tar`, `sha256sum` 또는 `shasum`. Linux의 경우 GitHub Actions 러너가 지원하는 배포판과 해당 패키지 관리자. | `/opt/actions-runner`에 GitHub Actions 러너 설치 |
| Claude Code         | `/bin/sh`, `git` 2.24 이상, `curl`, `bash`                                                                                                                | Claude Code 2.1.224 이상                         |
| Cursor              | `/bin/sh`, `curl`, `bash`                                                                                                                                 | Cursor CLI(`agent`)                              |
| Devin               | `/bin/sh`, `git`, `curl`, `bash`                                                                                                                          | Devin CLI(`devin`)                               |
| 개발 세션           | `/bin/sh`, `tar`, `xargs` 및 프로젝트에 필요한 도구                                                                                                       | 없음                                             |

- 이미지의 `/opt/actions-runner`에 GitHub Actions 러너가 이미 있으면 SandRun은 해당 러너를 사용합니다. `PATH` 또는 `~/.local/bin`에 있는 `claude`, `agent`, `devin`도 마찬가지입니다. SandRun은 `claude` 버전이 2.1.224보다 낮은 경우에만 다시 설치합니다.
- SandRun은 러너가 시작될 때마다 이러한 프로그램을 설치합니다. 이미지에 프로그램이 포함되어 있으면 러너가 더 빠르게 시작되고 다운로드에 의존하지 않아도 됩니다.
- 에이전트에 `curl`과 `bash`가 필요한 경우는 SandRun이 에이전트 프로그램을 설치해야 할 때뿐입니다. 각 공급업체의 설치 프로그램은 `tar`, `mktemp`, `sha256sum` 등의 일반적인 명령어도 사용합니다.
- Cursor를 시작하는 데는 `git`이 필요하지 않지만, 에이전트가 저장소를 복제하려면 `git`이 필요합니다.
- GitHub에서 GitHub Actions용으로 지원하는 Linux 배포판으로는 Debian 10, Ubuntu 20.04, Fedora 29, Red Hat Enterprise Linux 8 및 각 배포판의 이후 버전 등이 있습니다. Alpine Linux는 지원 목록에 없습니다.

## 러너의 특성

- Linux 및 macOS 게스트에서 명령어, 작업, 세션은 `root`로 실행됩니다. Homebrew와 같은 일부 도구는 `root`로 실행할 수 없습니다. 스크립트에서 이러한 도구를 실행할 때는 다른 사용자를 사용하세요.
- Linux 게스트에는 `systemd`와 같은 서비스 관리자가 없습니다. 서비스를 설치해도 자동으로 시작되지 않습니다. 작업이나 세션에서 직접 시작하세요.
- SandRun은 Docker를 설치하거나 시작하지 않습니다. GitHub Actions의 컨테이너 작업, 서비스 컨테이너, Docker 작업에는 Docker가 필요하므로 사용 중인 이미지에서 테스트하지 않았다면 사용하지 마세요.
- 이미지의 아키텍처가 기기의 아키텍처와 일치해야 합니다. `amd64` 템플릿은 `arm64` 기기에서 실행되지 않습니다.

## 템플릿 만들기

[OwnSand CLI](/ko/guide/ownsand) 또는 OwnSand 콘솔과 OwnSand API 키가 필요합니다. 아래 명령어는 Debian 또는 Ubuntu 기본 이미지를 사용합니다.

1. 샌드박스를 만드세요. 러너 프로필에서는 템플릿의 디스크보다 작은 디스크를 사용할 수 없으므로, 작업에 충분한 최소 크기의 디스크를 사용하세요.

   ```sh
   ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. 도구를 설치하세요. 이 예시에서는 에이전트와 C 또는 C++ 빌드에 필요한 도구를 추가합니다.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. 선택 사항: 러너가 더 빠르게 시작되도록 에이전트 프로그램을 설치하세요. 이 예시에서는 Claude Code를 설치합니다.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- bash -c 'curl -fsSL https://claude.ai/install.sh | bash'
   ```

4. 스냅샷을 저장하고 ID를 복사하세요. 상태가 `SNAPSHOT_STATE_READY`가 될 때까지 두 번째 명령어를 반복해서 실행하세요.

   ```sh
   ownsand snapshot create <sandbox-id>
   ownsand snapshot get <snapshot-id>
   ```

5. 이 작업에 사용할 기기가 두 대 이상이면 스냅샷을 내보내세요. 내보내지 않으면 스냅샷이 있는 기기에서만 해당 스냅샷으로 러너를 시작할 수 있습니다.

   ```sh
   ownsand snapshot export <snapshot-id>
   ```

   OwnSand는 내보낸 스냅샷의 저장 공간에 요금을 부과합니다. 내보낸 스냅샷은 운영 체제와 아키텍처가 동일한 기기에서 사용할 수 있습니다.

6. 템플릿을 만들고 출력에서 ID를 복사하세요.

   ```sh
   ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

7. 샌드박스를 삭제하세요.

   ```sh
   ownsand sandbox delete <sandbox-id>
   ```

8. SandRun 콘솔에서 러너 프로필을 만들거나 수정하세요. **소스**에서 **OwnSand 템플릿**을 선택하고 **템플릿 ID**를 입력하세요.

연결이 활성화되어 있으면 SandRun은 프로필을 저장할 때 템플릿을 확인합니다. 템플릿이 존재하지 않거나 게스트 시스템이 다르면 해당 템플릿을 거부합니다.

**경고:** 템플릿을 사용하는 모든 작업과 세션에서 템플릿의 모든 내용에 액세스할 수 있습니다. 템플릿에 장기 자격 증명을 저장하지 마세요. 도구에 자격 증명이 필요하면 액세스 권한이 가능한 한 최소화된 자격 증명을 사용하세요.

## macOS 템플릿

- 먼저 Mac에서 macOS 기본 이미지를 빌드하세요. 방법은 [OwnSand 가이드](/ko/guide/ownsand)를 참조하세요.
- Mac 한 대에서 동시에 실행할 수 있는 macOS 샌드박스는 최대 두 개입니다. 이는 Apple이 정한 제한이며, SandRun이 만들지 않은 샌드박스도 포함됩니다.
- OwnSand는 동일한 macOS 원본에서 파생된 샌드박스를 한 번에 최대 하나만 실행합니다. 동일한 macOS 샌드박스에서 만든 모든 샌드박스와 템플릿은 원본이 같습니다. 따라서 macOS 템플릿을 사용하는 프로필은 Mac이 여러 대여도 한 번에 러너 하나만 실행할 수 있습니다.
- 템플릿을 만든 후 원본 샌드박스를 삭제하세요. 원본 샌드박스가 존재하는 동안에는 해당 템플릿에서 러너를 시작할 수 없습니다.

macOS 러너 두 개를 동시에 실행하려면 기본 이미지를 소스로 사용하거나, 다른 샌드박스에서 두 번째 템플릿을 만들어 두 번째 프로필에서 사용하세요.

## 이미지 업데이트

1. `ownsand sandbox create --template <template-id>`를 실행해 현재 템플릿에서 샌드박스를 만드세요.
2. 도구를 업데이트하고 새 스냅샷을 저장한 다음 새 템플릿을 만드세요.
3. 러너 프로필에서 **템플릿 ID**를 변경하세요.

이미 시작된 러너는 기존 이미지를 계속 사용합니다. 새 러너는 새 이미지를 사용합니다. 기존 이미지를 사용하는 마지막 러너가 종료되면 OwnSand에서 기존 템플릿과 해당 스냅샷을 삭제하세요.

## 이미지 테스트

SandRun은 시작에 실패한 러너를 삭제하므로 해당 러너를 살펴볼 수 없습니다. 대신 OwnSand에서 이미지를 테스트하세요. 템플릿에서 프로필과 동일한 리소스로 샌드박스를 만들고 작업에 필요한 명령어를 실행하세요.

```sh
ownsand sandbox exec <sandbox-id> -- sh -c 'command -v curl bash git tar sha256sum && uname -m && curl -fsSI https://github.com | head -n 1'
```

이 명령어는 각 도구의 경로, 아키텍처, GitHub의 HTTP 상태를 출력합니다. 경로가 표시되지 않는 도구는 설치해야 합니다.
