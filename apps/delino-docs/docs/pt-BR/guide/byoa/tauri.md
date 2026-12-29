# Integração com o Tauri

O plugin Rust `tauri-plugin-byoa` inicia o comando `byoa` para uma janela e transmite as mensagens entre o comando e o conteúdo web. O código Rust do seu aplicativo define a política. O conteúdo web não pode alterá-la.

Para criar seu primeiro aplicativo completo, consulte [Início rápido](/pt-BR/guide/byoa/quickstart).

## Versões

| Pacote                                   | Versão                     |
| ---------------------------------------- | -------------------------- |
| `tauri`                                  | exatamente `3.0.0-alpha.7` |
| `tauri-build`                            | `3.0.0-alpha.5`            |
| `tauri-runtime-wry` (webview do sistema) | `3.0.0-alpha.7`            |
| `tauri-runtime-cef` (Chromium)           | `3.0.0-alpha.8`            |
| `@tauri-apps/api`                        | exatamente `3.0.0-alpha.4` |
| `@tauri-apps/cli`                        | `3.0.0-alpha.7`            |
| Rust                                     | 1.95 ou posterior          |

O plugin não é compatível com o Tauri 2. As versões são exatas porque a interface do Tauri 3 pode mudar de uma versão alfa para outra. Antes de atualizar o Tauri, procure uma versão do BYOA compatível com a nova versão.

## Adicione a dependência

O crate não está disponível no crates.io. Use uma dependência Git com uma tag de lançamento em `src-tauri/Cargo.toml`:

```toml
[dependencies]
tauri = "=3.0.0-alpha.7"

[target.'cfg(not(any(target_os = "android", target_os = "ios")))'.dependencies]
tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.2.6" }
```

- Na primeira compilação, o Cargo baixa o repositório `delinoio/mono` inteiro, mas compila apenas o plugin e suas dependências.
- O arquivo `Cargo.lock` registra o commit exato. Inclua esse arquivo no controle de versão.
- Para usar um commit em vez de uma tag, substitua `tag` por `rev = "768da4eb3ddd978bdd4bb7fbdc9cc5e330fa6ddd"`. Esse é o commit de `byoa@0.2.6`.
- A versão do crate é `0.0.0`. A tag indica qual versão lançada você está usando.

Instale o pacote npm para o conteúdo web:

```sh
npm install --save-exact @tauri-apps/api@3.0.0-alpha.4
npm install @delino/byoa-tauri @delino/byoa-react
```

## Defina a política {#set-the-policy}

`tauri_plugin_byoa::init` recebe uma função que retorna uma `Policy`. O plugin chama essa função a cada nova conexão, para que ela possa usar o estado atual do seu aplicativo.

| Método                           | Efeito                                                                                                                                                            | Sem ele                                                                           |
| -------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------- |
| `allow_directory(path)`          | Permite execuções nesse diretório e em seus subdiretórios. O caminho deve ser absoluto e o diretório deve existir. Você pode chamar esse método várias vezes.     | Nenhuma execução pode ser iniciada. O usuário ainda pode ver os agentes e entrar. |
| `allow_auto_approve()`           | Permite execuções em que o agente age sem pedir confirmação.                                                                                                      | Uma execução desse tipo falha com `AUTO_APPROVE_NOT_ALLOWED`.                     |
| `allow_codex_persistent_rules()` | Permite que os usuários aprovem prefixos de comandos de forma permanente para todas as sessões e projetos do Codex, inclusive comandos com argumentos adicionais. | Somente aprovações temporárias do Codex são oferecidas.                           |
| `command_path(path)`             | Usa este executável do `byoa`. O caminho deve ser absoluto. Nenhuma outra busca é feita.                                                                          | O plugin [procura o `byoa`](#search).                                             |
| `agent_path(agent, path)`        | Usa este executável para um agente específico. `agent` pode ser `Agent::Codex`, `ClaudeCode`, `Grok`, `Antigravity` ou `OpenCode`.                                | O `byoa` [procura o agente](/pt-BR/guide/byoa/agents#search).                     |

**Aviso:** Um diretório permitido não é um sandbox. Ele limita apenas onde uma execução pode começar. O agente pode acessar todos os arquivos aos quais o usuário tem acesso.

Distribua uma versão do `byoa` compatível com a política de regras permanentes do Codex para todas as conexões Tauri. O plugin passa `--deny-codex-persistent-rules` por padrão. Depois que você chama `allow_codex_persistent_rules()`, o plugin passa `--allow-codex-persistent-rules`. Um executável antigo é encerrado antes de atender a solicitações.

### Deixe o usuário selecionar o diretório

Faça a seleção do diretório no código Rust. Se o conteúdo web pudesse enviar um caminho a um comando criado por você, ele poderia permitir qualquer diretório.

Este exemplo usa o plugin de caixas de diálogo (`tauri-plugin-dialog = { version = "=3.0.0-alpha.4", default-features = false, features = ["xdg-portal"] }`):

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

Uma nova política não afeta uma conexão já aberta. Abra uma nova conexão quando o diretório mudar. No React, use o diretório como `key` do provedor:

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

O React então remove o provedor antigo, o que interrompe suas execuções e encerra sua conexão, e o novo provedor se conecta com a nova política.

## Permissões

O conteúdo web precisa da permissão `byoa:default`. Adicione-a a uma configuração de capacidade em `src-tauri/capabilities/`, por exemplo, `desktop.json`:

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

`byoa:default` inclui `byoa:allow-connect`, `byoa:allow-send` e `byoa:allow-close`. O BYOA precisa das três permissões. A permissão `opener:default` é para a página de login, que você abre com o plugin opener.

**Aviso:** Conceda `byoa:default` apenas a janelas que carreguem o conteúdo do seu próprio aplicativo. Uma janela com conteúdo remoto poderia iniciar execuções nos diretórios permitidos e responder por conta própria às solicitações de permissão.

Se o seu aplicativo tiver uma política de segurança de conteúdo, permita a conexão com o código Rust:

```json
{
  "app": {
    "security": {
      "csp": "default-src 'self'; connect-src 'self' ipc: http://ipc.localhost"
    }
  }
}
```

## Busca pelo byoa {#search}

Sem `command_path`, o plugin usa o primeiro `byoa` que encontrar nesta ordem:

1. Os diretórios com caminhos absolutos em `PATH`.
2. `~/.local/bin` e `~/go/bin`.
3. No macOS e no Linux: `/opt/homebrew/bin`, `/usr/local/bin` e `/home/linuxbrew/.linuxbrew/bin`. No Windows: `%LOCALAPPDATA%\Microsoft\WinGet\Links`.

Ao lançar uma versão, [distribua o `byoa` com seu aplicativo](/pt-BR/guide/byoa/distribution) e defina `command_path`. Assim, seu aplicativo sempre usará a versão que você testou.

## Ciclo de vida de uma conexão

- Cada conexão tem seu próprio processo `byoa`. A conexão pertence à webview que a abriu, e nenhuma outra webview pode usá-la.
- O `ByoaProvider` abre uma conexão e a encerra quando o React remove o provedor.
- A conexão também é encerrada quando a webview carrega outra página, quando a janela é fechada e quando o aplicativo é encerrado.
- Quando uma conexão é encerrada, o `byoa` cancela suas execuções e seus logins, interrompe os agentes e encerra o processo. Se o processo não terminar em 30 segundos, o plugin força seu encerramento. Após o encerramento do aplicativo, o `byoa` para por conta própria em até 25 segundos.
- Quando o `byoa` é encerrado inesperadamente, as execuções ativas falham e os componentes React exibem **BYOA stopped**. A opção **Check again** abre uma nova conexão. O BYOA nunca repete uma execução automaticamente.

## Logs {#logs}

O plugin usa o crate `tracing` para gravar seu log. Para visualizá-lo, instale um assinante no início de `run`:

```rust
tracing_subscriber::fmt().init();
```

Adicione `tracing-subscriber = "0.3"` às dependências. Os eventos são `byoa_command_not_found`, `byoa_start_failed`, `byoa_started`, `byoa_ended` e `byoa_killed`. O plugin também grava cada linha do log do `byoa`. O log nunca contém prompts, respostas, comandos, caminhos ou credenciais.

## Use o plugin sem React

`createTauriTransport()` retorna um `Transport` do pacote `@delino/byoa-protocol`. Você pode usá-lo com seu próprio cliente. Consulte [Protocolo e transportes](/pt-BR/guide/byoa/protocol).

## Próximos passos

- [Distribua seu aplicativo](/pt-BR/guide/byoa/distribution) mostra como adicionar o `byoa` aos instaladores.
- [Componentes React](/pt-BR/guide/byoa/react-components) descreve a interface.
