# 빠른 시작

이 가이드에서는 Linux 기기 한 대를 추가하고, 기기에 샌드박스를 만든 다음 명령을 실행합니다. 다른 운영 체제를 사용하는 경우 여기서 1단계와 2단계를 완료한 다음 [macOS 기기](/ko/guide/ownsand/macos-devices) 또는 [Windows 기기](/ko/guide/ownsand/windows-devices) 페이지를 참고하세요.

## 시작하기 전에

다음 항목이 필요합니다.

- `amd64` 또는 `arm64` 프로세서, `systemd`, 루트 권한, 하드웨어 가상화 기능을 갖춘 Linux 컴퓨터. 클라우드 가상 머신은 중첩 가상화를 지원하는 경우에만 사용할 수 있습니다.
- 기본 이미지를 빌드하기 위한 Git, Docker, Go 1.26.1 이상. 다른 컴퓨터에서 이미지를 빌드한 후 복사해도 됩니다. Delino가 제공하는 [이미지를 다운로드](/ko/guide/ownsand/base-images#download-the-linux-image)하는 경우에는 이 도구들이 필요하지 않습니다.
- Delino 계정. 로그인할 때 만들 수 있습니다.

기기에서 KVM에 접근할 수 있는지 확인하세요.

```sh
test -r /dev/kvm && test -w /dev/kvm && echo "KVM is available"
```

이 명령은 루트 권한으로 실행하세요. 아무것도 출력되지 않으면 기기의 펌웨어나 하이퍼바이저 설정에서 가상화를 활성화하세요.

## 1. 조직 선택 {#create-an-organization}

1. [Delino Console](https://console.delino.io)에 로그인하세요. 개인 조직이 자동으로 생성됩니다.
2. 팀에서 사용하려면 **조직 만들기**를 선택하고 이름과 URL을 입력하세요. 조직을 만든 사람이 소유자가 됩니다.
3. 조직에서 **OwnSand**를 여세요.
4. **설정**을 열고 **조직 ID**를 복사하세요. 나중에 필요합니다.

## 2. 결제 계정 연결하기 {#link-billing}

새 조직은 결제 계정을 연결할 때까지 사용이 차단됩니다. 차단된 동안에는 기기를 추가하거나 샌드박스를 만들 수 없습니다.

1. 활성 구독과 크레딧이 있는 [결제 계정](/ko/guide/accounts-billing)을 준비하세요.
2. Delino Accounts의 결제 계정에서 **조직**을 여세요. 조직 슬러그를 입력하고 **서비스 연결**을 선택하세요.

콘솔 상단의 차단 메시지가 사라집니다.

## 3. 기기 에이전트 설치하기 {#install-the-agent}

Linux 기기에서 다음 단계를 진행하세요. 콘솔의 **기기** 페이지에서 **기기 추가**를 선택해도 다운로드 링크와 에이전트를 설치하고 등록하는 명령을 확인할 수 있습니다.

1. `ip`와 `nft`를 설치하세요. 대부분의 배포판에서는 각각 `iproute2`(또는 `iproute`)와 `nftables` 패키지에 포함되어 있습니다.
2. [Firecracker](https://github.com/firecracker-microvm/firecracker/releases/tag/v1.17.0) `v1.17.0`을 설치하세요. `arm64` 기기에서는 `x86_64`를 `aarch64`로 바꾸세요.

   ```sh
   curl -fLO https://github.com/firecracker-microvm/firecracker/releases/download/v1.17.0/firecracker-v1.17.0-x86_64.tgz
   tar -xzf firecracker-v1.17.0-x86_64.tgz
   sudo install -m 0755 release-v1.17.0-x86_64/firecracker-v1.17.0-x86_64 /usr/local/bin/firecracker
   ```

3. 최신 [기기 에이전트 릴리스](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)에서 `ownsand-agent-linux-amd64` 또는 `ownsand-agent-linux-arm64`와 `SHA256SUMS`를 다운로드하세요.
4. 파일을 검증한 다음 설치하세요.

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

   첫 번째 명령은 `ownsand-agent-linux-amd64: OK`를 출력합니다.

## 4. 기본 이미지 빌드하기 {#build-the-base-image}

Delino는 Debian, `apt-get`, Git, `curl`이 포함된 서명된 Linux 이미지도 제공합니다. 이 이미지를 사용하려면 이 단계를 건너뛰세요. 5단계에서 이미지 디렉터리를 만들고 파일을 복사하는 두 명령 대신 `sudo ownsand-agent image install`을 실행하세요.

빌드 과정에서 Linux 커널을 다운로드하고 컴파일하므로 사양이 낮은 기기에서는 시간이 오래 걸릴 수 있습니다.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

`arm64` 기기에서는 첫 번째 인수로 `arm64`를 사용하세요. 출력의 마지막 줄은 `wrote`로 시작하며 `vmlinux`, `vmlinux.config`, `rootfs.ext4` 파일 이름이 표시됩니다.

이 작은 이미지에는 셸과 BusyBox의 기본 명령이 있지만 패키지 관리자는 없습니다. 이 가이드를 따라 하기에는 충분합니다. 실제 작업에는 [더 큰 Linux 이미지](/ko/guide/ownsand/larger-linux-image)를 만드세요.

## 5. 기기 등록하기 {#enroll-the-device}

1. 기기에서 터미널을 여세요. SSH를 사용해도 됩니다.
2. 등록을 시작하고 터미널을 열어 두세요.

   ```sh
   sudo ownsand-agent enroll
   ```

3. 10분 이내에 휴대전화나 컴퓨터에서 링크를 여세요. 로그인하고 조직을 선택한 다음 기기 이름을 확인하세요. 터미널에 표시된 코드를 입력하고 기기를 승인하세요. 직접 시작한 요청만 승인하세요. 명령은 `Enrolled device <device-id> in organization <organization-id>`를 출력합니다.
4. 기본 이미지와 서비스를 설치하세요.

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

5. 기기 상태를 확인하세요.

   ```sh
   sudo ownsand-agent status
   ```

   연결 상태는 `connected`이고, `base images`에는 `linux`가 표시되며, 각 검사 결과는 `passed`입니다. 검사에 실패하면 [문제 해결](/ko/guide/ownsand/troubleshooting#device-checks)을 참고하세요.

## 6. 기기 한도 설정하기 {#set-the-limits}

기기 목록에서 새 기기에는 **한도 설정 필요**가 표시되며, 아직 샌드박스를 실행할 수 없습니다.

1. 콘솔에서 **기기**를 열고 해당 기기를 선택하세요.
2. **한도**에 샌드박스 전체가 합쳐서 사용할 수 있는 vCPU 수, 메모리(MiB), 디스크 용량(GiB)을 입력하세요. 기기의 운영 체제가 쓸 리소스는 남겨 두세요.
3. **한도 저장**을 선택하세요.

## 7. 샌드박스에서 명령 실행하기 {#run-a-command}

평소 사용하는 컴퓨터에서 다음 단계를 진행하세요. 명령은 `bash`를 기준으로 합니다.

1. 시스템에 맞는 [Delino CLI](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)를 다운로드하고 `PATH`에 포함된 디렉터리에 `delino`라는 이름으로 저장하세요. 자세한 단계는 [명령줄 도구](/ko/guide/ownsand/cli#install) 페이지를 참고하세요.
2. 콘솔에서 **API 키**를 열고 **API 키 만들기**를 선택한 다음 이름을 입력하고 **키 만들기**를 선택하세요. 키를 복사하세요. 콘솔에는 키가 한 번만 표시됩니다.
3. CLI에 키와 조직 ID를 설정하세요.

   ```bash
   read -rs -p 'API key: ' OWNSAND_API_KEY
   export OWNSAND_API_KEY
   export OWNSAND_ORG=<organization-id>
   ```

4. 샌드박스를 만드세요. 메모리 단위는 MiB이고 디스크 용량 단위는 GiB입니다.

   ```sh
   delino ownsand sandbox create --image linux --vcpu 1 --memory 512 --disk 2 --idle-ttl 30m --max-ttl 2h
   ```

   명령은 샌드박스가 준비될 때까지 기다립니다. 출력에는 `sandbox_id`가 포함된 줄과 `state: SANDBOX_STATE_RUNNING` 줄이 있습니다.

5. 명령을 실행하세요.

   ```sh
   delino ownsand sandbox exec <sandbox-id> -- uname -a
   ```

6. 샌드박스에 파일을 복사하고 다시 읽으세요.

   ```sh
   echo 'hello from my computer' | delino ownsand file write <sandbox-id> /root/hello.txt
   delino ownsand file read <sandbox-id> /root/hello.txt
   ```

7. 샌드박스를 삭제하세요.

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

   상태는 `SANDBOX_STATE_DELETED`입니다.

## 다음 단계

- [더 큰 Linux 이미지](/ko/guide/ownsand/larger-linux-image): 패키지 관리자와 필요한 도구가 포함된 샌드박스.
- [샌드박스](/ko/guide/ownsand/sandboxes): 모든 생성 옵션과 시간 제한.
- [조직 및 접근 권한](/ko/guide/ownsand/organizations): 팀 멤버 초대.
