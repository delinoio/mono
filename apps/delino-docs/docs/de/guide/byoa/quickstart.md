# Schnellstart

Erstellen Sie eine kleine Tauri-Anwendung, die die Coding-Agenten auf Ihrem Computer auflistet, Sie bei ihnen anmeldet und einen Prompt ausführt. Sie benötigen kein Delino-Konto.

## Bevor Sie beginnen

- Installieren Sie [Rust](https://rustup.rs) 1.95 oder höher, Node.js 24 oder höher und die [für Tauri erforderlichen Systempakete](https://v2.tauri.app/start/prerequisites/).
- Installieren Sie einen [unterstützten Agenten](/de/guide/byoa/agents), zum Beispiel Codex oder Claude Code, und melden Sie sich bei ihm an.

Die Shell-Befehle auf dieser Seite sind für macOS und Linux vorgesehen. Unter Windows sind die Pakete, die Versionen und die Dateiinhalte identisch.

Das Plugin unterstützt nur Tauri `3.0.0-alpha.6`. Verwenden Sie genau die auf dieser Seite angegebenen Versionen. Mit einer anderen Version kann Cargo die Abhängigkeiten nicht auflösen.

## 1. Anwendung erstellen

1. Erstellen Sie ein React-Projekt:

   ```sh
   npm create vite@latest my-app -- --template react-ts --no-interactive
   cd my-app
   npm install
   ```

2. Fügen Sie Tauri hinzu:

   ```sh
   npm install --save-dev --save-exact @tauri-apps/cli@3.0.0-alpha.6
   npx tauri init --ci --app-name my-app --window-title "My app" \
     --frontend-dist ../dist --dev-url http://localhost:5173 \
     --before-dev-command "npm run dev" --before-build-command "npm run build"
   ```

   Sie haben jetzt das Verzeichnis `src-tauri` mit dem Rust-Teil der Anwendung.

## 2. Pakete hinzufügen

1. Installieren Sie die npm-Pakete:

   ```sh
   npm install --save-exact @tauri-apps/api@3.0.0-alpha.3 @tauri-apps/plugin-opener@3.0.0-alpha.3
   npm install @delino/byoa-react @delino/byoa-tauri
   ```

2. Ersetzen Sie in `src-tauri/Cargo.toml` die Abschnitte `[build-dependencies]` und `[dependencies]`:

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

   Das Plugin ist nicht auf crates.io verfügbar, daher bezieht Cargo es aus Git.

## 3. Den Befehl byoa hinzufügen

Die Anwendung enthält eine eigene ausführbare Datei `byoa`, sodass Ihre Benutzer sie nicht installieren müssen. Tauri bezeichnet ein solches Programm als Sidecar. Der Dateiname muss mit dem Rust-Zielplattform-Tripel enden.

1. Ermitteln Sie Ihr Rust-Zielplattform-Tripel:

   ```sh
   rustc --print host-tuple
   ```

2. Laden Sie die Datei für Ihre Plattform herunter. Dieses Beispiel ist für einen Mac mit Apple-Chip:

   ```sh
   mkdir -p src-tauri/binaries
   curl -fL -o src-tauri/binaries/my-app-byoa-aarch64-apple-darwin \
     https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-darwin-arm64
   chmod +x src-tauri/binaries/my-app-byoa-aarch64-apple-darwin
   ```

   Verwenden Sie für eine andere Plattform [die entsprechende Datei und das zugehörige Zielplattform-Tripel](/de/guide/byoa/distribution#files).

3. Legen Sie in `src-tauri/tauri.conf.json` Ihren eigenen `identifier` fest und fügen Sie dem Objekt `bundle` den Schlüssel `externalBin` hinzu:

   ```json
   {
     "identifier": "com.example.my-app",
     "bundle": {
       "externalBin": ["binaries/my-app-byoa"]
     }
   }
   ```

   Behalten Sie die anderen Schlüssel der Datei bei.

## 4. Plugin registrieren

Ersetzen Sie den Inhalt von `src-tauri/src/lib.rs`. Die Richtlinie erlaubt Ausführungen nur im Verzeichnis `byoa-demo` in Ihrem Home-Verzeichnis:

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

Erlauben Sie dem Fenster anschließend, die beiden Plugins zu verwenden. Ändern Sie in `src-tauri/capabilities/default.json` den Wert von `permissions`:

```json
{
  "permissions": ["core:default", "opener:default", "byoa:default"]
}
```

Behalten Sie die anderen Schlüssel der Datei bei.

## 5. Benutzeroberfläche hinzufügen

Löschen Sie den Inhalt von `src/index.css`. Die Stile der Projektvorlage wirken sich auch auf die BYOA-Komponenten aus.

Ersetzen Sie anschließend den Inhalt von `src/App.tsx`:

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

## 6. Anwendung ausführen

1. Erstellen Sie das Verzeichnis für den Agenten. Das Verzeichnis muss vor dem Start der Anwendung vorhanden sein:

   ```sh
   mkdir -p ~/byoa-demo
   ```

2. Starten Sie die Anwendung. Der erste Build dauert einige Minuten, da Cargo alle Abhängigkeiten herunterlädt und kompiliert.

   ```sh
   npx tauri dev
   ```

3. Im Fenster werden **Agent auswählen** und die fünf Agenten angezeigt. Bei einem einsatzbereiten Agenten wird sein Tarif oder sein Konto angezeigt. Bei einem anderen Agenten wird der nächste Schritt angezeigt, zum Beispiel **Einrichten** oder **Anmelden**.
4. Wählen Sie einen einsatzbereiten Agenten aus. Das Eingabefeld für den Prompt wird angezeigt.
5. Geben Sie `Create the file hello.txt with a short greeting` ein und wählen Sie **Ausführen**. Der Status zeigt zunächst an, dass der Agent startet, und anschließend, dass er arbeitet.
6. Wenn der Agent die Datei ändern möchte, werden in einer Berechtigungsanfrage der Pfad und die Änderung angezeigt. Wählen Sie **Einmal erlauben**. Die genauen Optionen gibt der Agent vor.
7. Der Status wechselt zu **Abgeschlossen**. Die Datei befindet sich in `~/byoa-demo`.

**Warnung:** Für die Ausführung wird der Tarif oder der API-Schlüssel des ausgewählten Agenten verwendet. Das Verzeichnis ist keine Sandbox: Der Agent arbeitet mit Ihren Berechtigungen.

Wenn im Fenster **BYOA ist nicht installiert** oder **BYOA wurde beendet** angezeigt wird, lesen Sie den Abschnitt [Fehlerbehebung](/de/guide/byoa/troubleshooting).

## Nächste Schritte

- Mit der [Tauri-Integration](/de/guide/byoa/tauri) können Benutzer das Verzeichnis auswählen.
- [Ausführungen und Berechtigungen](/de/guide/byoa/runs) beschreibt Sitzungen, das Abbrechen von Ausführungen und Berechtigungsanfragen.
- [Anwendung ausliefern](/de/guide/byoa/distribution) zeigt, wie Sie die Installationsprogramme vorbereiten.
