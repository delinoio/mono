# Inicio rápido

Cree una pequeña aplicación de Tauri que muestre los agentes de programación de su equipo, inicie sesión en ellos y ejecute una instrucción. Usted no necesita una cuenta de Delino.

## Antes de empezar

- Instale [Rust](https://rustup.rs) 1.95 o posterior, Node.js 24 o posterior y los [paquetes del sistema que necesita Tauri](https://v2.tauri.app/start/prerequisites/).
- Instale uno de los [agentes compatibles](/es/guide/byoa/agents), por ejemplo Codex o Claude Code, e inicie sesión en él.

Los comandos de terminal de esta página son para macOS y Linux. En Windows, los paquetes, las versiones y el contenido de los archivos son los mismos.

El plugin solo es compatible con Tauri `3.0.0-alpha.7`. Use las versiones exactas que se indican en esta página. Con otra versión, Cargo no puede resolver las dependencias.

## 1. Cree la aplicación

1. Cree un proyecto de React:

   ```sh
   npm create vite@latest my-app -- --template react-ts --no-interactive
   cd my-app
   npm install
   ```

2. Añada Tauri:

   ```sh
   npm install --save-dev --save-exact @tauri-apps/cli@3.0.0-alpha.7
   npx tauri init --ci --app-name my-app --window-title "My app" \
     --frontend-dist ../dist --dev-url http://localhost:5173 \
     --before-dev-command "npm run dev" --before-build-command "npm run build"
   ```

   La parte de la aplicación escrita en Rust está ahora en el directorio `src-tauri`.

## 2. Añada los paquetes

1. Instale los paquetes de npm:

   ```sh
   npm install --save-exact @tauri-apps/api@3.0.0-alpha.4 @tauri-apps/plugin-opener@3.0.0-alpha.3
   npm install @delino/byoa-react @delino/byoa-tauri
   ```

2. En `src-tauri/Cargo.toml`, sustituya las secciones `[build-dependencies]` y `[dependencies]`:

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

   El plugin no está disponible en crates.io, por lo que Cargo lo obtiene de Git.

## 3. Añada el comando byoa

La aplicación incluye su propio ejecutable `byoa`, por lo que los usuarios no tienen que instalarlo. Tauri denomina _sidecar_ a este tipo de programa. El nombre del archivo debe terminar con el identificador de la plataforma de destino de Rust.

1. Averigüe el identificador de su plataforma de destino de Rust:

   ```sh
   rustc --print host-tuple
   ```

2. Descargue el archivo correspondiente a su plataforma. Este ejemplo es para un Mac con chip de Apple:

   ```sh
   mkdir -p src-tauri/binaries
   curl -fL -o src-tauri/binaries/my-app-byoa-aarch64-apple-darwin \
     https://github.com/delinoio/mono/releases/download/byoa%400.2.0/byoa-darwin-arm64
   chmod +x src-tauri/binaries/my-app-byoa-aarch64-apple-darwin
   ```

   Para otra plataforma, use [el archivo y el identificador de destino correspondientes a su plataforma](/es/guide/byoa/distribution#files).

3. En `src-tauri/tauri.conf.json`, establezca su propio `identifier` y añada `externalBin` al objeto `bundle`:

   ```json
   {
     "identifier": "com.example.my-app",
     "bundle": {
       "externalBin": ["binaries/my-app-byoa"]
     }
   }
   ```

   Conserve las demás claves del archivo.

## 4. Registre el plugin

Sustituya el contenido de `src-tauri/src/lib.rs`. La política solo permite ejecuciones en el directorio `byoa-demo` de su directorio personal:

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

A continuación, permita que la ventana use los dos plugins. En `src-tauri/capabilities/default.json`, modifique `permissions`:

```json
{
  "permissions": ["core:default", "opener:default", "byoa:default"]
}
```

Conserve las demás claves del archivo.

## 5. Añada la interfaz

Borre el contenido de `src/index.css`. Los estilos de la plantilla del proyecto también afectan a los componentes de BYOA.

A continuación, sustituya el contenido de `src/App.tsx`:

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

## 6. Ejecute la aplicación

1. Cree el directorio para el agente. El directorio debe existir antes de que se inicie la aplicación:

   ```sh
   mkdir -p ~/byoa-demo
   ```

2. Inicie la aplicación. La primera compilación tarda unos minutos porque Cargo descarga y compila todas las dependencias.

   ```sh
   npx tauri dev
   ```

3. La ventana muestra **Choose an agent** y los cinco agentes. Los agentes que están listos muestran su plan o su cuenta. Los demás muestran el siguiente paso, por ejemplo, **Set up** o **Log in**.
4. Seleccione un agente que esté listo. Aparece el campo de instrucciones.
5. Introduzca `Create the file hello.txt with a short greeting` y seleccione **Run**. El estado indica que el agente se está iniciando y, a continuación, que está trabajando.
6. Cuando el agente quiere modificar el archivo, aparece una solicitud de permiso que muestra la ruta y el cambio. Seleccione **Allow once**. Las opciones exactas dependen del agente.
7. El estado cambia a **Finished**. El archivo está en `~/byoa-demo`.

**Advertencia:** La ejecución usa el plan o la clave de API del agente que usted haya seleccionado. El directorio no es un entorno aislado: el agente trabaja con los permisos que usted tiene.

Si la ventana muestra **BYOA is not installed** o **BYOA stopped**, consulte [Solución de problemas](/es/guide/byoa/troubleshooting).

## Siguientes pasos

- [Integración con Tauri](/es/guide/byoa/tauri) explica cómo permitir que el usuario seleccione el directorio.
- [Ejecuciones y permisos](/es/guide/byoa/runs) describe las sesiones, la cancelación y las solicitudes de permiso.
- [Distribuya su aplicación](/es/guide/byoa/distribution) explica cómo preparar los instaladores.
