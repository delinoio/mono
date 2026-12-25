# Início rápido

Crie um pequeno aplicativo Tauri que lista os agentes de programação na sua máquina, faz login neles e executa um prompt. Você não precisa de uma conta Delino.

## Antes de começar

- Instale o [Rust](https://rustup.rs) 1.95 ou posterior, o Node.js 24 ou posterior e os [pacotes do sistema exigidos pelo Tauri](https://v2.tauri.app/start/prerequisites/).
- Instale um dos [agentes compatíveis](/pt-BR/guide/byoa/agents), por exemplo, o Codex ou o Claude Code, e faça login nele.

Os comandos de shell desta página são para macOS e Linux. No Windows, os pacotes, as versões e o conteúdo dos arquivos são os mesmos.

O plugin é compatível apenas com o Tauri `3.0.0-alpha.6`. Use exatamente as versões indicadas nesta página. Com outra versão, o Cargo não consegue resolver as dependências.

## 1. Crie o aplicativo

1. Crie um projeto React:

   ```sh
   npm create vite@latest my-app -- --template react-ts --no-interactive
   cd my-app
   npm install
   ```

2. Adicione o Tauri:

   ```sh
   npm install --save-dev --save-exact @tauri-apps/cli@3.0.0-alpha.6
   npx tauri init --ci --app-name my-app --window-title "My app" \
     --frontend-dist ../dist --dev-url http://localhost:5173 \
     --before-dev-command "npm run dev" --before-build-command "npm run build"
   ```

   Agora você tem o diretório `src-tauri` com a parte do aplicativo escrita em Rust.

## 2. Adicione os pacotes

1. Instale os pacotes npm:

   ```sh
   npm install --save-exact @tauri-apps/api@3.0.0-alpha.3 @tauri-apps/plugin-opener@3.0.0-alpha.3
   npm install @delino/byoa-react @delino/byoa-tauri
   ```

2. Em `src-tauri/Cargo.toml`, substitua as seções `[build-dependencies]` e `[dependencies]`:

   ```toml
   [build-dependencies]
   tauri-build = "=3.0.0-alpha.4"

   [dependencies]
   serde = { version = "1", features = ["derive"] }
   serde_json = "1"
   tauri = "=3.0.0-alpha.6"
   tauri-runtime-wry = "=3.0.0-alpha.6"
   tauri-plugin-opener = "=3.0.0-alpha.3"
   tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.1.0" }
   ```

   O plugin não está no crates.io, então o Cargo o obtém pelo Git.

## 3. Adicione o comando byoa

O aplicativo inclui seu próprio executável `byoa`, para que seus usuários não precisem instalá-lo. O Tauri chama esse tipo de programa de sidecar. O nome do arquivo deve terminar com o identificador da plataforma de destino do Rust.

1. Descubra o identificador da sua plataforma de destino do Rust:

   ```sh
   rustc --print host-tuple
   ```

2. Baixe o arquivo para a sua plataforma. Este exemplo é para um Mac com chip da Apple:

   ```sh
   mkdir -p src-tauri/binaries
   curl -fL -o src-tauri/binaries/my-app-byoa-aarch64-apple-darwin \
     https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-darwin-arm64
   chmod +x src-tauri/binaries/my-app-byoa-aarch64-apple-darwin
   ```

   Para outra plataforma, use [o arquivo e o identificador de destino correspondentes à sua plataforma](/pt-BR/guide/byoa/distribution#files).

3. Em `src-tauri/tauri.conf.json`, defina seu próprio `identifier` e adicione `externalBin` ao objeto `bundle`:

   ```json
   {
     "identifier": "com.example.my-app",
     "bundle": {
       "externalBin": ["binaries/my-app-byoa"]
     }
   }
   ```

   Mantenha as outras chaves do arquivo.

## 4. Registre o plugin

Substitua o conteúdo de `src-tauri/src/lib.rs`. A política permite execuções apenas no diretório `byoa-demo` dentro do seu diretório pessoal:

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

Em seguida, permita que a janela use os dois plugins. Em `src-tauri/capabilities/default.json`, altere `permissions`:

```json
{
  "permissions": ["core:default", "opener:default", "byoa:default"]
}
```

Mantenha as outras chaves do arquivo.

## 5. Adicione a interface

Apague o conteúdo de `src/index.css`. Os estilos do modelo de projeto também alteram os componentes do BYOA.

Em seguida, substitua o conteúdo de `src/App.tsx`:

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

## 6. Execute o aplicativo

1. Crie o diretório para o agente. O diretório deve existir antes de o aplicativo ser iniciado:

   ```sh
   mkdir -p ~/byoa-demo
   ```

2. Inicie o aplicativo. A primeira compilação leva alguns minutos, pois o Cargo baixa e compila todas as dependências.

   ```sh
   npx tauri dev
   ```

3. A janela exibe **Escolha um agente** e os cinco agentes. Um agente pronto para uso exibe seu plano ou sua conta. Os demais agentes exibem a próxima etapa, por exemplo, **Configurar** ou **Fazer login**.
4. Selecione um agente pronto para uso. O campo de prompt aparece.
5. Digite `Create the file hello.txt with a short greeting` e selecione **Executar**. O status indica que o agente está iniciando e, em seguida, que está trabalhando.
6. Quando o agente quiser alterar o arquivo, uma solicitação de permissão mostrará o caminho e a alteração. Selecione **Permitir uma vez**. As opções exatas dependem do agente.
7. O status muda para **Concluído**. O arquivo está em `~/byoa-demo`.

**Aviso:** A execução usa o plano ou a chave de API do agente que você selecionou. O diretório não é um ambiente isolado: o agente trabalha com as suas permissões.

Se a janela exibir **O BYOA não está instalado** ou **O BYOA parou**, consulte [Solução de problemas](/pt-BR/guide/byoa/troubleshooting).

## Próximas etapas

- [Integração com o Tauri](/pt-BR/guide/byoa/tauri) permite que o usuário selecione o diretório.
- [Execuções e permissões](/pt-BR/guide/byoa/runs) descreve as sessões, o cancelamento e as solicitações de permissão.
- [Distribua seu aplicativo](/pt-BR/guide/byoa/distribution) mostra como preparar os instaladores.
