# Référence de la CLI

La commande `delino sandrun` permet d’utiliser des sessions de développement depuis un terminal ou un script. La CLI Delino intègre également le [serveur MCP](/fr/guide/sandrun/mcp) pour les agents de programmation.

## Installation et mise à jour

Téléchargez le fichier correspondant à votre système depuis la [page des versions de la CLI Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true). Il contient également les commandes [OwnSand](/fr/guide/ownsand/cli), [SandCrew](/fr/guide/sandcrew) et [SandFlow](/fr/guide/sandflow).

| Système | Fichiers                                               |
| ------- | ------------------------------------------------------ |
| Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
| macOS   | `delino-darwin-amd64`, `delino-darwin-arm64`           |
| Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

Chaque version contient également un fichier `SHA256SUMS`. Sous Linux, vérifiez le téléchargement dans le même répertoire :

```sh
sha256sum --ignore-missing -c SHA256SUMS
```

Sous macOS, utilisez `shasum -a 256 --ignore-missing -c SHA256SUMS`.

Installez ensuite le fichier. Sous Linux et macOS :

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
```

La CLI ne se met pas à jour automatiquement. Pour la mettre à jour, installez le fichier d’une version plus récente. Pour la désinstaller, supprimez le fichier et le répertoire de configuration.

## Authentification

La CLI nécessite une [clé API personnelle](/fr/guide/sandrun/organization) dans la variable d’environnement `SANDRUN_API_KEY`. Aucune option ne permet de fournir la clé, car les autres utilisateurs de l’ordinateur peuvent lire les lignes de commande.

Une clé API personnelle ne fonctionne qu’avec `delino sandrun session` et `delino mcp`. Toutes les autres commandes qui lisent ou modifient des données nécessitent une connexion avec `delino login`. Cette connexion nécessite un identifiant d’application que Delino ne publie pas dans cette version. Par conséquent, `delino login` s’arrête avec l’erreur suivante :

```text
error: logto: the tenant endpoint and the application ID are required (DELINO_LOGTO_ENDPOINT and DELINO_LOGTO_APP_ID)
```

Utilisez la [console](https://console.delino.io/products/sandrun) pour ces tâches :

| Commandes                     | Page de la console                                          |
| ----------------------------- | ----------------------------------------------------------- |
| `org list`                    | Le sélecteur d’organisation et **Paramètres** → **Membres** |
| `org-settings`                | **SandRun** → **Paramètres**                                |
| `github`                      | **Intégrations**                                            |
| `profile`                     | **Profils d’exécuteur**                                     |
| `request`, `runner`, `status` | **Demandes**, **Exécuteurs**, **Vue d’ensemble**            |
| `api-key`                     | **Clés API**                                                |

## Sélectionner l’organisation

Copiez l’ID de l’organisation dans **OwnSand** → **Paramètres**. SandRun utilise le même ID. Le nom dans l’URL ne correspond pas à l’ID.

La CLI utilise la première valeur disponible parmi les suivantes :

1. l’option `--org <organization-id>`
2. la variable d’environnement `SANDRUN_ORG`
3. l’identifiant enregistré par `delino sandrun org use <organization-id>`

Avec une clé API, utilisez l’organisation dans laquelle vous avez créé la clé. Pour toute autre organisation, la CLI affiche `not_found: organization not found`.

## Options globales

| Option                | Effet                                                                                      |
| --------------------- | ------------------------------------------------------------------------------------------ |
| `--org <id>`          | Sélectionne l’organisation.                                                                |
| `--output text\|json` | Sélectionne le format de sortie. La valeur par défaut est `text`.                          |
| `--no-color`          | Désactive les couleurs.                                                                    |
| `--verbose`           | Écrit les journaux de débogage sur la sortie d’erreur standard.                            |
| `--api-url <url>`     | Utilise une autre adresse d’API. L’adresse par défaut est `https://sandrun.api.delino.io`. |

Vous pouvez placer les options globales avant ou après la commande. Pour les commandes comportant un séparateur `--`, placez-les avant celui-ci.

## Commandes de session

| Commande                                                                    | Fonction                                                                                          |
| --------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| `delino sandrun session profiles`                                           | Liste les profils d’exécuteur pour les sessions de développement.                                 |
| `delino sandrun session create [flags] <profile-name>`                      | Crée une session et affiche ses informations.                                                     |
| `delino sandrun session wait [flags] <session-id>`                          | Attend que la session démarre ou se termine.                                                      |
| `delino sandrun session list [flags]`                                       | Liste vos sessions qui ne sont pas terminées.                                                     |
| `delino sandrun session get <session-id>`                                   | Affiche les informations d’une session.                                                           |
| `delino sandrun session sync [flags] <session-id> [<local-dir>]`            | Copie un arbre de travail Git dans l’espace de travail. Par défaut, utilise le répertoire actuel. |
| `delino sandrun session exec [flags] <session-id> -- <command> [arguments]` | Exécute une commande.                                                                             |
| `delino sandrun session attach [flags] <session-id> <exec-id>`              | Affiche la sortie et le résultat d’une commande lancée avec `exec`.                               |
| `delino sandrun session download <session-id> <guest-path> <local-path>`    | Copie un fichier ou un répertoire sur votre ordinateur.                                           |
| `delino sandrun session pause <session-id>`                                 | Met une session en pause.                                                                         |
| `delino sandrun session resume <session-id>`                                | Place une session en pause dans la file d’attente pour la poursuivre.                             |
| `delino sandrun session delete <session-id>`                                | Supprime une session ou l’annule si elle est en attente.                                          |

| Commande | Option                       | Par défaut        | Effet                                                       |
| -------- | ---------------------------- | ----------------- | ----------------------------------------------------------- |
| `create` | `--label <text>`             | —                 | Nom à afficher, limité à 100 caractères                     |
| `create` | `--client-request-id <uuid>` | —                 | Un UUID v7 pour qu’un nouvel essai renvoie la même session  |
| `create` | `--wait <duration>`          | aucune attente    | Attend que la session démarre ou se termine                 |
| `wait`   | `--timeout <duration>`       | aucune limite     | Arrête l’attente une fois ce délai écoulé                   |
| `list`   | `--all`                      | désactivée        | Inclut les sessions des autres membres                      |
| `list`   | `--include-ended`            | désactivée        | Inclut les sessions terminées                               |
| `sync`   | `--force`                    | désactivée        | Supprime le verrou d’une opération `sync` interrompue       |
| `exec`   | `--cwd <directory>`          | espace de travail | Répertoire d’exécution de la commande                       |
| `exec`   | `--env KEY=VALUE`            | —                 | Variable d’environnement. Vous pouvez répéter cette option. |
| `exec`   | `--timeout <duration>`       | aucune limite     | Arrête la commande une fois ce délai écoulé                 |
| `attach` | `--stdout-offset <bytes>`    | `0`               | Premier octet de la sortie standard à afficher              |
| `attach` | `--stderr-offset <bytes>`    | `0`               | Premier octet de la sortie d’erreur standard à afficher     |

Une durée s’exprime par un nombre suivi d’une unité, par exemple `30s`, `10m`, `2h` ou `1h30m`. Pour les jours, utilisez un nombre entier, par exemple `2d`.

La page [Sessions de développement](/fr/guide/sandrun/dev-sessions) explique comment utiliser ces commandes.

## Autres commandes

| Commande                                            | Fonction                                                                                                                                   |
| --------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| `delino mcp [--service <name>] [--pass-env <name>]` | Démarre le [serveur MCP](/fr/guide/sandrun/mcp).                                                                                           |
| `delino mcp install claude-code\|codex\|opencode`   | Enregistre le serveur MCP Delino dans le client sélectionné.                                                                               |
| `delino sandrun org use <organization-id>`          | Enregistre l’organisation par défaut. Avec une clé API, la CLI enregistre l’identifiant sans le vérifier.                                  |
| `delino sandrun version`                            | Affiche la version.                                                                                                                        |
| `delino sandrun help`                               | Liste toutes les commandes. Pour afficher les options d’une commande, utilisez `--help`, par exemple `delino sandrun session exec --help`. |

## Variables d’environnement

| Variable            | Utilisation                                               |
| ------------------- | --------------------------------------------------------- |
| `SANDRUN_API_KEY`   | Clé API personnelle                                       |
| `SANDRUN_ORG`       | Identifiant de l’organisation                             |
| `SANDRUN_API_URL`   | Adresse de l’API, comme avec `--api-url`                  |
| `DELINO_CONFIG_DIR` | Remplace le répertoire de configuration partagé de Delino |
| `NO_COLOR`          | Désactive les couleurs                                    |

Par défaut, la CLI enregistre l’organisation sélectionnée dans `~/.config/delino/sandrun/config.json` sous Linux, `~/Library/Application Support/delino/sandrun/config.json` sous macOS et `%AppData%\delino\sandrun\config.json` sous Windows. Si vous définissez `DELINO_CONFIG_DIR`, la CLI enregistre l’organisation dans `$DELINO_CONFIG_DIR/sandrun/config.json`. La CLI n’enregistre pas la clé API.

## Codes de sortie

| Code  | Signification                                                                             |
| ----- | ----------------------------------------------------------------------------------------- |
| `0`   | Réussite                                                                                  |
| `1`   | L’opération a échoué ou la session n’était pas en cours d’exécution à la fin de l’attente |
| `2`   | La ligne de commande est incorrecte                                                       |
| `130` | Vous avez interrompu `exec` ou `attach`                                                   |

Au format texte, `session exec` et `session attach` renvoient le code de sortie de la commande ou l’un des codes suivants :

| Code      | Signification                                                                     |
| --------- | --------------------------------------------------------------------------------- |
| `124`     | Le délai défini par `--timeout` a entraîné l’arrêt de la commande.                |
| `125`     | La session s’est terminée avant la commande.                                      |
| `127`     | La commande n’a pas pu démarrer, par exemple parce que le programme n’existe pas. |
| `128` + n | Le signal n a mis fin à la commande.                                              |
| `255`     | La connexion a échoué ou une partie de la sortie a été perdue.                    |

Une commande peut elle-même renvoyer ces codes. Pour connaître le résultat exact dans un script, utilisez le format JSON.

## Sortie JSON

Avec `--output json`, chaque commande écrit du JSON sur la sortie standard. Les erreurs sont écrites au format texte sur la sortie d’erreur standard.

Les listes comportent un seul champ contenant un tableau :

```sh
delino sandrun session list --output json | jq -r '.dev_sessions[] | "\(.dev_session_id) \(.state)"'
```

`session exec` et `session attach` affichent un objet par ligne. Dans ce format, le code de sortie est `255` après un `stream_error` ou si une partie de la sortie a été perdue. Sinon, il est `0` après un résultat final. Consultez `exit_code` pour connaître son résultat.

```text
{"event":"started","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6"}
{"data":"ok\n","event":"stdout","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","offset":0}
{"event":"exited","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","exit_code":0,"incomplete":false,"stderr_offset":0,"stdout_offset":3,"timed_out":false}
```

| Événement          | Signification                                                                                                              |
| ------------------ | -------------------------------------------------------------------------------------------------------------------------- |
| `started`          | La commande a démarré.                                                                                                     |
| `stdout`, `stderr` | Une partie de la sortie figure dans `data`, avec sa position dans `offset`.                                                |
| `output_truncated` | Une partie de la sortie n’est plus disponible.                                                                             |
| `exited`           | La commande s’est terminée. L’événement indique `exit_code` ou `signal`, ainsi que `timed_out`.                            |
| `failed`           | La commande n’a pas pu démarrer. Les champs `reason` et `message` en indiquent la cause.                                   |
| `sandbox_ended`    | La session s’est terminée avant la commande.                                                                               |
| `stream_error`     | La connexion a échoué, mais la commande est peut-être toujours en cours d’exécution. Utilisez `attach` avec les décalages. |
