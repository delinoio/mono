# 빠른 시작

컴퓨터에 설치된 코딩 에이전트의 목록을 표시하고, 에이전트에 로그인하고, 프롬프트를 실행하는 작은 Tauri 애플리케이션을 만듭니다. Delino 계정은 필요하지 않습니다.

## 시작하기 전에

- [Rust](https://rustup.rs) 1.95 이상, Node.js 24 이상, [Tauri에 필요한 시스템 패키지](https://v2.tauri.app/start/prerequisites/)를 설치하세요.
- Codex나 Claude Code 등 [지원되는 에이전트](/ko/guide/byoa/agents) 중 하나를 설치하고 로그인하세요.

이 페이지의 셸 명령어는 macOS와 Linux용입니다. Windows에서도 패키지, 버전, 파일 내용은 동일합니다.

플러그인은 Tauri `3.0.0-alpha.7`만 지원합니다. 이 페이지에 명시된 버전을 정확히 사용하세요. 다른 버전을 사용하면 Cargo가 의존성을 해결할 수 없습니다.

## 1. 애플리케이션 만들기

1. React 프로젝트를 만듭니다.

   ```sh
   npm create vite@latest my-app -- --template react-ts --no-interactive
   cd my-app
   npm install
   ```

2. Tauri를 추가합니다.

   ```sh
   npm install --save-dev --save-exact @tauri-apps/cli@3.0.0-alpha.7
   npx tauri init --ci --app-name my-app --window-title "My app" \
     --frontend-dist ../dist --dev-url http://localhost:5173 \
     --before-dev-command "npm run dev" --before-build-command "npm run build"
   ```

   애플리케이션의 Rust 코드가 들어 있는 `src-tauri` 디렉터리가 생성됩니다.

## 2. 패키지 추가하기

1. npm 패키지를 설치합니다.

   ```sh
   npm install --save-exact @tauri-apps/api@3.0.0-alpha.4 @tauri-apps/plugin-opener@3.0.0-alpha.3
   npm install @delino/byoa-react @delino/byoa-tauri
   ```

2. `src-tauri/Cargo.toml`에서 `[build-dependencies]` 및 `[dependencies]` 섹션을 다음 내용으로 교체합니다.

   ```toml
   [build-dependencies]
   tauri-build = "=3.0.0-alpha.5"

   [dependencies]
   serde = { version = "1", features = ["derive"] }
   serde_json = "1"
   tauri = "=3.0.0-alpha.7"
   tauri-runtime-wry = "=3.0.0-alpha.7"
   tauri-plugin-opener = "=3.0.0-alpha.3"
   tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.2.0" }
   ```

   플러그인은 crates.io에 등록되어 있지 않으므로 Cargo가 Git에서 가져옵니다.

## 3. byoa 명령어 추가하기

애플리케이션에 자체 `byoa` 실행 파일이 포함되므로 사용자가 별도로 설치할 필요가 없습니다. Tauri에서는 이러한 프로그램을 사이드카라고 합니다. 파일 이름은 Rust 타깃으로 끝나야 합니다.

1. Rust 타깃을 확인합니다.

   ```sh
   rustc --print host-tuple
   ```

2. 플랫폼에 맞는 파일을 다운로드합니다. 다음은 Apple Silicon이 탑재된 Mac의 예시입니다.

   ```sh
   mkdir -p src-tauri/binaries
   curl -fL -o src-tauri/binaries/my-app-byoa-aarch64-apple-darwin \
     https://github.com/delinoio/mono/releases/download/byoa%400.2.0/byoa-darwin-arm64
   chmod +x src-tauri/binaries/my-app-byoa-aarch64-apple-darwin
   ```

   다른 플랫폼에서는 [해당 플랫폼의 파일과 타깃](/ko/guide/byoa/distribution#files)을 사용하세요.

3. `src-tauri/tauri.conf.json`에서 애플리케이션의 고유한 `identifier`를 설정하고 `bundle` 객체에 `externalBin`을 추가합니다.

   ```json
   {
     "identifier": "com.example.my-app",
     "bundle": {
       "externalBin": ["binaries/my-app-byoa"]
     }
   }
   ```

   파일의 다른 키는 그대로 유지하세요.

## 4. 플러그인 등록하기

`src-tauri/src/lib.rs`를 다음 내용으로 교체합니다. 이 정책은 홈 디렉터리의 `byoa-demo` 디렉터리에서만 실행을 허용합니다.

```rust
use std::path::PathBuf;

use tauri::{AppHandle, Manager, Runtime, utils::platform::current_exe};
use tauri_plugin_byoa::Policy;

#[cfg(windows)]
const BYOA: &str = "my-app-byoa.exe";
#[cfg(not(windows))]
const BYOA: &str = "my-app-byoa";

fn project_directory<R: Runtime>(app: &AppHandle<R>) -> PathBuf {
    app.path()
        .home_dir()
        .expect("the user has no home directory")
        .join("byoa-demo")
}

#[tauri::command]
fn working_directory(app: AppHandle) -> PathBuf {
    project_directory(&app)
}

pub fn run() {
    tauri::Builder::default()
        .runtime(tauri_runtime_wry::Wry::default())
        .plugin(tauri_plugin_opener::init())
        .plugin(tauri_plugin_byoa::init(|app| {
            // The sidecar is next to the executable of the application.
            let byoa = current_exe()
                .map(|path| path.with_file_name(BYOA))
                .unwrap_or_default();
            Policy::new()
                .command_path(byoa)
                .allow_directory(project_directory(app))
        }))
        .invoke_handler(tauri::generate_handler![working_directory])
        .run(tauri::generate_context!())
        .expect("error while running the application");
}
```

그런 다음 창에서 두 플러그인을 사용할 수 있도록 권한을 부여합니다. `src-tauri/capabilities/default.json`에서 `permissions`를 변경합니다.

```json
{
  "permissions": ["core:default", "opener:default", "byoa:default"]
}
```

파일의 다른 키는 그대로 유지하세요.

## 5. 인터페이스 추가하기

`src/index.css`의 내용을 삭제합니다. 프로젝트 템플릿의 스타일이 BYOA 컴포넌트에도 영향을 미치기 때문입니다.

그런 다음 `src/App.tsx`를 다음 내용으로 교체합니다.

```tsx
import {
  type AgentId,
  AgentSetup,
  ByoaProvider,
  RunView,
  useRun,
} from "@delino/byoa-react";
import "@delino/byoa-react/styles.css";
import { createTauriTransport } from "@delino/byoa-tauri";
import { invoke } from "@tauri-apps/api/core";
import { openUrl } from "@tauri-apps/plugin-opener";
import { type FormEvent, useState } from "react";

const transport = createTauriTransport();
const client = { name: "my-app", version: "0.1.0" };
const openPage = (url: string) => void openUrl(url);

export default function App() {
  const [agent, setAgent] = useState<AgentId>();
  return (
    <ByoaProvider transport={transport} client={client} openUrl={openPage}>
      <AgentSetup value={agent} onValueChange={setAgent} />
      {agent !== undefined && <Prompt agent={agent} />}
    </ByoaProvider>
  );
}

function Prompt({ agent }: { agent: AgentId }) {
  const run = useRun();
  const [prompt, setPrompt] = useState("");

  async function submit(event: FormEvent) {
    event.preventDefault();
    const workingDirectory = await invoke<string>("working_directory");
    run.start({ agent, prompt, workingDirectory });
  }

  return (
    <>
      <form onSubmit={submit}>
        <input
          aria-label="Prompt"
          value={prompt}
          onChange={(event) => setPrompt(event.target.value)}
        />
        <button type="submit">Run</button>
      </form>
      <RunView run={run} />
    </>
  );
}
```

## 6. 실행하기

1. 에이전트가 사용할 디렉터리를 만듭니다. 애플리케이션을 시작하기 전에 디렉터리가 존재해야 합니다.

   ```sh
   mkdir -p ~/byoa-demo
   ```

2. 애플리케이션을 시작합니다. 처음 빌드할 때는 Cargo가 모든 의존성을 다운로드하고 컴파일하므로 몇 분 정도 걸립니다.

   ```sh
   npx tauri dev
   ```

3. 창에 **Choose an agent**와 에이전트 5개가 표시됩니다. 사용 준비가 된 에이전트에는 요금제나 계정이 표시됩니다. 그 외의 에이전트에는 **Set up**이나 **Log in** 등 다음 단계가 표시됩니다.
4. 사용 준비가 된 에이전트를 선택합니다. 프롬프트 입력란이 나타납니다.
5. `Create the file hello.txt with a short greeting`을 입력하고 **Run**을 선택합니다. 상태 표시가 에이전트 시작 중에서 작업 중으로 바뀝니다.
6. 에이전트가 파일을 변경하려고 하면 경로와 변경 내용이 포함된 권한 요청이 표시됩니다. **Allow once**를 선택합니다. 구체적인 선택지는 에이전트에 따라 다릅니다.
7. 상태가 **Finished**로 바뀝니다. 파일은 `~/byoa-demo`에 있습니다.

**경고:** 실행 시 선택한 에이전트의 요금제 또는 API 키가 사용됩니다. 이 디렉터리는 샌드박스가 아닙니다. 에이전트는 사용자의 권한으로 작업합니다.

창에 **BYOA is not installed** 또는 **BYOA stopped**가 표시되면 [문제 해결](/ko/guide/byoa/troubleshooting)을 참조하세요.

## 다음 단계

- [Tauri 통합](/ko/guide/byoa/tauri)에서는 사용자가 디렉터리를 선택할 수 있도록 하는 방법을 설명합니다.
- [실행 및 권한](/ko/guide/byoa/runs)에서는 세션, 취소, 권한 요청을 설명합니다.
- [애플리케이션 배포하기](/ko/guide/byoa/distribution)에서는 설치 프로그램을 준비하는 방법을 설명합니다.
