# Démarrage rapide

Créez une petite application Tauri qui répertorie les agents de programmation installés sur votre machine, vous permet de vous y connecter et exécute une instruction. Vous n’avez pas besoin de compte Delino.

## Avant de commencer

- Installez [Rust](https://rustup.rs) 1.95 ou version ultérieure, Node.js 24 ou version ultérieure et les [paquets système requis par Tauri](https://v2.tauri.app/start/prerequisites/).
- Installez l’un des [agents pris en charge](/fr/guide/byoa/agents), par exemple Codex ou Claude Code, et connectez-vous à celui-ci.

Les commandes shell de cette page sont destinées à macOS et à Linux. Sous Windows, les paquets, les versions et le contenu des fichiers sont identiques.

Le plugin prend uniquement en charge Tauri `3.0.0-alpha.6`. Utilisez les versions exactes indiquées sur cette page. Avec une autre version, Cargo ne peut pas résoudre les dépendances.

## 1. Créer l’application

1. Créez un projet React :

   ```sh
   npm create vite@latest my-app -- --template react-ts --no-interactive
   cd my-app
   npm install
   ```

2. Ajoutez Tauri :

   ```sh
   npm install --save-dev --save-exact @tauri-apps/cli@3.0.0-alpha.6
   npx tauri init --ci --app-name my-app --window-title "My app" \
     --frontend-dist ../dist --dev-url http://localhost:5173 \
     --before-dev-command "npm run dev" --before-build-command "npm run build"
   ```

   Vous disposez maintenant du répertoire `src-tauri`, qui contient la partie Rust de l’application.

## 2. Ajouter les paquets

1. Installez les paquets npm :

   ```sh
   npm install --save-exact @tauri-apps/api@3.0.0-alpha.3 @tauri-apps/plugin-opener@3.0.0-alpha.3
   npm install @delino/byoa-react @delino/byoa-tauri
   ```

2. Dans `src-tauri/Cargo.toml`, remplacez les sections `[build-dependencies]` et `[dependencies]` :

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

   Le plugin n’est pas disponible sur crates.io. Cargo le récupère donc depuis Git.

## 3. Ajouter la commande byoa

L’application contient son propre exécutable `byoa`, de sorte que vos utilisateurs n’ont pas à l’installer. Tauri appelle ce type de programme un « sidecar ». Son nom de fichier doit se terminer par la cible Rust.

1. Identifiez votre cible Rust :

   ```sh
   rustc --print host-tuple
   ```

2. Téléchargez le fichier correspondant à votre plateforme. Cet exemple concerne un Mac équipé d’une puce Apple :

   ```sh
   mkdir -p src-tauri/binaries
   curl -fL -o src-tauri/binaries/my-app-byoa-aarch64-apple-darwin \
     https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-darwin-arm64
   chmod +x src-tauri/binaries/my-app-byoa-aarch64-apple-darwin
   ```

   Pour une autre plateforme, utilisez [le fichier et la cible correspondant à votre plateforme](/fr/guide/byoa/distribution#files).

3. Dans `src-tauri/tauri.conf.json`, définissez votre propre `identifier` et ajoutez `externalBin` à l’objet `bundle` :

   ```json
   {
     "identifier": "com.example.my-app",
     "bundle": {
       "externalBin": ["binaries/my-app-byoa"]
     }
   }
   ```

   Conservez les autres clés du fichier.

## 4. Enregistrer le plugin

Remplacez le contenu de `src-tauri/src/lib.rs`. La politique n’autorise les exécutions que dans le répertoire `byoa-demo` de votre répertoire personnel :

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

Autorisez ensuite la fenêtre à utiliser les deux plugins. Dans `src-tauri/capabilities/default.json`, modifiez `permissions` :

```json
{
  "permissions": ["core:default", "opener:default", "byoa:default"]
}
```

Conservez les autres clés du fichier.

## 5. Ajouter l’interface

Supprimez le contenu de `src/index.css`. Les styles du modèle de projet modifient également les composants BYOA.

Remplacez ensuite le contenu de `src/App.tsx` :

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

## 6. Exécuter l’application

1. Créez le répertoire de l’agent. Ce répertoire doit exister avant le démarrage de l’application :

   ```sh
   mkdir -p ~/byoa-demo
   ```

2. Démarrez l’application. La première compilation prend quelques minutes, car Cargo télécharge et compile toutes les dépendances.

   ```sh
   npx tauri dev
   ```

3. La fenêtre affiche **Choisir un agent** ainsi que les cinq agents. Pour un agent prêt à l’emploi, elle affiche son forfait ou son compte. Pour les autres agents, elle indique l’étape suivante, par exemple **Configurer** ou **Se connecter**.
4. Sélectionnez un agent prêt à l’emploi. Le champ de saisie de l’instruction apparaît.
5. Saisissez `Create the file hello.txt with a short greeting` et sélectionnez **Exécuter**. L’état indique que l’agent démarre, puis qu’il est en train de travailler.
6. Lorsque l’agent souhaite modifier le fichier, une demande d’autorisation affiche le chemin et la modification. Sélectionnez **Autoriser une fois**. Les options exactes dépendent de l’agent.
7. L’état passe à **Terminé**. Le fichier se trouve dans `~/byoa-demo`.

**Attention :** l’exécution utilise le forfait ou la clé API de l’agent que vous avez sélectionné. Le répertoire n’est pas un bac à sable : l’agent travaille avec vos droits d’accès.

Si la fenêtre affiche **BYOA n’est pas installé** ou **BYOA s’est arrêté**, consultez la page [Dépannage](/fr/guide/byoa/troubleshooting).

## Étapes suivantes

- [Intégration à Tauri](/fr/guide/byoa/tauri) permet à l’utilisateur de sélectionner le répertoire.
- [Exécutions et autorisations](/fr/guide/byoa/runs) décrit les sessions, l’annulation et les demandes d’autorisation.
- [Distribuer votre application](/fr/guide/byoa/distribution) vous explique comment préparer les programmes d’installation.
