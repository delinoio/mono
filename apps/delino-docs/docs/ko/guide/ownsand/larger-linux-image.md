# 더 큰 Linux 이미지

작은 Linux 기본 이미지에는 패키지 관리자와 공유 라이브러리가 없습니다. 이 페이지에서는 Linux 배포판을 기반으로 원하는 패키지가 포함된 루트 파일 시스템을 만들고 기기에 설치하는 방법을 설명합니다. [SandRun](/ko/guide/sandrun)에는 이런 이미지가 필요합니다.

`rootfs.ext4` 파일만 만들면 됩니다. 커널은 기기에 이미 있는 `vmlinux`를 그대로 사용합니다.

## 이미지 요구 사항

- 파티션 테이블 없이 파일 하나에 담긴 ext4 파일 시스템 하나.
- `/sbin/init`으로 설정된 OwnSand 게스트 도우미. OwnSand는 이 도우미를 사용하여 명령을 실행하고 파일을 복사합니다. 정적으로 링크된 Linux 실행 파일이므로 모든 배포판에서 작동합니다.
- 기기와 동일한 아키텍처: `amd64` 또는 `arm64`.
- 심볼릭 링크가 아닌 일반 파일 형태의 `/etc/resolv.conf`. 게스트 도우미가 시작할 때마다 이 파일에 네임 서버를 기록합니다.
- `/etc/hosts`의 `localhost` 항목.

이 페이지의 예제는 위 요구 사항을 모두 충족하며, 사용 중인 컴퓨터의 루트 권한도 필요하지 않습니다.

## 시작하기 전에

Git, Docker, Go 1.26.1 이상이 필요합니다. 기기에 아직 Linux 이미지가 없다면 먼저 [이미지를 다운로드하거나 빌드](/ko/guide/ownsand/base-images#linux-image)하세요. 그 이미지의 `vmlinux`가 필요합니다.

예제 명령에서는 `amd64`를 사용합니다. `arm64` 기기에서는 각 명령의 `amd64`를 `arm64`로 바꾸세요.

## 1. 게스트 도우미 빌드 {#build-the-guest-helper}

기기에서 실행 중인 에이전트 버전의 소스 코드를 사용하세요. `ownsand-agent version`을 실행하면 버전이 표시됩니다.

```sh
git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
mkdir ownsand-rootfs
cd ownsand-source
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ../ownsand-rootfs/ownsand-guest ./cmds/ownsand-guest
cp cmds/ownsand-guest/LICENSE ../ownsand-rootfs/LICENSE
cd ../ownsand-rootfs
```

`CGO_ENABLED=0`을 설정하면 정적으로 링크된 실행 파일이 만들어집니다. 게스트 도우미에는 Functional Source License가 적용되며, 라이선스 파일을 이미지에 반드시 포함해야 합니다.

## 2. Dockerfile 작성 {#write-the-dockerfile}

다음 내용을 `ownsand-rootfs` 디렉터리에 `Dockerfile`이라는 이름으로 저장하세요. 작업에 맞게 패키지 목록을 변경하세요.

```dockerfile
FROM debian:trixie AS rootfs
RUN apt-get update \
  && apt-get install -y --no-install-recommends \
    bash build-essential ca-certificates curl git jq openssh-client \
    python3 tar unzip wget xz-utils zstd \
  && rm -rf /var/lib/apt/lists/*
COPY ownsand-guest /usr/sbin/ownsand-guest
COPY LICENSE /usr/share/licenses/ownsand-guest/LICENSE
RUN ln -sf ownsand-guest /usr/sbin/init && mkdir -p /var/lib/ownsand-guest

FROM debian:trixie AS image
ARG IMAGE_SIZE=4G
RUN apt-get update && apt-get install -y --no-install-recommends e2fsprogs
COPY --from=rootfs / /rootfs
RUN printf '127.0.0.1 localhost sandbox\n::1 localhost\n' > /rootfs/etc/hosts \
  && rm -f /rootfs/etc/resolv.conf && : > /rootfs/etc/resolv.conf \
  && truncate -s "$IMAGE_SIZE" /rootfs.ext4 \
  && mkfs.ext4 -q -F -L ownsand-root -d /rootfs /rootfs.ext4

FROM scratch
COPY --from=image /rootfs.ext4 /
```

첫 번째 단계에서는 이미지에 들어갈 내용을 준비합니다. 두 번째 단계에서는 이 내용을 ext4 파일 시스템에 넣습니다. 마지막 단계에는 결과물만 포함됩니다.

다른 배포판을 사용하려면 첫 번째 단계를 변경하세요. Debian, Ubuntu, Fedora에서는 `/sbin`이 `/usr/sbin`을 가리키는 링크이므로 `/usr/sbin/init`은 `/sbin/init`과 같습니다. `/sbin`이 별도 디렉터리인 배포판에서는 대신 `/sbin/init` 링크를 만드세요.

## 3. 이미지 빌드 {#build-the-image}

```sh
docker build --platform linux/amd64 --output type=local,dest=out .
```

결과물은 `out/rootfs.ext4`입니다. `mkfs.ext4`에서 `Could not allocate block` 오류가 발생하면 내용을 모두 담을 공간이 부족한 것입니다. 크기를 더 크게 설정하세요.

```sh
docker build --platform linux/amd64 --build-arg IMAGE_SIZE=8G --output type=local,dest=out .
```

`IMAGE_SIZE`는 이 이미지로 만드는 샌드박스의 최소 디스크 크기이기도 하므로 작게 유지하세요. 각 샌드박스의 파일 시스템은 요청한 디스크 크기까지 확장됩니다.

## 4. 기기에 이미지 설치 {#install-the-image}

`out/rootfs.ext4`를 기기에 복사하고 설치하세요. macOS와 Windows의 경로는 [기본 이미지](/ko/guide/ownsand/base-images#linux-image)에서 확인할 수 있습니다.

Linux 기기에서는 다음 명령을 실행하세요.

```sh
sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
sudo install -m 0600 rootfs.ext4 /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

에이전트를 다시 시작할 필요는 없습니다. 새 샌드박스는 새 이미지를 사용합니다.

## 5. 이미지 테스트 {#test-the-image}

디스크 크기가 이미지 크기 이상인 샌드박스를 만드세요. `--disk` 값의 단위는 GiB입니다.

```sh
delino ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 2h
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'head -2 /etc/os-release; df -h /; git --version'
```

출력에는 배포판 이름, 약 10 GiB 크기의 루트 파일 시스템, Git 버전이 표시됩니다. 네트워크와 패키지 관리자를 확인하려면 다음 명령을 실행하세요.

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y --no-install-recommends file'
```

샌드박스가 `failed` 상태로 종료되면 [문제 해결](/ko/guide/ownsand/troubleshooting#create-failed)을 참고하세요.

## 직접 설치한 시스템과의 차이점

- `systemd`가 실행되지 않습니다. `systemctl`과 같은 명령은 실패하며, 패키지가 자체 서비스를 시작하지 않습니다. 서비스는 해당 실행 명령으로 직접 시작하세요.
- `HOME`은 `/root`입니다. 에이전트 버전 0.4.3 이하의 게스트 도우미는 `/`로 설정합니다. 이런 도우미를 사용할 때 프로그램에 루트 사용자의 홈 디렉터리가 필요하면 `--env HOME=/root`를 사용하세요.
- 명령은 `root` 사용자로 실행됩니다. 다른 사용자로 프로그램을 실행하려면 Dockerfile에서 사용자를 만들고 `runuser`와 같은 명령을 사용하세요.
- 커널은 변경되지 않으며 로드 가능한 모듈이 없습니다. Docker, FUSE 파일 시스템, 커널 모듈이 필요한 VPN 프로그램은 작동하지 않습니다.
- `/tmp`는 메모리에 있으며 최대 용량은 샌드박스 메모리의 절반입니다. 대용량 임시 파일을 사용하려면 `TMPDIR`을 `/var/tmp`와 같이 디스크에 있는 디렉터리로 설정하세요.

## 나중에 도구 추가하기

도구를 추가하는 방법은 두 가지입니다.

- **Dockerfile 변경:** Dockerfile을 변경하고 새 이미지를 설치합니다. 모든 샌드박스에 필요한 도구에 이 방법을 사용하세요. 같은 빌드를 다시 실행할 수도 있습니다.
- **템플릿 만들기:** 샌드박스를 만들고 `delino ownsand sandbox exec`로 도구를 설치한 다음 스냅샷을 찍어 [템플릿](/ko/guide/ownsand/snapshots-and-templates)을 만드세요. 이 방법에는 기기 접근 권한이 필요하지 않습니다.

## 다음 단계

- [스냅샷과 템플릿](/ko/guide/ownsand/snapshots-and-templates): 도구가 미리 설치된 상태로 샌드박스를 시작합니다.
- [SandRun](/ko/guide/sandrun): GitHub Actions 작업과 개발 세션에 이미지 또는 템플릿을 사용합니다.
