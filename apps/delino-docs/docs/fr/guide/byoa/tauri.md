# Intégration à Tauri

Le plugin Rust `tauri-plugin-byoa` lance la commande `byoa` pour une fenêtre et transmet les messages entre la commande et le contenu web. Le code Rust de votre application définit la politique. Le contenu web ne peut pas la modifier.

Pour créer une première application complète, consultez le [Démarrage rapide](/fr/guide/byoa/quickstart).

## Versions

| Paquet                                   | Version                    |
| ---------------------------------------- | -------------------------- |
| `tauri`                                  | exactement `3.0.0-alpha.7` |
| `tauri-build`                            | `3.0.0-alpha.5`            |
| `tauri-runtime-wry` (webview du système) | `3.0.0-alpha.7`            |
| `tauri-runtime-cef` (Chromium)           | `3.0.0-alpha.8`            |
| `@tauri-apps/api`                        | exactement `3.0.0-alpha.4` |
| `@tauri-apps/cli`                        | `3.0.0-alpha.7`            |
| Rust                                     | 1.95 ou version ultérieure |

Le plugin ne prend pas en charge Tauri 2. Les versions sont fixées précisément, car l’interface de Tauri 3 peut changer d’une version alpha à l’autre. Avant de mettre à jour Tauri, recherchez une version de BYOA qui prend en charge la nouvelle version.

## Ajouter la dépendance

La crate n’est pas disponible sur crates.io. Utilisez une dépendance Git avec un tag de version dans `src-tauri/Cargo.toml` :

```toml
[dependencies]
tauri = "=3.0.0-alpha.7"

[target.'cfg(not(any(target_os = "android", target_os = "ios")))'.dependencies]
tauri-plugin-byoa = { git = "https://github.com/delinoio/mono", tag = "byoa@0.2.6" }
```

- La première compilation télécharge l’intégralité du dépôt `delinoio/mono`, mais Cargo ne compile que le plugin et ses dépendances.
- `Cargo.lock` enregistre le commit exact. Versionnez ce fichier avec votre code.
- Pour utiliser un commit plutôt qu’un tag, remplacez `tag` par `rev = "768da4eb3ddd978bdd4bb7fbdc9cc5e330fa6ddd"`. Il s’agit du commit correspondant à `byoa@0.2.6`.
- La version de la crate est `0.0.0`. Le tag indique quelle version publiée vous utilisez.

Installez le paquet npm pour le contenu web :

```sh
npm install --save-exact @tauri-apps/api@3.0.0-alpha.4
npm install @delino/byoa-tauri @delino/byoa-react
```

## Définir la politique {#set-the-policy}

`tauri_plugin_byoa::init` reçoit une fonction qui renvoie un objet `Policy`. Le plugin appelle cette fonction à chaque nouvelle connexion, ce qui lui permet d’utiliser l’état actuel de votre application.

| Méthode                          | Effet                                                                                                                                                                                        | Par défaut                                                                                      |
| -------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| `allow_directory(path)`          | Autorise les exécutions dans ce répertoire et ses sous-répertoires. Le chemin doit être absolu et le répertoire doit exister. Vous pouvez appeler cette méthode plusieurs fois.              | Aucune exécution ne peut démarrer. L’utilisateur peut toujours voir les agents et se connecter. |
| `allow_auto_approve()`           | Autorise les exécutions au cours desquelles l’agent agit sans poser de questions.                                                                                                            | Une telle exécution échoue avec l’erreur `AUTO_APPROVE_NOT_ALLOWED`.                            |
| `allow_codex_persistent_rules()` | Permet aux utilisateurs d’autoriser définitivement des préfixes de commandes pour toutes les sessions et tous les projets Codex, y compris les commandes avec des arguments supplémentaires. | Seules les autorisations temporaires de Codex sont proposées.                                   |
| `command_path(path)`             | Utilise cet exécutable `byoa`. Le chemin doit être absolu. Aucune autre recherche n’est effectuée.                                                                                           | Le plugin [recherche `byoa`](#search).                                                          |
| `agent_path(agent, path)`        | Utilise cet exécutable pour un agent donné. `agent` vaut `Agent::Codex`, `ClaudeCode`, `Grok`, `Antigravity` ou `OpenCode`.                                                                  | `byoa` [recherche l’agent](/fr/guide/byoa/agents#search).                                       |

**Avertissement :** Un répertoire autorisé n’est pas un bac à sable. Il limite uniquement les emplacements où une exécution peut démarrer. L’agent peut accéder à tous les fichiers auxquels l’utilisateur a accès.

Distribuez une version de `byoa` qui prend en charge la politique des règles permanentes de Codex pour chaque connexion Tauri. Le plugin transmet `--deny-codex-persistent-rules` par défaut. Lorsque vous appelez `allow_codex_persistent_rules()`, il transmet `--allow-codex-persistent-rules`. Un ancien exécutable s’arrête avant de traiter les requêtes.

### Laisser l’utilisateur sélectionner le répertoire

Gérez la sélection du répertoire dans le code Rust. Si le contenu web pouvait envoyer un chemin à votre propre commande, il pourrait autoriser n’importe quel répertoire.

Cet exemple utilise le plugin de boîtes de dialogue (`tauri-plugin-dialog = { version = "=3.0.0-alpha.4", default-features = false, features = ["xdg-portal"] }`) :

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

Une nouvelle politique n’a aucun effet sur une connexion déjà ouverte. Ouvrez une nouvelle connexion lorsque le répertoire change. Dans React, utilisez le répertoire comme `key` du fournisseur :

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

React supprime alors l’ancien fournisseur, ce qui arrête ses exécutions et ferme sa connexion, puis le nouveau fournisseur se connecte avec la nouvelle politique.

## Autorisations

Le contenu web a besoin de l’autorisation `byoa:default`. Ajoutez-la à une capacité dans `src-tauri/capabilities/`, par exemple dans `desktop.json` :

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

`byoa:default` comprend `byoa:allow-connect`, `byoa:allow-send` et `byoa:allow-close`. BYOA a besoin de ces trois autorisations. `opener:default` sert à ouvrir la page de connexion avec le plugin opener.

**Avertissement :** N’accordez `byoa:default` qu’aux fenêtres qui chargent le contenu de votre propre application. Une fenêtre qui affiche du contenu distant pourrait lancer des exécutions dans les répertoires autorisés et répondre elle-même aux demandes d’autorisation.

Si votre application dispose d’une politique de sécurité du contenu, autorisez la connexion au code Rust :

```json
{
  "app": {
    "security": {
      "csp": "default-src 'self'; connect-src 'self' ipc: http://ipc.localhost"
    }
  }
}
```

## Recherche de byoa {#search}

Sans `command_path`, le plugin utilise le premier exécutable `byoa` trouvé dans l’ordre suivant :

1. Les répertoires dont le chemin est absolu dans `PATH`.
2. `~/.local/bin` et `~/go/bin`.
3. Sous macOS et Linux : `/opt/homebrew/bin`, `/usr/local/bin` et `/home/linuxbrew/.linuxbrew/bin`. Sous Windows : `%LOCALAPPDATA%\Microsoft\WinGet\Links`.

Pour une version destinée à la distribution, [livrez `byoa` avec votre application](/fr/guide/byoa/distribution) et définissez `command_path`. Votre application utilisera ainsi toujours la version que vous avez testée.

## Cycle de vie d’une connexion

- Chaque connexion dispose de son propre processus `byoa`. Elle appartient à la webview qui l’a ouverte et aucune autre webview ne peut l’utiliser.
- `ByoaProvider` ouvre une seule connexion et la ferme lorsque React supprime le fournisseur.
- Une connexion se ferme également lorsque la webview charge une autre page, lorsque sa fenêtre se ferme et lorsque l’application se termine.
- Lorsqu’une connexion se ferme, `byoa` annule ses exécutions et ses procédures de connexion, arrête les agents et se termine. S’il ne se termine pas dans les 30 secondes, le plugin force son arrêt. Après la fermeture de l’application, `byoa` s’arrête de lui-même en 25 secondes au maximum.
- Lorsque `byoa` se termine de manière inattendue, les exécutions en cours échouent et les composants React affichent **BYOA stopped**. **Check again** ouvre une nouvelle connexion. BYOA ne relance jamais une exécution de sa propre initiative.

## Journaux {#logs}

Le plugin utilise la crate `tracing` pour écrire dans son journal. Pour le consulter, installez un abonné au début de `run` :

```rust
tracing_subscriber::fmt().init();
```

Ajoutez `tracing-subscriber = "0.3"` aux dépendances. Les événements sont `byoa_command_not_found`, `byoa_start_failed`, `byoa_started`, `byoa_ended` et `byoa_killed`. Le plugin consigne également chaque ligne du journal de `byoa`. Le journal ne contient jamais d’invite, de réponse, de commande, de chemin ni d’identifiant.

## Utiliser le plugin sans React

`createTauriTransport()` renvoie un objet `Transport` du paquet `@delino/byoa-protocol`. Vous pouvez l’utiliser avec votre propre client. Consultez [Protocole et transports](/fr/guide/byoa/protocol).

## Étapes suivantes

- [Distribuer votre application](/fr/guide/byoa/distribution) explique comment ajouter `byoa` à vos programmes d’installation.
- [Composants React](/fr/guide/byoa/react-components) décrit l’interface.
