# Integración con Tauri

El plugin de Rust `tauri-plugin-byoa` inicia el comando `byoa` para una ventana y transmite los mensajes entre el comando y el contenido web. El código Rust de su aplicación establece la política. El contenido web no puede cambiarla.

Para crear una primera aplicación completa, consulte el [Inicio rápido](/es/guide/byoa/quickstart).

## Versiones

| Paquete                                   | Versión                     |
| ----------------------------------------- | --------------------------- |
| `tauri`                                   | exactamente `3.0.0-alpha.7` |
| `tauri-build`                             | `3.0.0-alpha.5`             |
| `tauri-runtime-wry` (webview del sistema) | `3.0.0-alpha.7`             |
| `tauri-runtime-cef` (Chromium)            | `3.0.0-alpha.8`             |
| `@tauri-apps/api`                         | exactamente `3.0.0-alpha.4` |
| `@tauri-apps/cli`                         | `3.0.0-alpha.7`             |
| Rust                                      | 1.95 o posterior            |

El plugin no es compatible con Tauri 2. Las versiones son exactas porque la interfaz de Tauri 3 puede cambiar de una versión alfa a otra. Antes de actualizar Tauri, busque una versión de BYOA compatible con la nueva versión.

## Añadir la dependencia

El crate no está disponible en crates.io. Use una dependencia de Git con una etiqueta de versión en `src-tauri/Cargo.toml`:

```toml
[dependencies]
tauri = "=3.0.0-alpha.7"

[target.'cfg(not(any(target_os = "android", target_os = "ios")))'.dependencies]
tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.2.6" }
```

- La primera compilación descarga el repositorio `delinoio/mono` completo, pero Cargo solo compila el plugin y sus dependencias.
- `Cargo.lock` registra el commit exacto. Incluya este archivo en el control de versiones.
- Para usar un commit en lugar de una etiqueta, sustituya `tag` por `rev = "768da4eb3ddd978bdd4bb7fbdc9cc5e330fa6ddd"`. Este es el commit de `byoa@0.2.6`.
- La versión del crate es `0.0.0`. La etiqueta indica qué versión usa usted.

Instale el paquete npm para el contenido web:

```sh
npm install --save-exact @tauri-apps/api@3.0.0-alpha.4
npm install @delino/byoa-tauri @delino/byoa-react
```

## Configurar la política {#set-the-policy}

`tauri_plugin_byoa::init` recibe una función que devuelve una `Policy`. El plugin llama a esta función en cada conexión nueva, por lo que puede usar el estado actual de su aplicación.

| Método                           | Efecto                                                                                                                                                                     | Si se omite                                                                                         |
| -------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| `allow_directory(path)`          | Permite ejecuciones en este directorio y sus subdirectorios. La ruta debe ser absoluta y el directorio debe existir. Usted puede llamar al método varias veces.            | No se puede iniciar ninguna ejecución. El usuario puede seguir viendo los agentes e iniciar sesión. |
| `allow_auto_approve()`           | Permite ejecuciones en las que el agente actúa sin hacer preguntas.                                                                                                        | Las ejecuciones de este tipo fallan con `AUTO_APPROVE_NOT_ALLOWED`.                                 |
| `allow_codex_persistent_rules()` | Permite a los usuarios autorizar prefijos de comandos de forma permanente para todas las sesiones y proyectos de Codex, incluidos los comandos con argumentos adicionales. | Solo se ofrecen autorizaciones temporales de Codex.                                                 |
| `command_path(path)`             | Usa este ejecutable de `byoa`. La ruta debe ser absoluta. No se realiza ninguna otra búsqueda.                                                                             | El plugin [busca `byoa`](#search).                                                                  |
| `agent_path(agent, path)`        | Usa este ejecutable para un agente concreto. `agent` puede ser `Agent::Codex`, `ClaudeCode`, `Grok`, `Antigravity` u `OpenCode`.                                           | `byoa` [busca el agente](/es/guide/byoa/agents#search).                                             |

**Advertencia:** Un directorio permitido no es un sandbox. Solo limita dónde puede iniciarse una ejecución. El agente puede acceder a todos los archivos a los que tenga acceso el usuario.

Distribuya una versión de `byoa` compatible con la política de reglas permanentes de Codex para todas las conexiones Tauri. El complemento pasa `--deny-codex-persistent-rules` de forma predeterminada. Tras llamar a `allow_codex_persistent_rules()`, pasa `--allow-codex-persistent-rules`. Un ejecutable anterior termina antes de atender solicitudes.

### Permitir que el usuario seleccione el directorio

Seleccione el directorio en el código Rust. Si el contenido web pudiera enviar una ruta a un comando propio de su aplicación, podría autorizar cualquier directorio.

Este ejemplo usa el plugin de diálogos (`tauri-plugin-dialog = { version = "=3.0.0-alpha.4", default-features = false, features = ["xdg-portal"] }`):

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

Una política nueva no afecta a una conexión abierta. Abra una conexión nueva cuando cambie el directorio. En React, use el directorio como `key` del proveedor:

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

React desmonta entonces el proveedor anterior, lo que detiene sus ejecuciones y cierra su conexión, y el nuevo proveedor se conecta con la nueva política.

## Permisos

El contenido web necesita el permiso `byoa:default`. Añádalo a una capacidad en `src-tauri/capabilities/`, por ejemplo, `desktop.json`:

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

`byoa:default` incluye `byoa:allow-connect`, `byoa:allow-send` y `byoa:allow-close`. BYOA necesita los tres. `opener:default` es para la página de inicio de sesión, que se abre con el plugin opener.

**Advertencia:** Conceda `byoa:default` solo a las ventanas que carguen el contenido de su propia aplicación. Una ventana con contenido remoto podría iniciar ejecuciones en los directorios permitidos y responder por sí misma a las solicitudes de permiso.

Si su aplicación tiene una política de seguridad de contenido, permita la conexión con el código Rust:

```json
{
  "app": {
    "security": {
      "csp": "default-src 'self'; connect-src 'self' ipc: http://ipc.localhost"
    }
  }
}
```

## Búsqueda de byoa {#search}

Si no se especifica `command_path`, el plugin usa el primer `byoa` que encuentra en este orden:

1. Los directorios con rutas absolutas de `PATH`.
2. `~/.local/bin` y `~/go/bin`.
3. En macOS y Linux: `/opt/homebrew/bin`, `/usr/local/bin` y `/home/linuxbrew/.linuxbrew/bin`. En Windows: `%LOCALAPPDATA%\Microsoft\WinGet\Links`.

Para publicar una versión, [distribuya `byoa` con su aplicación](/es/guide/byoa/distribution) y configure `command_path`. Así, su aplicación siempre usará la versión que usted probó.

## Ciclo de vida de una conexión

- Cada conexión tiene su propio proceso `byoa`. Pertenece a la webview que la abrió y ninguna otra webview puede usarla.
- `ByoaProvider` abre una conexión y la cierra cuando React desmonta el proveedor.
- Una conexión también se cierra cuando la webview carga otra página, cuando se cierra su ventana y cuando se cierra la aplicación.
- Cuando se cierra una conexión, `byoa` cancela sus ejecuciones e inicios de sesión, detiene los agentes y finaliza. Si no finaliza en 30 segundos, el plugin fuerza su cierre. Tras el cierre de la aplicación, `byoa` se detiene por sí solo en 25 segundos como máximo.
- Cuando `byoa` finaliza de forma inesperada, las ejecuciones activas fallan y los componentes de React muestran **BYOA stopped**. **Check again** abre una conexión nueva. BYOA nunca repite una ejecución automáticamente.

## Registros {#logs}

El plugin escribe su registro con el crate `tracing`. Para verlo, instale un suscriptor al principio de `run`:

```rust
tracing_subscriber::fmt().init();
```

Añada `tracing-subscriber = "0.3"` a las dependencias. Los eventos son `byoa_command_not_found`, `byoa_start_failed`, `byoa_started`, `byoa_ended` y `byoa_killed`. El plugin también escribe cada línea del registro de `byoa`. El registro nunca contiene instrucciones para el agente, respuestas, comandos, rutas ni credenciales.

## Usar el plugin sin React

`createTauriTransport()` devuelve un `Transport` del paquete `@delino/byoa-protocol`. Puede usarlo con su propio cliente. Consulte [Protocolo y transportes](/es/guide/byoa/protocol).

## Próximos pasos

- [Distribuya su aplicación](/es/guide/byoa/distribution) explica cómo añadir `byoa` a sus instaladores.
- [Componentes de React](/es/guide/byoa/react-components) describe la interfaz.
