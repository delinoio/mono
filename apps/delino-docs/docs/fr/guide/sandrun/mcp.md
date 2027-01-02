# Serveur MCP

La CLI Delino intègre un serveur MCP (Model Context Protocol). Grâce à lui, un agent de programmation sur votre ordinateur peut créer une [session de développement](/fr/guide/sandrun/dev-sessions), copier vos fichiers, puis compiler et tester votre projet sur un autre système. Par exemple, un agent sous Linux peut exécuter les tests macOS.

`delino mcp` s’exécute en tant que processus local de l’agent et utilise l’entrée et la sortie standard. Il n’ouvre aucun port réseau.

Les sessions de développement SandRun restent prises en charge à des fins de compatibilité. Pour les nouveaux flux de travail de développement, utilisez directement les [bacs à sable OwnSand](/fr/guide/ownsand/sandboxes), les [sessions SandCrew](/fr/guide/sandcrew) ou les [flux de travail SandFlow](/fr/guide/sandflow).

Remplacez les anciennes entrées de serveur par une seule entrée `delino`. Limitez l’accès avec `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` ou `--service sandrun`. Par défaut, la passerelle est en lecture seule et chaque service Sand est activé quand vous sélectionnez une organisation.

Le client affiche deux outils. Passez une fonction JavaScript dans `code` à `search` pour rechercher des opérations ou à `execute` pour les appeler. Chaque script s’exécute dans un nouveau bac à sable. Envoyez séparément les modifications qui nécessitent une approbation.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => (await call('list_profiles')).profiles.map(p => p.name)"}}
```

## Avant de commencer

1. Installez la CLI et créez une clé API personnelle, comme expliqué dans le [guide de démarrage rapide](/fr/guide/sandrun/quickstart).
2. Vérifiez que `delino sandrun session profiles` affiche un profil qui contient les outils de votre projet.
3. Définissez `SANDRUN_API_KEY` dans le terminal depuis lequel vous lancez l’agent. Sous Bash :

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   ```

   Le [guide de démarrage rapide](/fr/guide/sandrun/quickstart) présente les commandes pour zsh et PowerShell.

N’inscrivez pas la clé dans un fichier de configuration que vous comptez committer.

## Configurer Claude Code

Créez le fichier `.mcp.json` à la racine du projet. Claude Code remplace `${SANDRUN_API_KEY}` par la valeur de la variable dans son environnement. Vous pouvez donc committer ce fichier.

```json
{
  "mcpServers": {
    "delino": {
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${SANDRUN_API_KEY}" }
    }
  }
}
```

Lancez Claude Code et approuvez le serveur. La commande `/mcp` affiche son état.

## Configurer Codex

Ajoutez cette table à `~/.codex/config.toml` ou à `.codex/config.toml` dans le projet. Avec `env_vars`, Codex transmet la variable au serveur.

```toml
[mcp_servers.delino]
command = "delino"
args = ["mcp", "--org", "<organization-id>"]
env_vars = ["SANDRUN_API_KEY"]
```

Par défaut, Codex interrompt les appels d’outils au bout de 60 secondes. Les outils SandRun répondent en 50 secondes au maximum. Vous n’avez donc pas besoin de modifier `tool_timeout_sec`. Dans Codex, la commande `/mcp` affiche l’état du serveur.

## Configurer Cursor

Créez `.cursor/mcp.json` dans le projet ou `~/.cursor/mcp.json` pour tous les projets :

```json
{
  "mcpServers": {
    "delino": {
      "type": "stdio",
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${env:SANDRUN_API_KEY}" }
    }
  }
}
```

Lancez Cursor depuis un terminal où la variable est définie ou définissez-la pour votre compte utilisateur.

## Configurer un autre agent

Tout client MCP capable de lancer des serveurs locaux peut utiliser SandRun. La commande est `delino mcp`. Si vous avez enregistré l’organisation avec `delino sandrun org use`, vous pouvez omettre `--org`.

Sous Windows, utilisez le chemin complet de `delino.exe` si l’agent ne trouve pas la commande.

## Options

| Option              | Effet                                                                                                                                                                                                                                            |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `--org <id>`        | Identifiant d’organisation pour les services Sand sélectionnés. Sans cette option, chaque service utilise sa propre variable d’organisation (`OWNSAND_ORG`, `SANDCREW_ORG`, `SANDFLOW_ORG` ou `SANDRUN_ORG`), puis son organisation enregistrée. |
| `--service <name>`  | Restreint le serveur à un seul service (`gateway`, `ownsand`, `sandcrew`, `sandflow` ou `sandrun`), ou à `all` (par défaut).                                                                                                                     |
| `--pass-env <name>` | Transmet une variable d’environnement du serveur à chaque commande d’une session SandRun. Vous pouvez utiliser cette option plusieurs fois.                                                                                                      |
| `--verbose`         | Écrit davantage de journaux sur la sortie d’erreur standard.                                                                                                                                                                                     |

Pour enregistrer automatiquement le serveur dans un client pris en charge, exécutez `delino mcp install claude-code`, `delino mcp install codex` ou `delino mcp install opencode`.

Utilisez `--pass-env` pour les secrets nécessaires à la compilation, par exemple `--pass-env NPM_TOKEN`. La variable doit aussi figurer dans l’environnement du serveur. Ajoutez-la donc à `env` ou à `env_vars` dans la configuration. L’agent ne peut pas sélectionner d’autres variables et les résultats des outils ne contiennent pas la valeur. Toutefois, si une commande affiche cette valeur, l’agent la voit.

## Outils

Tous les outils utilisent l’organisation du serveur. Un appel attend au maximum 50 secondes. Si l’opération prend plus de temps, elle se poursuit et l’agent en redemande l’état.

| Outil             | Arguments                                                                                                       | Résultat                                                                                                                     |
| ----------------- | --------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `list_profiles`   | —                                                                                                               | Les profils de session de développement : nom, système invité, ressources, chemin de l’espace de travail et limites de durée |
| `create_session`  | `profile`, `label`, `client_request_id` (les deux derniers sont facultatifs)                                    | L’identifiant et l’état de la session. L’outil n’attend pas.                                                                 |
| `wait_session`    | `session_id`, `wait_seconds` (facultatif)                                                                       | L’état de la session lorsqu’elle démarre ou se termine, ou à la fin du délai d’attente                                       |
| `list_sessions`   | `include_ended` (facultatif)                                                                                    | Vos propres sessions                                                                                                         |
| `get_session`     | `session_id`                                                                                                    | Une session                                                                                                                  |
| `delete_session`  | `session_id`                                                                                                    | L’état final                                                                                                                 |
| `sync`            | `session_id`, `local_path`, `force`, `wait_seconds` (les trois derniers sont facultatifs)                       | Le nombre de fichiers copiés, supprimés et ignorés, ou un `transfer_id`                                                      |
| `exec`            | `session_id`, `command`, `cwd`, `env`, `timeout_seconds`, `wait_seconds` (les quatre derniers sont facultatifs) | Le code de sortie et la sortie de la commande, ou `running: true` avec un `exec_id`                                          |
| `exec_output`     | `session_id`, `exec_id`, `stdout_offset`, `stderr_offset`, `wait_seconds` (facultatif)                          | La sortie à partir des positions indiquées et le code de sortie une fois la commande terminée                                |
| `download`        | `session_id`, `guest_path`, `local_path`, `wait_seconds` (facultatif)                                           | Le chemin local et le nombre de fichiers et d’octets, ou un `transfer_id`                                                    |
| `transfer_status` | `transfer_id`, `wait_seconds` (facultatif)                                                                      | La progression ou le résultat d’une opération `sync` ou `download`                                                           |

- `wait_seconds` est un nombre entier compris entre 0 et 50. La valeur par défaut est 50.
- `command` est une liste qui contient le programme et ses arguments, par exemple `["npm", "test"]`. Pour utiliser des tubes ou des variables, l’agent lance un interpréteur de commandes : `["sh", "-c", "npm test | tail"]`.
- `client_request_id` est un UUID v7. Lorsque l’agent répète `create_session` avec le même identifiant, le même profil et le même libellé, il obtient la première session au lieu d’en créer une seconde.
- `timeout_seconds` arrête la commande une fois ce délai écoulé. Par défaut, il n’y a pas de limite.
- `local_path` est relatif au répertoire dans lequel le serveur s’exécute, généralement la racine du projet. Si vous omettez l’argument, `sync` utilise ce répertoire.
- `exec` renvoie les 8 premiers Kio et les 24 derniers Kio de la nouvelle sortie. Le champ `omitted` indique les positions du reste de la sortie, que `exec_output` permet de lire.
- Une session n’exécute qu’un `sync` à la fois. Tant qu’il est actif, un autre appel à `sync` pour la même session échoue avec `failed_precondition`, même avec `force`. Le message d’erreur indique le `transfer_id` du `sync` actif, que l’agent peut transmettre à `transfer_status`.

Les règles et les limites applicables aux fichiers et aux commandes sont les mêmes que pour les [sessions de développement](/fr/guide/sandrun/dev-sessions).

## Exemple : corriger un test macOS depuis Linux

Vous adressez cette demande à l’agent sur votre ordinateur Linux :

```text
The test "keychain" fails on macOS. Use the sandrun tools with the profile macos-dev.
Fix the test, run it there until it passes, and delete the session at the end.
```

L’agent procède comme suit :

1. Il appelle `create_session` avec le profil `macos-dev`, puis `wait_session` jusqu’à ce que l’état soit `running`.
2. Il appelle `sync` pour copier vos fichiers de travail. Vous n’avez pas besoin de faire un commit au préalable.
3. Il appelle `exec` avec `["make", "test-keychain"]`. Le résultat montre l’échec du test :

   ```json
   {
     "exec_id": "01a2ab47-c970-7ae1-8fbe-cc6c3912e87e",
     "running": false,
     "exit_code": 2,
     "stdout": { "text": "FAIL keychain\n", "from": 0, "to": 14 },
     "stderr": { "text": "", "from": 0, "to": 0 },
     "next_stdout_offset": 14,
     "next_stderr_offset": 0
   }
   ```

4. Il modifie le code sur votre ordinateur, appelle de nouveau `sync` et relance le test. `sync` n’envoie que les fichiers modifiés.
5. Il utilise `download` pour copier un résultat si vous en avez besoin.
6. Il appelle `delete_session` une fois le test réussi.

Si vous utilisez souvent cette procédure, décrivez-la dans le fichier d’instructions du projet, par exemple `CLAUDE.md` ou `AGENTS.md`. Indiquez le nom du profil et les commandes, et demandez à l’agent de supprimer la session.

## Lorsque l’agent s’arrête

Les sessions de développement ne dépendent pas du serveur MCP. Si l’agent ou son serveur s’arrête, la session se poursuit jusqu’à ce que quelqu’un la supprime ou qu’une limite de durée y mette fin. Dans une nouvelle conversation, l’agent peut la retrouver avec `list_sessions`. Le serveur MCP ne propose aucun outil pour mettre une session en pause ou la reprendre. Utilisez la [CLI](/fr/guide/sandrun/cli) ou la console.

Toute opération `sync` ou `download` encore en cours s’arrête en même temps que le serveur. Le prochain appel à `sync` envoie les fichiers manquants.

## Sécurité

- L’agent agit en votre nom dans l’organisation, mais uniquement pour les sessions de développement. Il ne peut pas modifier les profils, les membres ni les intégrations.
- L’agent peut envoyer tous les fichiers sélectionnés par `sync` et enregistrer les téléchargements à tout emplacement local où votre compte utilisateur dispose de droits d’écriture.
- Créez une clé API distincte pour chaque ordinateur ou agent et définissez une date d’expiration. Vous pourrez ainsi révoquer une clé sans affecter les autres.

## Étapes suivantes

- [Sessions de développement](/fr/guide/sandrun/dev-sessions)
- [Dépannage](/fr/guide/sandrun/troubleshooting)
