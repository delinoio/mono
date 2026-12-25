# Ligne de commande

La commande `byoa` permet d’afficher les agents de programmation installés sur votre machine, de vous y connecter et de les exécuter. Cette page concerne l’utilisation dans un terminal. Pour utiliser `byoa` dans une application, consultez [Intégration à Tauri](/fr/guide/byoa/tauri).

## Installation

Téléchargez l’exécutable pour votre plateforme depuis la [version `byoa@0.1.0`](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0). Il n’existe aucun paquet pour Homebrew, npm ou tout autre gestionnaire de paquets.

| Plateforme        | Fichier                  |
| ----------------- | ------------------------ |
| Linux, `amd64`    | `byoa-linux-amd64`       |
| Linux, `arm64`    | `byoa-linux-arm64`       |
| macOS, Intel      | `byoa-darwin-amd64`      |
| macOS, puce Apple | `byoa-darwin-arm64`      |
| Windows, `amd64`  | `byoa-windows-amd64.exe` |
| Windows, `arm64`  | `byoa-windows-arm64.exe` |

Sous macOS ou Linux :

1. Téléchargez le fichier et `SHA256SUMS`. Cet exemple concerne Linux sur `amd64` :

   ```sh
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-linux-amd64
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/SHA256SUMS
   ```

2. Vérifiez le téléchargement. Sous Linux :

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

   Sous macOS :

   ```sh
   shasum -a 256 --check --ignore-missing SHA256SUMS
   ```

   La commande affiche le nom du fichier suivi de `OK`.

3. Installez le fichier dans un répertoire de votre `PATH` :

   ```sh
   mkdir -p ~/.local/bin
   install -m 0755 byoa-linux-amd64 ~/.local/bin/byoa
   ```

4. Vérifiez l’installation :

   ```sh
   byoa version
   ```

   La commande affiche `0.1.0`.

Sous Windows, renommez le fichier en `byoa.exe` et déplacez-le dans un répertoire de votre `PATH`. Les fichiers pour macOS sont signés et notariés. Les fichiers pour Windows ne sont pas signés. Windows peut donc afficher un avertissement avant le premier lancement.

Pour mettre à jour `byoa`, remplacez le fichier par celui d’une version plus récente. Pour le désinstaller, supprimez le fichier. `byoa` ne stocke ni paramètres ni données.

## Afficher vos agents

```sh
byoa status
```

La sortie comporte une ligne par agent pris en charge :

```text
AGENT        VERSION  STATE
codex        0.179.0  ready (user@example.com, plus)
claude-code  2.1.352  logged out, run: claude auth login
grok         1.0.116  ready (API key)
antigravity  -        not installed
opencode     1.19.6   ready
```

| État                                | Signification et marche à suivre                                                                                                        |
| ----------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| `ready`                             | Vous pouvez exécuter l’agent. Le compte, le forfait ou la mention `API key` s’affichent à la suite si l’agent fournit ces informations. |
| `logged out`                        | Connectez-vous avec `byoa login` ou avec la commande indiquée sur la ligne.                                                             |
| `not installed`                     | `byoa` n’a pas trouvé le programme. [Installez l’agent](/fr/guide/byoa/agents#install).                                                 |
| `too old, needs <version> or later` | Mettez l’agent à jour.                                                                                                                  |
| `login state unknown`               | L’agent n’a pas répondu. Lancez-le directement pour en connaître la raison.                                                             |

OpenCode est toujours à l’état `ready`, car il propose des modèles qui ne nécessitent pas de connexion.

Dans un script, utilisez `byoa status --json`. Cette commande affiche un seul objet JSON contenant les [champs du protocole](/fr/guide/byoa/protocol#agent-status).

## Se connecter

`byoa` lance la procédure de connexion de l’agent. L’agent stocke les informations d’identification et `byoa` ne les lit jamais.

```sh
byoa login codex
byoa login --device-code codex
byoa login grok
byoa login antigravity
```

- Pour Codex, la commande affiche l’adresse d’une page. Ouvrez-la et terminez la connexion sur cette machine. Avec `--device-code`, la commande affiche l’adresse d’une page et un code. Vous pouvez alors utiliser un navigateur sur une autre machine.
- Pour Grok, la connexion utilise toujours un code.
- Pour Antigravity, l’agent ouvre votre navigateur. La commande affiche également l’adresse de la page.
- Pour Claude Code et OpenCode, `byoa` ne peut pas lancer la procédure de connexion. Il affiche la commande de l’agent : `claude auth login` ou `opencode auth login`.

La commande attend que vous ayez terminé la connexion, puis affiche, par exemple, `Codex is logged in.` Pour l’interrompre, appuyez sur Ctrl+C.

Pour vous déconnecter de Codex, Grok ou Antigravity :

```sh
byoa logout codex
```

**Avertissement :** La déconnexion concerne l’agent installé, pas seulement `byoa`. L’agent est alors déconnecté dans votre terminal et dans toutes les autres applications.

## Exécuter une requête {#run-a-prompt}

Accédez au répertoire de votre projet et passez la requête en argument :

```sh
cd ~/projects/my-app
byoa run --agent claude-code "Run the tests and explain the failures"
```

Sans `--agent`, `byoa` utilise Codex. La réponse est envoyée à la sortie standard (stdout). Les actions, les questions et l’identifiant de session sont envoyés à la sortie d’erreur standard (stderr) :

```text
Claude Code, claude-sonnet
I will run the tests.
Run: npm test
Claude Code asks for permission: npm test
Reason: This command requires approval
  1) Allow once
  2) Always allow this action in this run
  3) Reject
Select an option: 1
All tests pass.
Session: 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10
```

Saisissez le numéro d’une option et appuyez sur Entrée. Les options sont proposées par l’agent et peuvent varier.

Pour interrompre l’exécution, appuyez sur Ctrl+C. Les modifications déjà apportées par l’agent à vos fichiers sont conservées.

### Poursuivre une conversation

Indiquez l’identifiant de session de l’exécution précédente. Utilisez le même agent et le même répertoire :

```sh
byoa run --agent claude-code --session 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10 "Now fix the first failure"
```

Chaque exécution utilise le modèle par défaut de l’agent, sauf si vous ajoutez `--model`. Elle ne reprend pas le modèle de l’exécution précédente.

### Utilisation dans un script

Pour lire la requête depuis un fichier ou un tube, utilisez `-` à la place de la requête :

```sh
byoa run --dir ~/projects/my-app - < prompt.txt > answer.txt
```

`byoa` ne peut pas poser de question lorsque l’entrée standard (stdin) ou la sortie d’erreur standard (stderr) n’est pas reliée à un terminal, ou lorsque l’entrée standard contient la requête. Il rejette alors chaque demande d’autorisation et affiche :

```text
Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.
```

Une exécution peut tout de même se terminer avec le code de sortie 0 après le rejet d’une action, car l’agent peut continuer sans l’effectuer. Vérifiez la réponse.

Pour laisser l’agent agir sans poser de questions, ajoutez `--auto-approve`.

**Avertissement :** Avec `--auto-approve`, l’agent peut exécuter toutes les commandes et modifier tous les fichiers auxquels votre compte utilisateur a accès. Pour Codex, cette option désactive également son bac à sable. Ne l’utilisez que dans une machine virtuelle ou un conteneur ne contenant aucune donnée importante.

Une exécution se termine avec le code de sortie 1 en cas d’échec, lorsque le modèle refuse la requête ou lorsque l’agent s’arrête après avoir atteint sa propre limite. Consultez [tous les codes de sortie](/fr/guide/byoa/command-reference#exit-codes).

## Étapes suivantes

- [Agents pris en charge](/fr/guide/byoa/agents) décrit les différences entre les agents.
- [Référence des commandes](/fr/guide/byoa/command-reference) répertorie toutes les options.
