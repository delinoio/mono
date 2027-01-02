# Outil en ligne de commande

`delino ownsand` permet de créer et d’utiliser des bacs à sable depuis un terminal, un script ou une tâche CI.

## Installation {#install}

1. Téléchargez le fichier correspondant à votre système ainsi que `SHA256SUMS` depuis la page de la dernière [version de la CLI Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true).

   | Système | Fichiers                                               |
   | ------- | ------------------------------------------------------ |
   | Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
   | macOS   | `delino-darwin-arm64`, `delino-darwin-amd64`           |
   | Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

2. Comparez l’empreinte du fichier à celle qui figure dans `SHA256SUMS`. Sous Linux, exécutez `sha256sum --check --ignore-missing SHA256SUMS`. Sous macOS, exécutez `shasum -a 256 <file>`.
3. Placez le fichier dans un répertoire de votre `PATH` sous le nom `delino`. Sous Linux et macOS :

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
   ```

4. Exécutez `delino ownsand help`. Cette commande affiche la liste des commandes.

Le même fichier contient également les commandes [SandRun](/fr/guide/sandrun/cli), [SandCrew](/fr/guide/sandcrew) et [SandFlow](/fr/guide/sandflow), ainsi que des commandes partagées telles que `delino mcp`, `delino whoami` et `delino version`. La CLI ne se met pas à jour automatiquement. Pour la mettre à jour, installez le fichier de la nouvelle version.

## Connexion {#sign-in}

La CLI utilise une [clé API](/fr/guide/ownsand/organizations#api-keys) de l’organisation ou personnelle :

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
delino ownsand device list
```

La dernière commande affiche les appareils de l’organisation. Sous PowerShell 7 :

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
delino ownsand device list
```

Certaines commandes nécessitent qu’un utilisateur soit connecté et rejettent les clés API avec l’erreur `permission_denied`. Les tableaux ci-dessous les signalent par la mention **utilisateur**. La CLI propose la commande `delino login` à cet effet, mais celle-ci nécessite les paramètres `DELINO_LOGTO_ENDPOINT` et `DELINO_LOGTO_APP_ID`, dont Delino ne publie pas les valeurs dans cette version. Utilisez la console pour ces opérations.

## Commandes {#commands}

Chaque commande accepte l’option `--help`. Les identifiants sont les identifiants complets affichés par la CLI et la console.

### Bacs à sable et fichiers

| Commande                                                | Options                                                                                         |
| ------------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| `delino ownsand sandbox create`                         | Voir [Options de création](/fr/guide/ownsand/sandboxes#options). `--wait` (par défaut : `true`) |
| `delino ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`                         |
| `delino ownsand sandbox get <sandbox-id>`               |                                                                                                 |
| `delino ownsand sandbox pause <sandbox-id>`             |                                                                                                 |
| `delino ownsand sandbox resume <sandbox-id>`            |                                                                                                 |
| `delino ownsand sandbox delete <sandbox-id>`            |                                                                                                 |
| `delino ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                                       |
| `delino ownsand file read <sandbox-id> <path>`          | `--to` (par défaut : sortie standard)                                                           |
| `delino ownsand file write <sandbox-id> <path>`         | `--from` (par défaut : entrée standard), `--mode` (par défaut : `0644`)                         |

L’option `--state` de `sandbox list` accepte les valeurs `queued`, `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` ou `unreachable`. La page [Commandes et fichiers](/fr/guide/ownsand/commands-and-files) explique comment utiliser `exec` et `file`.

### Pools préchauffés

| Commande                                    | Options                                                                                                                                                                                  |
| ------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand pool create`                | `--name` (obligatoire), `--target-count` (de `0` à `50`, obligatoire) et [Options de création](/fr/guide/ownsand/sandboxes#options), à l’exception de `--priority` et `--max-queue-wait` |
| `delino ownsand pool list`                  | `--page-size`, `--page-token`                                                                                                                                                            |
| `delino ownsand pool get <warm-pool-id>`    |                                                                                                                                                                                          |
| `delino ownsand pool update <warm-pool-id>` | `--target-count`, `--idle-ttl`, `--max-ttl`, `--clear-max-ttl`, `--label`, `--clear-labels`                                                                                              |
| `delino ownsand pool delete <warm-pool-id>` |                                                                                                                                                                                          |

### Instantanés et modèles

| Commande                                       | Options                                                |
| ---------------------------------------------- | ------------------------------------------------------ |
| `delino ownsand snapshot create <sandbox-id>`  |                                                        |
| `delino ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `delino ownsand snapshot get <snapshot-id>`    |                                                        |
| `delino ownsand snapshot export <snapshot-id>` |                                                        |
| `delino ownsand snapshot delete <snapshot-id>` |                                                        |
| `delino ownsand template create`               | `--snapshot` (obligatoire), `--name` (obligatoire)     |
| `delino ownsand template list`                 | `--page-size`, `--page-token`                          |
| `delino ownsand template delete <template-id>` |                                                        |

### Appareils

| Commande                                            | Accès       | Options                                                                                                                                                        |
| --------------------------------------------------- | ----------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand device list`                        | Clé API     | `--state` (`online`, `offline` ou `removed`), `--page-size`, `--page-token`                                                                                    |
| `delino ownsand device get <device-id>`             | Clé API     |                                                                                                                                                                |
| `delino ownsand device set-limits <device-id>`      | utilisateur | `--vcpu`, `--memory` (Mio) et `--disk` (Gio) sont obligatoires. `--vcpu-overcommit` (de 100 à 400 par pas de 25) conserve sa valeur actuelle si vous l’omettez |
| `delino ownsand device remove <device-id>`          | utilisateur |                                                                                                                                                                |
| `delino ownsand enrollment-token create`            | utilisateur | `--ttl` (par défaut : `1h`, maximum : `24h`)                                                                                                                   |
| `delino ownsand enrollment-token list`              | utilisateur | `--page-size`, `--page-token`                                                                                                                                  |
| `delino ownsand enrollment-token revoke <token-id>` | utilisateur |                                                                                                                                                                |
| `delino ownsand agent-version get`                  | Clé API     |                                                                                                                                                                |
| `delino ownsand agent-version set`                  | utilisateur | `--mode` (`follow-default`, `pin` ou `hold`), `--version` (uniquement avec `pin`)                                                                              |

`device get --output json` affiche les vérifications de l’hyperviseur d’un appareil ainsi que leurs détails.

### Organisation

Gérez les membres de l’équipe dans [Delino Console](https://console.delino.io) sous **Paramètres** → **Membres**. Seul le propriétaire peut nommer des administrateurs ou transférer la propriété. Un administrateur peut retirer des membres ordinaires. Le propriétaire administre tous les produits. Dans **Paramètres** → **Autorisations**, il accorde aux autres membres, y compris aux administrateurs de l’organisation, un accès par produit.

| Commande                                                       | Accès       | Options                                                                                               |
| -------------------------------------------------------------- | ----------- | ----------------------------------------------------------------------------------------------------- |
| `delino ownsand billing status`                                | Clé API     | Avec une clé API, la commande n’affiche ni le solde ni la consommation                                |
| `delino ownsand org list`                                      | utilisateur | `--page-size`, `--page-token`                                                                         |
| `delino ownsand org get`                                       | utilisateur |                                                                                                       |
| `delino ownsand api-key create`                                | utilisateur | `--name` (obligatoire). Clés API de l’organisation uniquement (propriétaire ou administrateur)        |
| `delino ownsand api-key list`                                  | utilisateur | `--page-size`, `--page-token`. Clés API de l’organisation uniquement (propriétaire ou administrateur) |
| `delino ownsand api-key revoke <api-key-id>`                   | utilisateur | Clés API de l’organisation uniquement (propriétaire ou administrateur)                                |
| `delino login`, `delino logout`, `delino whoami`, `delino mcp` |             | Commandes partagées de la CLI ; voir [Connexion](#sign-in)                                            |

Les sous-commandes `api-key` gèrent uniquement les clés API de l’organisation. Utilisez la console pour gérer les clés API personnelles.

**Attention :** les commandes `delete`, `remove` et `revoke` ne demandent pas de confirmation.

## Options et variables globales {#global-flags}

| Option                | Variable            | Valeur par défaut               | Description                                                                                                           |
| --------------------- | ------------------- | ------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | aucune                          | Clé API. Il n’existe pas d’option correspondante                                                                      |
| `--org <id>`          | `OWNSAND_ORG`       | aucune                          | Identifiant de l’organisation                                                                                         |
| `--output text\|json` |                     | `text`                          | Format de sortie                                                                                                      |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` ou `relay`. Voir [Connexion directe et relais](/fr/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | désactivée                      | Écrire les lignes de diagnostic sur la sortie d’erreur standard                                                       |
| `--no-color`          | `NO_COLOR`          | couleurs activées               | Désactiver les couleurs                                                                                               |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | Adresse de l’API OwnSand                                                                                              |

Une option est prioritaire sur la variable correspondante. Les lignes de diagnostic produites par `--verbose` ne contiennent ni identifiants, ni commandes, ni résultats, ni contenu de fichiers.

## Sortie dans les scripts {#scripts}

- Avec `--output json`, la CLI écrit un seul objet JSON. L’exception est `sandbox exec`, qui [écrit un objet JSON par ligne](/fr/guide/ownsand/commands-and-files#run-a-command) pour chaque événement ; le résultat (`exited`, `failed`, `sandbox_ended` ou `data_path_error`) figure sur la dernière ligne. Les noms de champs sont de la forme `sandbox_id`, les états sont de la forme `SANDBOX_STATE_RUNNING` et les grands entiers tels que `memory_mib` sont représentés par des chaînes de caractères.
- Les listes contiennent au maximum 50 entrées, ou jusqu’à 200 avec `--page-size`. S’il y en a davantage, le JSON contient le champ `next_page_token`. Au format texte, la CLI affiche `More results: pass --page-token <token>`. Passez cette valeur à `--page-token`.
- Les résultats sont envoyés sur la sortie standard. Les messages et les erreurs sont envoyés sur la sortie d’erreur standard.

Cet exemple supprime tous les bacs à sable en cours d’exécution portant l’étiquette `owner=ci` sur la première page de la liste :

```bash
delino ownsand sandbox list --state running --page-size 200 --output json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do delino ownsand sandbox delete "$id" </dev/null; done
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
