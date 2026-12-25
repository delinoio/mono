# OwnSand

OwnSand는 팀이 소유한 기기를 비공개 샌드박스 클라우드로 바꿉니다. 사람과 프로그램이 그 기기에서 격리된 샌드박스를 만들고, 사용하고, 삭제합니다.

## OwnSand의 동작 방식

- **기기**는 OwnSand 기기 에이전트를 실행하는 머신입니다. 하나의 조직에 속합니다.
- **샌드박스**는 한 기기에서 실행되는 가상 머신입니다. 종료될 때까지 그 기기에 머무릅니다.
- 각 샌드박스에는 유휴 시간 제한과 최대 7일의 최대 수명이 있습니다. 둘 중 하나에 도달하면 OwnSand가 샌드박스를 삭제합니다.
- **스냅샷**은 샌드박스의 상태를 저장합니다. **템플릿**은 스냅샷에 이름을 붙여 그 스냅샷으로 샌드박스를 만들 수 있게 합니다.

## 지원하는 기기

| 기기    | 샌드박스       | 요구 사항                                                              |
| ------- | -------------- | ---------------------------------------------------------------------- |
| Linux   | Linux          | `/dev/kvm`에 접근할 수 있는 `amd64` 또는 `arm64`                       |
| macOS   | Linux, macOS   | Apple 실리콘                                                           |
| Windows | Linux, Windows | Hyper-V를 켠 Windows Server 또는 Windows 11 Pro, Enterprise, Education |

- 샌드박스의 프로세서 아키텍처는 기기와 같습니다.
- Mac 한 대에서는 macOS 샌드박스를 동시에 최대 두 개 실행합니다.
- 이 버전에서 Windows 샌드박스는 네트워크에 접근할 수 없습니다.

## 조직 설정

1. [OwnSand 콘솔](https://ownsand.delino.io)에 로그인하고 조직을 만듭니다.
2. 활성 구독과 크레딧이 있는 [결제 계정](/ko/guide/accounts-billing)을 준비합니다.
3. 콘솔에서 **설정**을 열고 **결제 및 사용량**을 엽니다. 결제 계정을 연결합니다. 조직 소유자만 연결할 수 있습니다.

## Linux 기기 추가

1. [Firecracker](https://github.com/firecracker-microvm/firecracker/releases) `v1.17.0`을 설치하고, `firecracker`, `ip`, `nft`가 시스템 `PATH`에 있는지 확인합니다.
2. 아키텍처에 맞는 [기기 에이전트](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)를 다운로드해 설치합니다.

   ```sh
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

3. Linux 기본 이미지를 빌드합니다. 빌드에는 Git, Go, Docker가 필요합니다. `arm64` 기기라면 빌드 명령에 `arm64`를 사용하세요.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
   ```

4. 콘솔에서 **등록 토큰**을 열고 **토큰 만들기**를 선택합니다. 토큰 하나로 기기 하나를 추가하며, 토큰은 24시간 안에 만료됩니다.
5. 기기를 등록합니다. 명령이 입력을 기다리면 토큰을 붙여넣고 Enter를 누릅니다.

   ```sh
   sudo ownsand-agent enroll
   ```

6. 기본 이미지를 설치하고 서비스를 시작합니다.

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

7. 콘솔에서 **기기**를 열고 기기를 선택한 다음 한도를 설정합니다. 관리자가 한도를 설정하기 전에는 새 기기에서 샌드박스가 실행되지 않습니다.

기기를 확인하려면 `sudo ownsand-agent status`를 실행하세요.

3단계에서 만든 Linux 기본 이미지에는 셸과 BusyBox의 기본 명령만 들어 있습니다. Bash, 패키지 관리자, 공유 라이브러리는 없습니다. 다른 소프트웨어를 실행하려면 `rootfs.ext4`를 `ownsand-guest` 도우미가 `/sbin/init`으로 들어 있는 Linux 배포판의 ext4 이미지로 바꾸세요. Delino는 이러한 이미지를 제공하지 않습니다.

macOS와 Windows에서는 기기에서 `ownsand-agent image build`로 macOS 또는 Windows 기본 이미지도 빌드합니다. 이러한 운영 체제의 라이선스 조건은 조직이 책임집니다.

## 샌드박스 만들기

샌드박스는 콘솔에서 만들 수 있습니다. [OwnSand CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)를 사용하려면 먼저 콘솔의 **API 키**에서 키를 만드세요. 그런 다음 CLI에 키를 전달합니다.

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
```

샌드박스를 만듭니다. 메모리 단위는 MiB, 디스크 단위는 GiB입니다.

```sh
ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 8h
```

출력에 나온 샌드박스 ID로 파일을 복사하고, 명령을 실행하고, 샌드박스를 삭제합니다.

```sh
ownsand file write <sandbox-id> /tmp/notes.txt --from notes.txt
ownsand sandbox exec <sandbox-id> -- cat /tmp/notes.txt
ownsand sandbox delete <sandbox-id>
```

샌드박스는 기본적으로 인터넷에 연결할 수 있지만, 기기나 기기의 로컬 네트워크에는 연결할 수 없습니다. 네트워크 접근을 모두 막으려면 `--network none`을 추가하세요.

## 다음 단계

- [계정 및 결제](/ko/guide/accounts-billing)에서 OwnSand 가격을 확인하세요.
- [SandRun](/ko/guide/sandrun)으로 같은 기기에서 CI 작업과 코딩 에이전트를 실행하세요.
