# 애플리케이션 배포하기

사용자는 `byoa`에 대해 알 필요가 없습니다. 실행 파일을 Tauri 사이드카로 애플리케이션에 포함하고, 라이선스 파일을 추가한 다음, 사용자가 에이전트를 설치할 방법을 결정하세요.

## 플랫폼별 파일 {#files}

[`byoa@0.1.0` 릴리스](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0)에서 파일을 다운로드하세요. Tauri에는 빌드하는 Rust 타깃마다 실행 파일이 하나씩 필요합니다. 파일 이름은 사이드카 이름, 하이픈, 타깃 순으로 구성합니다.

| 릴리스 파일              | Rust 타깃                   | `src-tauri/binaries/` 내 파일 이름        |
| ------------------------ | --------------------------- | ----------------------------------------- |
| `byoa-darwin-arm64`      | `aarch64-apple-darwin`      | `my-app-byoa-aarch64-apple-darwin`        |
| `byoa-darwin-amd64`      | `x86_64-apple-darwin`       | `my-app-byoa-x86_64-apple-darwin`         |
| `byoa-linux-amd64`       | `x86_64-unknown-linux-gnu`  | `my-app-byoa-x86_64-unknown-linux-gnu`    |
| `byoa-linux-arm64`       | `aarch64-unknown-linux-gnu` | `my-app-byoa-aarch64-unknown-linux-gnu`   |
| `byoa-windows-amd64.exe` | `x86_64-pc-windows-msvc`    | `my-app-byoa-x86_64-pc-windows-msvc.exe`  |
| `byoa-windows-arm64.exe` | `aarch64-pc-windows-msvc`   | `my-app-byoa-aarch64-pc-windows-msvc.exe` |

`byoa` 대신 `my-app-byoa`처럼 애플리케이션 고유의 이름을 사용하세요. Linux 패키지는 사이드카를 `/usr/bin`에 설치하므로, 이름을 `byoa`로 지정하면 별도로 설치된 명령어를 덮어쓸 수 있습니다.

## 빌드 과정에서 파일 다운로드하기

이 스크립트는 한 플랫폼에 맞는 실행 파일을 다운로드하고 검증한 후 올바른 위치에 배치합니다. 라이선스 파일도 함께 다운로드합니다. `scripts/get-byoa.sh`로 저장하세요.

```bash
#!/usr/bin/env bash
set -euo pipefail

version=0.1.0
name=my-app-byoa
target=${1:-$(rustc --print host-tuple)}

case "$target" in
  aarch64-apple-darwin) file=byoa-darwin-arm64 ;;
  x86_64-apple-darwin) file=byoa-darwin-amd64 ;;
  x86_64-unknown-linux-gnu) file=byoa-linux-amd64 ;;
  aarch64-unknown-linux-gnu) file=byoa-linux-arm64 ;;
  x86_64-pc-windows-msvc) file=byoa-windows-amd64.exe ;;
  aarch64-pc-windows-msvc) file=byoa-windows-arm64.exe ;;
  *) echo "no byoa for $target" >&2; exit 1 ;;
esac
extension=
[[ "$file" == *.exe ]] && extension=.exe

url="https://github.com/delinoio/mono/releases/download/byoa%40$version"
licenses="LICENSE NOTICE GO-LICENSE THIRD-PARTY-LICENSES.txt"
download=$(mktemp -d)
trap 'rm -rf "$download"' EXIT
for name_in_release in "$file" SHA256SUMS $licenses; do
  curl -fsSL -o "$download/$name_in_release" "$url/$name_in_release"
done
if command -v sha256sum >/dev/null; then
  (cd "$download" && sha256sum --check --ignore-missing SHA256SUMS)
else
  (cd "$download" && shasum -a 256 --check --ignore-missing SHA256SUMS)
fi

mkdir -p src-tauri/binaries src-tauri/byoa-licenses
install -m 0755 "$download/$file" "src-tauri/binaries/$name-$target$extension"
for license in $licenses; do
  install -m 0644 "$download/$license" "src-tauri/byoa-licenses/$license"
done
```

`tauri dev`와 `tauri build`를 실행하기 전에 스크립트를 실행하세요.

```sh
bash scripts/get-byoa.sh
bash scripts/get-byoa.sh x86_64-apple-darwin
```

첫 번째 명령어는 현재 컴퓨터의 타깃을 사용합니다. `.gitignore`에 `src-tauri/binaries`와 `src-tauri/byoa-licenses`를 추가하세요.

### macOS 유니버설 애플리케이션

`universal-apple-darwin` 타깃의 경우 Tauri에는 아키텍처별 파일 두 개와 두 아키텍처를 모두 포함하는 파일 한 개, 총 세 개의 파일이 필요합니다. 스크립트로 두 파일을 다운로드한 다음 하나로 합치세요.

```sh
cd src-tauri/binaries
lipo -create -output my-app-byoa-universal-apple-darwin \
  my-app-byoa-aarch64-apple-darwin my-app-byoa-x86_64-apple-darwin
```

## 번들 구성하기 {#configure-the-bundle}

`src-tauri/tauri.conf.json`의 `bundle` 객체에 실행 파일과 라이선스를 추가하세요.

```json
{
  "bundle": {
    "externalBin": ["binaries/my-app-byoa"],
    "resources": { "byoa-licenses/": "licenses/byoa/" }
  }
}
```

라이선스 파일은 필수입니다. `byoa`를 포함하는 애플리케이션에는 `LICENSE`, `NOTICE`, `GO-LICENSE`, `THIRD-PARTY-LICENSES.txt`도 반드시 포함해야 합니다.

타깃에 맞는 실행 파일이 없으면 `tauri build`와 `cargo build`가 실패합니다.

## 런타임에 실행 파일 찾기

Tauri는 사이드카를 애플리케이션 실행 파일과 같은 디렉터리에 배치하고 파일 이름에서 타깃을 제거합니다. 이는 `tauri dev`와 번들 모두에 적용됩니다.

| 위치               | 사이드카 경로                           |
| ------------------ | --------------------------------------- |
| `tauri dev`        | `src-tauri/target/debug/my-app-byoa`    |
| macOS 애플리케이션 | `My App.app/Contents/MacOS/my-app-byoa` |
| Linux 패키지       | `/usr/bin/my-app-byoa`                  |
| Windows            | 설치 디렉터리의 `my-app-byoa.exe`       |

[Tauri 예제](/ko/guide/byoa/tauri#set-the-policy)와 같이 애플리케이션 실행 파일의 경로를 기준으로 사이드카 경로를 구성하고 `command_path`에 전달하세요.

`tauri-runtime-cef` 런타임을 사용하는 경우 Debian 또는 RPM 패키지는 애플리케이션 실행 파일을 `/usr/share/<product-name>`에 배치하지만 사이드카는 `/usr/bin`에 배치합니다. 따라서 이 경우 Linux에서는 `/usr/bin`에서도 사이드카를 찾도록 하세요.

각 번들을 새로 설치한 운영 체제 환경에 설치하고 에이전트 목록이 표시되는지 확인하세요. 경로가 잘못된 경우 애플리케이션에 **BYOA is not installed**라는 메시지가 표시됩니다.

## 애플리케이션 서명하기

- 릴리스의 macOS 실행 파일은 Delino에서 서명과 공증을 완료했습니다. 평소와 같이 애플리케이션 전체에 서명하고 공증을 받으세요.
- Windows 실행 파일에는 서명이 없습니다. 애플리케이션과 함께 서명하세요.

## 사용자에게 에이전트 제공하기

BYOA에는 에이전트가 포함되어 있지 않으며, 에이전트를 설치하지도 않습니다. 다음 방법 중 하나를 선택할 수 있습니다.

- **사용자가 에이전트를 설치합니다.** React 컴포넌트 `AgentSetup`은 공식 설치 명령어와 함께 복사 버튼 및 **Check again** 버튼을 표시합니다. 별도의 코드를 작성할 필요가 없습니다.
- **애플리케이션이 에이전트를 설치합니다.** 애플리케이션의 설정 화면에서 공급업체의 공식 설치 프로그램을 실행하세요. 그런 다음 에이전트 목록을 다시 요청하세요.
- **경로를 이미 알고 있습니다.** 정책의 `agent_path`에 절대 경로를 지정하세요. 그러면 BYOA는 해당 에이전트의 다른 설치본을 사용하지 않습니다.

항상 공급업체의 프로그램을 수정하지 않은 상태로 사용하고, 먼저 [공급업체 약관](/ko/guide/byoa/agents#vendor-terms)을 읽어보세요.

## byoa 업데이트하기

1. 다운로드 스크립트의 버전과 `Cargo.toml`의 `tag`를 새 릴리스에 맞게 변경하세요.
2. npm 패키지 세 개를 함께 업데이트하세요. 세 패키지의 버전은 항상 동일합니다.
3. 애플리케이션을 빌드한 다음 에이전트 목록, 로그인, 권한 요청이 포함된 실행, 실행 취소를 테스트하세요.

명령어, 플러그인, npm 패키지의 버전은 서로 다를 수 있습니다. 프로토콜의 메이저 버전이 같으면 함께 작동합니다. 메이저 버전이 다르면 애플리케이션에 **BYOA needs an update**라는 메시지가 표시됩니다.

## 다음 단계

- [보안 및 데이터](/ko/guide/byoa/security)에서 릴리스 체크리스트를 확인할 수 있습니다.
- [문제 해결](/ko/guide/byoa/troubleshooting)에서 사용자에게 표시될 수 있는 오류 목록을 확인할 수 있습니다.
