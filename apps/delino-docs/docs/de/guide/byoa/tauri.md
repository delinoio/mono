# Tauri-Integration

Das Rust-Plugin `tauri-plugin-byoa` startet den Befehl `byoa` für ein Fenster und leitet die Nachrichten zwischen dem Befehl und den Webinhalten weiter. Der Rust-Code Ihrer Anwendung legt die Richtlinie fest. Die Webinhalte können sie nicht ändern.

Eine vollständige erste Anwendung finden Sie im [Schnellstart](/de/guide/byoa/quickstart).

## Versionen

| Paket                                     | Version               |
| ----------------------------------------- | --------------------- |
| `tauri`                                   | genau `3.0.0-alpha.7` |
| `tauri-build`                             | `3.0.0-alpha.5`       |
| `tauri-runtime-wry` (Webview des Systems) | `3.0.0-alpha.7`       |
| `tauri-runtime-cef` (Chromium)            | `3.0.0-alpha.8`       |
| `@tauri-apps/api`                         | genau `3.0.0-alpha.4` |
| `@tauri-apps/cli`                         | `3.0.0-alpha.7`       |
| Rust                                      | 1.95 oder höher       |

Das Plugin unterstützt Tauri 2 nicht. Die Versionen sind exakt festgelegt, da sich die Schnittstelle von Tauri 3 mit jeder Alphaversion ändern kann. Prüfen Sie vor einem Update von Tauri, ob es eine BYOA-Version gibt, die die neue Version unterstützt.

## Abhängigkeit hinzufügen

Die Crate ist nicht auf crates.io verfügbar. Verwenden Sie in `src-tauri/Cargo.toml` eine Git-Abhängigkeit mit einem Release-Tag:

```toml
[dependencies]
tauri = "=3.0.0-alpha.7"

[target.'cfg(not(any(target_os = "android", target_os = "ios")))'.dependencies]
tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.2.6" }
```

- Beim ersten Build wird das gesamte Repository `delinoio/mono` heruntergeladen, aber Cargo kompiliert nur das Plugin und seine Abhängigkeiten.
- `Cargo.lock` hält den genauen Commit fest. Nehmen Sie diese Datei in die Versionsverwaltung auf.
- Um einen Commit anstelle eines Tags zu verwenden, ersetzen Sie `tag` durch `rev = "768da4eb3ddd978bdd4bb7fbdc9cc5e330fa6ddd"`. Dies ist der Commit von `byoa@0.2.6`.
- Die Version der Crate ist `0.0.0`. Am Tag erkennen Sie, welches Release Sie verwenden.

Installieren Sie das npm-Paket für die Webinhalte:

```sh
npm install --save-exact @tauri-apps/api@3.0.0-alpha.4
npm install @delino/byoa-tauri @delino/byoa-react
```

## Richtlinie festlegen {#set-the-policy}

`tauri_plugin_byoa::init` erhält eine Funktion, die eine `Policy` zurückgibt. Das Plugin ruft diese Funktion für jede neue Verbindung auf, sodass sie den aktuellen Zustand Ihrer Anwendung berücksichtigen kann.

| Methode                          | Wirkung                                                                                                                                                                              | Ohne diese Methode                                                                                          |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------- |
| `allow_directory(path)`          | Erlaubt Ausführungen in diesem Verzeichnis und seinen Unterverzeichnissen. Der Pfad muss absolut sein und das Verzeichnis muss existieren. Sie können die Methode mehrmals aufrufen. | Es kann keine Ausführung gestartet werden. Der Benutzer kann die Agenten weiterhin sehen und sich anmelden. |
| `allow_auto_approve()`           | Erlaubt Ausführungen, bei denen der Agent ohne Rückfragen handelt.                                                                                                                   | Eine solche Ausführung schlägt mit `AUTO_APPROVE_NOT_ALLOWED` fehl.                                         |
| `allow_codex_persistent_rules()` | Erlaubt es Benutzern, Befehlspräfixe für alle Codex-Sitzungen und -Projekte dauerhaft zu genehmigen. Das gilt auch für Befehle mit zusätzlichen Argumenten.                          | Es werden nur vorübergehende Codex-Genehmigungen angeboten.                                                 |
| `command_path(path)`             | Verwendet diese ausführbare Datei für `byoa`. Der Pfad muss absolut sein. Es findet keine weitere Suche statt.                                                                       | Das Plugin [sucht nach `byoa`](#search).                                                                    |
| `agent_path(agent, path)`        | Verwendet diese ausführbare Datei für einen bestimmten Agenten. `agent` ist `Agent::Codex`, `ClaudeCode`, `Grok`, `Antigravity` oder `OpenCode`.                                     | `byoa` [sucht nach dem Agenten](/de/guide/byoa/agents#search).                                              |

**Warnung:** Ein zugelassenes Verzeichnis ist keine Sandbox. Es schränkt nur ein, wo eine Ausführung starten kann. Der Agent kann auf alle Dateien zugreifen, auf die der Benutzer Zugriff hat.

Liefern Sie für jede Tauri-Verbindung eine Version von `byoa` mit, die die Richtlinie für dauerhafte Codex-Regeln unterstützt. Das Plugin übergibt standardmäßig `--deny-codex-persistent-rules`. Wenn Sie `allow_codex_persistent_rules()` aufrufen, übergibt es `--allow-codex-persistent-rules`. Eine ältere ausführbare Datei wird beendet, bevor sie Anfragen verarbeitet.

### Den Benutzer das Verzeichnis auswählen lassen

Lassen Sie das Verzeichnis im Rust-Code auswählen. Wenn die Webinhalte einen Pfad an Ihren eigenen Befehl senden könnten, könnten sie jedes beliebige Verzeichnis zulassen.

Dieses Beispiel verwendet das Dialog-Plugin (`tauri-plugin-dialog = { version = "=3.0.0-alpha.4", default-features = false, features = ["xdg-portal"] }`):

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

Eine neue Richtlinie hat keine Auswirkungen auf eine bestehende Verbindung. Öffnen Sie eine neue Verbindung, wenn sich das Verzeichnis ändert. Verwenden Sie in React das Verzeichnis als `key` des Providers:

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

React entfernt dann den alten Provider, wodurch dessen Ausführungen gestoppt werden und seine Verbindung geschlossen wird. Der neue Provider stellt die Verbindung mit der neuen Richtlinie her.

## Berechtigungen

Die Webinhalte benötigen die Berechtigung `byoa:default`. Fügen Sie sie einer Capability in `src-tauri/capabilities/` hinzu, beispielsweise `desktop.json`:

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

`byoa:default` enthält `byoa:allow-connect`, `byoa:allow-send` und `byoa:allow-close`. BYOA benötigt alle drei Berechtigungen. `opener:default` ist für die Anmeldeseite vorgesehen, die Sie mit dem Opener-Plugin öffnen.

**Warnung:** Erteilen Sie `byoa:default` nur Fenstern, die Inhalte Ihrer eigenen Anwendung laden. Ein Fenster mit externen Inhalten könnte Ausführungen in den zugelassenen Verzeichnissen starten und die Berechtigungsanfragen selbst beantworten.

Wenn Ihre Anwendung eine Content Security Policy verwendet, erlauben Sie die Verbindung zum Rust-Code:

```json
{
  "app": {
    "security": {
      "csp": "default-src 'self'; connect-src 'self' ipc: http://ipc.localhost"
    }
  }
}
```

## Suche nach byoa {#search}

Ohne `command_path` verwendet das Plugin das erste `byoa`, das es in der folgenden Reihenfolge findet:

1. Die Verzeichnisse mit absoluten Pfaden in `PATH`.
2. `~/.local/bin` und `~/go/bin`.
3. Unter macOS und Linux: `/opt/homebrew/bin`, `/usr/local/bin` und `/home/linuxbrew/.linuxbrew/bin`. Unter Windows: `%LOCALAPPDATA%\Microsoft\WinGet\Links`.

Für ein Release sollten Sie [`byoa` mit Ihrer Anwendung ausliefern](/de/guide/byoa/distribution) und `command_path` festlegen. Ihre Anwendung verwendet dann immer die Version, die Sie getestet haben.

## Lebenszyklus einer Verbindung

- Jede Verbindung hat einen eigenen `byoa`-Prozess. Die Verbindung gehört dem Webview, das sie geöffnet hat, und kann von keinem anderen Webview verwendet werden.
- `ByoaProvider` öffnet eine Verbindung und schließt sie, wenn React den Provider entfernt.
- Eine Verbindung wird auch geschlossen, wenn das Webview eine andere Seite lädt, wenn sein Fenster geschlossen wird oder wenn die Anwendung beendet wird.
- Wenn eine Verbindung geschlossen wird, bricht `byoa` seine Ausführungen und Anmeldevorgänge ab, stoppt die Agenten und beendet sich. Beendet sich der Prozess nicht innerhalb von 30 Sekunden, erzwingt das Plugin seine Beendigung. Nach dem Beenden der Anwendung beendet sich `byoa` innerhalb von 25 Sekunden selbst.
- Wenn `byoa` unerwartet beendet wird, schlagen die aktiven Ausführungen fehl und die React-Komponenten zeigen **BYOA stopped** an. **Check again** öffnet eine neue Verbindung. BYOA wiederholt eine Ausführung niemals von selbst.

## Protokolle {#logs}

Das Plugin verwendet die Crate `tracing` für die Protokollierung. Um das Protokoll anzuzeigen, richten Sie am Anfang von `run` einen Subscriber ein:

```rust
tracing_subscriber::fmt().init();
```

Fügen Sie `tracing-subscriber = "0.3"` zu den Abhängigkeiten hinzu. Die Ereignisse sind `byoa_command_not_found`, `byoa_start_failed`, `byoa_started`, `byoa_ended` und `byoa_killed`. Das Plugin schreibt außerdem jede Protokollzeile von `byoa` in sein Protokoll. Das Protokoll enthält niemals Prompts, Antworten, Befehle, Pfade oder Zugangsdaten.

## Plugin ohne React verwenden

`createTauriTransport()` gibt einen `Transport` aus dem Paket `@delino/byoa-protocol` zurück. Sie können ihn mit Ihrem eigenen Client verwenden. Siehe [Protokoll und Transporte](/de/guide/byoa/protocol).

## Nächste Schritte

- [Ihre Anwendung ausliefern](/de/guide/byoa/distribution) zeigt, wie Sie `byoa` zu Ihren Installationsprogrammen hinzufügen.
- [React-Komponenten](/de/guide/byoa/react-components) beschreibt die Benutzeroberfläche.
