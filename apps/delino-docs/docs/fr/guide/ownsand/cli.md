# Outil en ligne de commande

`ownsand` permet de créer et d’utiliser des bacs à sable depuis un terminal, un script ou une tâche d’intégration continue (CI).

## Installation {#install}

1. Téléchargez le fichier correspondant à votre système ainsi que `SHA256SUMS` depuis la page de la dernière [version de la CLI OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true).

   | Système | Fichiers                                                 |
   | ------- | -------------------------------------------------------- |
   | Linux   | `ownsand-linux-amd64`, `ownsand-linux-arm64`             |
   | macOS   | `ownsand-darwin-arm64`, `ownsand-darwin-amd64`           |
   | Windows | `ownsand-windows-amd64.exe`, `ownsand-windows-arm64.exe` |

2. Comparez l’empreinte du fichier à celle qui figure dans `SHA256SUMS`. Sous Linux, exécutez `sha256sum --check --ignore-missing SHA256SUMS`. Sous macOS, exécutez `shasum -a 256 <file>`.
3. Placez le fichier dans un répertoire de votre `PATH` sous le nom `ownsand`. Sous Linux et macOS :

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-<system>-<architecture> /usr/local/bin/ownsand
   ```

4. Exécutez `ownsand help`. Cette commande affiche la liste des commandes.

La CLI ne se met pas à jour automatiquement et ne dispose d’aucune commande permettant d’afficher sa version. Pour la mettre à jour, installez le fichier de la nouvelle version.

## Connexion {#sign-in}

La CLI utilise une [clé API](/fr/guide/ownsand/organizations#api-keys) de l’organisation :

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
ownsand device list
```

La dernière commande affiche les appareils de l’organisation. Sous PowerShell 7 :

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
ownsand device list
```

Certaines commandes nécessitent qu’un utilisateur soit connecté et refusent les clés API avec l’erreur `permission_denied`. Les tableaux ci-dessous les signalent par la mention **utilisateur**. La CLI propose la commande `ownsand login` à cet effet, mais celle-ci nécessite les paramètres `OWNSAND_LOGTO_ENDPOINT` et `OWNSAND_LOGTO_APP_ID`, dont Delino ne publie pas les valeurs dans cette version. Utilisez la console pour ces tâches.

## Commandes {#commands}

Chaque commande accepte l’option `--help`. Utilisez les identifiants complets affichés par la CLI et la console.

### Bacs à sable et fichiers

| Commande                                         | Options                                                                                         |
| ------------------------------------------------ | ----------------------------------------------------------------------------------------------- |
| `ownsand sandbox create`                         | Voir [Options de création](/fr/guide/ownsand/sandboxes#options). `--wait` (par défaut : `true`) |
| `ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`                         |
| `ownsand sandbox get <sandbox-id>`               |                                                                                                 |
| `ownsand sandbox pause <sandbox-id>`             |                                                                                                 |
| `ownsand sandbox resume <sandbox-id>`            |                                                                                                 |
| `ownsand sandbox delete <sandbox-id>`            |                                                                                                 |
| `ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                                       |
| `ownsand file read <sandbox-id> <path>`          | `--to` (par défaut : sortie standard)                                                           |
| `ownsand file write <sandbox-id> <path>`         | `--from` (par défaut : entrée standard), `--mode` (par défaut : `0644`)                         |

L’option `--state` de `sandbox list` accepte les valeurs `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` ou `unreachable`. La page [Commandes et fichiers](/fr/guide/ownsand/commands-and-files) explique le fonctionnement de `exec` et de `file`.

### Instantanés et modèles

| Commande                                | Options                                                |
| --------------------------------------- | ------------------------------------------------------ |
| `ownsand snapshot create <sandbox-id>`  |                                                        |
| `ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `ownsand snapshot get <snapshot-id>`    |                                                        |
| `ownsand snapshot export <snapshot-id>` |                                                        |
| `ownsand snapshot delete <snapshot-id>` |                                                        |
| `ownsand template create`               | `--snapshot` (obligatoire), `--name` (obligatoire)     |
| `ownsand template list`                 | `--page-size`, `--page-token`                          |
| `ownsand template delete <template-id>` |                                                        |

### Appareils

| Commande                                     | Accès       | Options                                                                                                                                                        |
| -------------------------------------------- | ----------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ownsand device list`                        | Clé API     | `--state` (`online`, `offline` ou `removed`), `--page-size`, `--page-token`                                                                                    |
| `ownsand device get <device-id>`             | Clé API     |                                                                                                                                                                |
| `ownsand device set-limits <device-id>`      | utilisateur | `--vcpu`, `--memory` (Mio) et `--disk` (Gio) sont obligatoires. `--vcpu-overcommit` (de 100 à 400 par pas de 25) conserve sa valeur actuelle si vous l’omettez |
| `ownsand device remove <device-id>`          | utilisateur |                                                                                                                                                                |
| `ownsand enrollment-token create`            | utilisateur | `--ttl` (par défaut : `1h`, maximum : `24h`)                                                                                                                   |
| `ownsand enrollment-token list`              | utilisateur | `--page-size`, `--page-token`                                                                                                                                  |
| `ownsand enrollment-token revoke <token-id>` | utilisateur |                                                                                                                                                                |
| `ownsand agent-version get`                  | Clé API     |                                                                                                                                                                |
| `ownsand agent-version set`                  | utilisateur | `--mode` (`follow-default`, `pin` ou `hold`), `--version` (uniquement avec `pin`)                                                                              |

`device get --format json` affiche les vérifications de l’hyperviseur d’un appareil et leurs détails.

### Organisation

| Commande                                           | Accès       | Options                                                    |
| -------------------------------------------------- | ----------- | ---------------------------------------------------------- |
| `ownsand billing status`                           | Clé API     | Avec une clé API, n’affiche ni le solde ni la consommation |
| `ownsand org list`                                 | utilisateur | `--page-size`, `--page-token`                              |
| `ownsand org create`                               | utilisateur | `--name` (obligatoire)                                     |
| `ownsand org get`                                  | utilisateur |                                                            |
| `ownsand org transfer <user-id>`                   | utilisateur |                                                            |
| `ownsand org delete`                               | utilisateur |                                                            |
| `ownsand member list`                              | utilisateur | `--page-size`, `--page-token`                              |
| `ownsand member invite`                            | utilisateur | `--role` (`member` ou `admin`, par défaut : `member`)      |
| `ownsand member invitations`                       | utilisateur | `--page-size`, `--page-token`                              |
| `ownsand member revoke-invitation <invitation-id>` | utilisateur |                                                            |
| `ownsand member accept`                            | utilisateur | `--secret-file` (par défaut : entrée standard)             |
| `ownsand member set-role <user-id>`                | utilisateur | `--role` (obligatoire)                                     |
| `ownsand member remove <user-id>`                  | utilisateur |                                                            |
| `ownsand api-key create`                           | utilisateur | `--name` (obligatoire)                                     |
| `ownsand api-key list`                             | utilisateur | `--page-size`, `--page-token`                              |
| `ownsand api-key revoke <api-key-id>`              | utilisateur |                                                            |
| `ownsand login`, `ownsand logout`                  |             | Voir [Connexion](#sign-in)                                 |

**Attention :** les commandes `delete`, `remove` et `revoke` ne demandent pas de confirmation.

## Options globales et variables {#global-flags}

| Option                | Variable            | Valeur par défaut               | Signification                                                                                                         |
| --------------------- | ------------------- | ------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | aucune                          | Clé API. Aucune option ne permet de la définir                                                                        |
| `--org <id>`          | `OWNSAND_ORG`       | aucune                          | Identifiant de l’organisation                                                                                         |
| `--format text\|json` |                     | `text`                          | Format de sortie                                                                                                      |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` ou `relay`. Voir [Connexion directe et relais](/fr/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | désactivé                       | Écrit les messages de diagnostic sur la sortie d’erreur standard                                                      |
| `--no-color`          | `NO_COLOR`          | couleurs activées               | Désactive les couleurs                                                                                                |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | Adresse de l’API OwnSand                                                                                              |

Une option est prioritaire sur la variable correspondante. Les messages de diagnostic de `--verbose` ne contiennent ni données d’authentification, ni commandes, ni résultats, ni contenu de fichiers.

## Sortie dans les scripts {#scripts}

- Avec `--format json`, la CLI écrit un seul objet JSON. Les noms de champs sont de la forme `sandbox_id`, les états de la forme `SANDBOX_STATE_RUNNING` et les grands entiers tels que `memory_mib` sont représentés par des chaînes de caractères.
- Les listes contiennent au maximum 50 entrées, ou jusqu’à 200 avec `--page-size`. S’il reste des entrées, le JSON contient le champ `next_page_token`. Au format texte, la CLI affiche `More results: pass --page-token <token>`. Passez cette valeur à `--page-token`.
- Les résultats sont envoyés sur la sortie standard. Les messages et les erreurs sont envoyés sur la sortie d’erreur standard.

Cet exemple supprime tous les bacs à sable en cours d’exécution portant l’étiquette `owner=ci` qui figurent sur la première page de la liste :

```bash
ownsand sandbox list --state running --page-size 200 --format json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do ownsand sandbox delete "$id" </dev/null; done
```

### Code de sortie

| Code  | Signification                                                                         |
| ----- | ------------------------------------------------------------------------------------- |
| `0`   | Réussite                                                                              |
| `1`   | L’opération a échoué. Le message sur la sortie d’erreur standard en indique la raison |
| `2`   | Commande ou option incorrecte. La CLI n’a envoyé aucune requête                       |
| `130` | Vous avez appuyé sur Ctrl+C                                                           |

`sandbox exec` possède [ses propres codes de sortie](/fr/guide/ownsand/commands-and-files#exit-status).

## Étapes suivantes

- [Bacs à sable](/fr/guide/ownsand/sandboxes) : options de création et états.
- [Dépannage](/fr/guide/ownsand/troubleshooting) : messages d’erreur.
