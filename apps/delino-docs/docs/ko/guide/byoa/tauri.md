# Tauri 통합

Rust 플러그인 `tauri-plugin-byoa`는 창에서 사용할 `byoa` 명령을 실행하고 명령과 웹 콘텐츠 간에 메시지를 전달합니다. 정책은 애플리케이션의 Rust 코드에서 설정합니다. 웹 콘텐츠에서는 정책을 변경할 수 없습니다.

첫 애플리케이션을 만드는 전체 과정은 [빠른 시작](/ko/guide/byoa/quickstart)을 참고하세요.

## 버전

| 패키지                           | 버전                   |
| -------------------------------- | ---------------------- |
| `tauri`                          | 정확히 `3.0.0-alpha.7` |
| `tauri-build`                    | `3.0.0-alpha.5`        |
| `tauri-runtime-wry`(시스템 웹뷰) | `3.0.0-alpha.7`        |
| `tauri-runtime-cef`(Chromium)    | `3.0.0-alpha.8`        |
| `@tauri-apps/api`                | 정확히 `3.0.0-alpha.4` |
| `@tauri-apps/cli`                | `3.0.0-alpha.7`        |
| Rust                             | 1.95 이상              |

이 플러그인은 Tauri 2를 지원하지 않습니다. Tauri 3의 알파 버전에서는 인터페이스가 변경될 수 있으므로 지정된 버전을 정확히 사용해야 합니다. Tauri를 업데이트하기 전에 새 버전을 지원하는 BYOA 릴리스가 있는지 확인하세요.

## 의존성 추가

이 크레이트는 crates.io에 등록되어 있지 않습니다. `src-tauri/Cargo.toml`에서 릴리스 태그를 지정한 Git 의존성을 사용하세요.

```toml
[dependencies]
tauri = "=3.0.0-alpha.7"

[target.'cfg(not(any(target_os = "android", target_os = "ios")))'.dependencies]
tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.2.6" }
```

- 첫 빌드에서는 `delinoio/mono` 저장소 전체를 다운로드하지만, Cargo는 플러그인과 해당 의존성만 컴파일합니다.
- `Cargo.lock`에는 정확한 커밋이 기록됩니다. 이 파일을 커밋하세요.
- 태그 대신 커밋을 사용하려면 `tag`를 `rev = "768da4eb3ddd978bdd4bb7fbdc9cc5e330fa6ddd"`로 바꾸세요. 이 커밋은 `byoa@0.2.6`에 해당합니다.
- 크레이트 버전은 `0.0.0`입니다. 사용 중인 릴리스는 태그로 확인할 수 있습니다.

웹 콘텐츠에 사용할 npm 패키지를 설치하세요.

```sh
npm install --save-exact @tauri-apps/api@3.0.0-alpha.4
npm install @delino/byoa-tauri @delino/byoa-react
```

## 정책 설정 {#set-the-policy}

`tauri_plugin_byoa::init`은 `Policy`를 반환하는 함수를 인수로 받습니다. 플러그인은 새 연결이 생성될 때마다 이 함수를 호출하므로 애플리케이션의 현재 상태를 사용할 수 있습니다.

| 메서드                           | 효과                                                                                                                                 | 설정하지 않은 경우                                                   |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------- |
| `allow_directory(path)`          | 이 디렉터리와 하위 디렉터리에서 실행을 허용합니다. 경로는 절대 경로여야 하며 디렉터리가 존재해야 합니다. 여러 번 호출할 수 있습니다. | 실행을 시작할 수 없습니다. 에이전트 목록 확인과 로그인은 가능합니다. |
| `allow_auto_approve()`           | 에이전트가 사용자에게 묻지 않고 작업하는 실행을 허용합니다.                                                                          | 해당 실행이 `AUTO_APPROVE_NOT_ALLOWED` 오류로 실패합니다.            |
| `allow_codex_persistent_rules()` | 사용자가 모든 Codex 세션과 프로젝트에서 명령 접두사를 영구 승인할 수 있습니다. 추가 인수가 붙은 명령도 승인 범위에 포함됩니다.       | 임시 Codex 승인 옵션만 제공됩니다.                                   |
| `command_path(path)`             | 지정한 `byoa` 실행 파일을 사용합니다. 경로는 절대 경로여야 합니다. 다른 위치는 검색하지 않습니다.                                    | 플러그인이 [`byoa`를 검색합니다](#search).                           |
| `agent_path(agent, path)`        | 특정 에이전트에 지정한 실행 파일을 사용합니다. `agent`는 `Agent::Codex`, `ClaudeCode`, `Grok`, `Antigravity` 또는 `OpenCode`입니다.  | `byoa`가 [에이전트를 검색합니다](/ko/guide/byoa/agents#search).      |

**경고:** 허용된 디렉터리는 샌드박스가 아닙니다. 실행을 시작할 수 있는 위치만 제한합니다. 에이전트는 사용자가 접근할 수 있는 모든 파일에 접근할 수 있습니다.

모든 Tauri 연결에서 Codex 영구 규칙 정책을 지원하는 `byoa` 릴리스를 함께 배포하세요. 플러그인은 기본적으로 `--deny-codex-persistent-rules`를 전달하고, `allow_codex_persistent_rules()`를 호출하면 `--allow-codex-persistent-rules`를 전달합니다. 이전 실행 파일은 요청을 처리하기 전에 종료됩니다.

### 사용자가 디렉터리를 선택하도록 설정

디렉터리 선택은 Rust 코드에서 처리하세요. 웹 콘텐츠가 애플리케이션의 사용자 정의 명령에 경로를 전달할 수 있다면 어떤 디렉터리든 허용할 수 있게 됩니다.

이 예제에서는 대화 상자 플러그인(`tauri-plugin-dialog = { version = "=3.0.0-alpha.4", default-features = false, features = ["xdg-portal"] }`)을 사용합니다.

```rust
use std::{
    path::PathBuf,
    sync::{Mutex, PoisonError},
};

use tauri::{AppHandle, Manager, State, utils::platform::current_exe};
use tauri_plugin_byoa::Policy;
use tauri_plugin_dialog::DialogExt;

#[cfg(windows)]
const BYOA: &str = "my-app-byoa.exe";
#[cfg(not(windows))]
const BYOA: &str = "my-app-byoa";

/// The directory that the user opened last.
#[derive(Default)]
struct Project(Mutex<Option<PathBuf>>);

#[tauri::command]
async fn open_project(
    app: AppHandle,
    project: State<'_, Project>,
) -> Result<Option<PathBuf>, String> {
    let Some(folder) = app.dialog().file().blocking_pick_folder() else {
        return Ok(None);
    };
    let path = folder.into_path().map_err(|error| error.to_string())?;
    *project.0.lock().unwrap_or_else(PoisonError::into_inner) = Some(path.clone());
    Ok(Some(path))
}

pub fn run() {
    tauri::Builder::default()
        .runtime(tauri_runtime_wry::Wry::default())
        .manage(Project::default())
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_opener::init())
        .plugin(tauri_plugin_byoa::init(|app| {
            let byoa = current_exe()
                .map(|path| path.with_file_name(BYOA))
                .unwrap_or_default();
            let policy = Policy::new().command_path(byoa);
            let project = app.state::<Project>();
            let directory = project.0.lock().unwrap_or_else(PoisonError::into_inner);
            match directory.as_ref() {
                Some(directory) => policy.allow_directory(directory),
                None => policy,
            }
        }))
        .invoke_handler(tauri::generate_handler![open_project])
        .run(tauri::generate_context!())
        .expect("error while running the application");
}
```

새 정책은 이미 열린 연결에 영향을 주지 않습니다. 디렉터리가 변경되면 새 연결을 여세요. React에서는 디렉터리를 프로바이더의 `key`로 사용하세요.

```tsx
import { AgentSetup, ByoaProvider } from "@delino/byoa-react";
import "@delino/byoa-react/styles.css";
import { createTauriTransport } from "@delino/byoa-tauri";
import { invoke } from "@tauri-apps/api/core";
import { openUrl } from "@tauri-apps/plugin-opener";
import { useState } from "react";

const transport = createTauriTransport();
const openPage = (url: string) => void openUrl(url);

export default function App() {
  const [directory, setDirectory] = useState<string | null>(null);

  async function openProject() {
    const selected = await invoke<string | null>("open_project");
    if (selected) setDirectory(selected);
  }

  return (
    <>
      <button type="button" onClick={openProject}>
        Open project
      </button>
      <ByoaProvider key={directory} transport={transport} openUrl={openPage}>
        <AgentSetup />
      </ByoaProvider>
    </>
  );
}
```

그러면 React가 기존 프로바이더를 제거하면서 해당 프로바이더의 실행과 연결이 종료되고, 새 프로바이더가 새 정책으로 연결합니다.

## 권한

웹 콘텐츠에는 `byoa:default` 권한이 필요합니다. `src-tauri/capabilities/`에 있는 기능 정의 파일(예: `desktop.json`)에 이 권한을 추가하세요.

```json
{
  "$schema": "../gen/schemas/desktop-schema.json",
  "identifier": "desktop",
  "description": "Permissions of the main window on desktop",
  "platforms": ["linux", "macOS", "windows"],
  "windows": ["main"],
  "permissions": ["byoa:default", "opener:default"]
}
```

`byoa:default`에는 `byoa:allow-connect`, `byoa:allow-send`, `byoa:allow-close`가 포함됩니다. BYOA에는 세 권한이 모두 필요합니다. `opener:default`는 opener 플러그인으로 로그인 페이지를 열 때 사용합니다.

**경고:** 자체 애플리케이션의 콘텐츠를 로드하는 창에만 `byoa:default`를 부여하세요. 원격 콘텐츠를 로드하는 창은 허용된 디렉터리에서 실행을 시작하고 권한 요청에 직접 응답할 수 있습니다.

애플리케이션에 콘텐츠 보안 정책이 설정되어 있다면 Rust 코드와의 연결을 허용하세요.

```json
{
  "app": {
    "security": {
      "csp": "default-src 'self'; connect-src 'self' ipc: http://ipc.localhost"
    }
  }
}
```

## byoa 검색 {#search}

`command_path`를 설정하지 않으면 플러그인은 다음 순서로 검색하여 처음 찾은 `byoa`를 사용합니다.

1. `PATH`에 절대 경로로 지정된 디렉터리.
2. `~/.local/bin` 및 `~/go/bin`.
3. macOS 및 Linux: `/opt/homebrew/bin`, `/usr/local/bin` 및 `/home/linuxbrew/.linuxbrew/bin`. Windows: `%LOCALAPPDATA%\Microsoft\WinGet\Links`.

릴리스할 때는 [`byoa`를 애플리케이션과 함께 배포](/ko/guide/byoa/distribution)하고 `command_path`를 설정하세요. 그러면 애플리케이션은 항상 테스트를 거친 버전을 사용합니다.

## 연결 수명 주기

- 각 연결에는 자체 `byoa` 프로세스가 있습니다. 연결은 해당 연결을 연 웹뷰에 속하며 다른 웹뷰에서는 사용할 수 없습니다.
- `ByoaProvider`는 연결 하나를 열고 React가 프로바이더를 제거할 때 연결을 닫습니다.
- 웹뷰가 다른 페이지를 로드하거나 해당 창이 닫히거나 애플리케이션이 종료될 때도 연결이 닫힙니다.
- 연결이 닫히면 `byoa`는 실행과 로그인을 취소하고 에이전트를 중지한 다음 종료됩니다. 30초 이내에 종료되지 않으면 플러그인이 강제로 종료합니다. 애플리케이션이 종료된 후에는 `byoa`가 25초 이내에 스스로 종료됩니다.
- `byoa`가 예기치 않게 종료되면 진행 중인 실행이 실패하고 React 컴포넌트에 **BYOA stopped**가 표시됩니다. **Check again**을 선택하면 새 연결이 열립니다. BYOA는 실행을 자동으로 재시도하지 않습니다.

## 로그 {#logs}

플러그인은 `tracing` 크레이트로 로그를 기록합니다. 로그를 보려면 `run` 시작 부분에 구독자를 설정하세요.

```rust
tracing_subscriber::fmt().init();
```

의존성에 `tracing-subscriber = "0.3"`을 추가하세요. 이벤트는 `byoa_command_not_found`, `byoa_start_failed`, `byoa_started`, `byoa_ended`, `byoa_killed`입니다. 플러그인은 `byoa`의 로그도 한 줄씩 기록합니다. 로그에는 프롬프트, 응답, 명령, 경로 또는 자격 증명이 절대 포함되지 않습니다.

## React 없이 플러그인 사용

`createTauriTransport()`는 `@delino/byoa-protocol` 패키지의 `Transport`를 반환합니다. 자체 클라이언트에서 사용할 수 있습니다. [프로토콜 및 전송 계층](/ko/guide/byoa/protocol)을 참고하세요.

## 다음 단계

- [애플리케이션 배포하기](/ko/guide/byoa/distribution)에서는 설치 프로그램에 `byoa`를 추가하는 방법을 설명합니다.
- [React 컴포넌트](/ko/guide/byoa/react-components)에서는 인터페이스를 설명합니다.
