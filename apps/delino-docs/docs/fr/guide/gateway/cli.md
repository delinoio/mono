# Référence des commandes

`delino-gateway` réunit le serveur et l’outil de gestion dans un seul exécutable. La commande `init` et l’option `ExpiresAt` de `service.create` nécessitent une version ultérieure à la version 0.2.1. Les autres commandes sont disponibles dans la version 0.2.1.

## Commandes

| Commande                                                              | Fonction                                                                                                        |
| --------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                | Démarre le serveur. Lit les [paramètres](/fr/guide/gateway/settings).                                           |
| `delino-gateway bootstrap <email>`                                    | Crée le propriétaire d’une nouvelle installation, une seule fois. Se connecte directement à la base de données. |
| `delino-gateway init [<directory>]`                                   | Génère les fichiers d’une [installation Docker Compose](/fr/guide/gateway/docker-compose).                      |
| `delino-gateway login <email>`                                        | Vous connecte et affiche une session personnelle.                                                               |
| `delino-gateway rpc <action> [--input <file>]`                        | Exécute une [action de gestion](#actions).                                                                      |
| `delino-gateway cloud login`                                          | Vous connecte à [Gateway Cloud](/fr/guide/gateway/cloud) et affiche un jeton d’accès.                           |
| `delino-gateway cloud rpc <action> [--input <file>]`                  | Exécute une action de gestion dans Gateway Cloud.                                                               |
| `delino-gateway cloud register <name>`                                | Enregistre une installation pour le mode hybride.                                                               |
| `delino-gateway cloud list`                                           | Répertorie vos installations.                                                                                   |
| `delino-gateway cloud get <id> [<before-unix>]`                       | Affiche la politique, l’état et l’utilisation d’une installation.                                               |
| `delino-gateway cloud publish <id> <expected-version> --input <file>` | Publie une politique.                                                                                           |
| `delino-gateway cloud rotate <id>`                                    | Remplace les identifiants d’une installation.                                                                   |
| `delino-gateway cloud revoke <id>`                                    | Met définitivement fin à un enregistrement.                                                                     |
| `delino-gateway version`                                              | Affiche la version.                                                                                             |
| `delino-gateway help`                                                 | Affiche la liste des commandes.                                                                                 |

Les options `-h`, `--help` et `--version` placées après une commande affichent uniquement l’aide ou la version. La commande n’est pas exécutée.

## Options

| Option             | Valeur par défaut                               | Signification                                                                                                                             |
| ------------------ | ----------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| `--input <file>`   | `{}`                                            | Fichier contenant un seul objet JSON de 32 Mio maximum. `-` lit l’entrée standard. Uniquement pour `rpc`, `cloud rpc` et `cloud publish`. |
| `--json`           | Désactivée                                      | Affiche le résultat et les erreurs au format JSON.                                                                                        |
| `--url <url>`      | `DELINO_GATEWAY_URL` ou `http://127.0.0.1:8080` | Adresse de la passerelle. Pour les commandes `cloud`, la valeur par défaut est `https://gateway.api.delino.io`.                           |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE`                      | Espace de travail de l’action. Pour `cloud rpc`, seule l’option fonctionne.                                                               |

L’adresse doit utiliser HTTPS. HTTP fonctionne uniquement avec une adresse IP de bouclage, telle que `127.0.0.1`. Le nom `localhost` est refusé.

## Variables d’environnement

| Variable                        | Signification                                                                                                        |
| ------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_URL`            | Adresse de la passerelle pour `login` et `rpc`.                                                                      |
| `DELINO_GATEWAY_TOKEN`          | Jeton d’une session personnelle ou d’un compte de service pour `rpc`.                                                |
| `DELINO_GATEWAY_WORKSPACE`      | Identifiant de l’espace de travail pour `rpc`.                                                                       |
| `DELINO_GATEWAY_PASSWORD`       | Mot de passe pour `bootstrap` et `login`. Si la variable n’est pas définie, transmettez le mot de passe par un tube. |
| `DELINO_GATEWAY_CLOUD_TOKEN`    | Jeton d’accès pour les commandes `cloud`.                                                                            |
| `DELINO_GATEWAY_LOGTO_ENDPOINT` | Point de terminaison de connexion pour `cloud login`.                                                                |
| `DELINO_GATEWAY_LOGTO_APP_ID`   | Identifiant de l’application pour `cloud login`.                                                                     |
| `NO_COLOR`                      | Toute valeur désactive la coloration des erreurs.                                                                    |

La commande ne demande jamais de mot de passe dans le terminal et n’enregistre jamais de session dans un fichier.

## Conserver une session dans le terminal {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

La session expire au bout de 12 heures. La commande `login` sélectionne votre premier espace de travail. Pour répertorier tous vos espaces de travail, utilisez `delino-gateway rpc identity.list`. Pour les programmes, utilisez le jeton d’un [compte de service](/fr/guide/gateway/access#service-accounts).

## Sortie et code de sortie

- Les résultats sont envoyés vers la sortie standard et les erreurs vers la sortie d’erreur standard.
- Sans `--json`, la sortie commence par le champ `Request ID` de l’opération et affiche un champ par ligne. Une liste vide affiche `No results.`
- Le code de sortie est 0 en cas de réussite et 1 pour toute erreur.
- Chaque appel est limité à deux minutes. La commande ne réitère jamais un appel.

Si la connexion est interrompue pendant une modification, consultez l’état actuel ou le [journal d’audit](/fr/guide/gateway/access#audit) avant de renvoyer la modification.

## Actions de gestion {#actions}

Envoyez les champs dans un seul objet JSON. Les noms des champs commencent par une majuscule. Une action de liste renvoie toutes les entrées de l’espace de travail. Il n’y a pas de pagination.

La colonne **Autorisation** indique l’[autorisation](/fr/guide/gateway/access#roles) requise dans l’espace de travail.

### Fournisseurs et modèles

| Action              | Autorisation  | Entrée                                                                                         |
| ------------------- | ------------- | ---------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                        |
| `provider.list`     | `view`        | Aucune                                                                                         |
| `provider.set`      | `manage_keys` | [Champs du fournisseur](/fr/guide/gateway/providers#fields), `CreateOnly`                      |
| `provider.delete`   | `manage_keys` | `Name`                                                                                         |
| `credential.list`   | `view`        | Aucune                                                                                         |
| `credential.set`    | `manage_keys` | `Name`, `Provider`, `Secret` ou `Ref`, et [restrictions](/fr/guide/gateway/providers#restrict) |
| `credential.revoke` | `manage_keys` | `Name`                                                                                         |
| `model.sync`        | `manage_keys` | `Provider`, `Key`                                                                              |
| `model.list`        | `view`        | `Provider`                                                                                     |
| `model.status`      | `view`        | `Provider`                                                                                     |
| `model.set`         | `manage`      | `Provider`, `ID`, `InputUSD`, `OutputUSD`, `Context`, `Features`, `RetiresAt`, `Replacement`   |
| `model.compare`     | `view`        | `Models` : liste de 2 à 32 objets contenant `Provider` et `ID`                                 |
| `model.retirements` | `view`        | `Days` de 0 à 3650, `Provider`                                                                 |

### Alias, politiques et configuration

| Action                 | Autorisation              | Entrée                                                                                                           |
| ---------------------- | ------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `alias.list`           | `view`                    | Aucune                                                                                                           |
| `alias.set`            | `manage`                  | `Name`, `Routes`, `Rules`, `Strategy`, `LocalOnly`                                                               |
| `alias.delete`         | `manage`                  | `Name`                                                                                                           |
| `simulate`, `estimate` | `use`                     | `Key`, `Model`, `Text` ou `Body`, et `Path`, `MaxTokens`, `IP`, `Task`, `Session`, `Run`, `Customer`, `Priority` |
| `policy.get`           | `view`                    | `Key`, `Customer`                                                                                                |
| `policy.set`           | `manage`                  | `Key` ou `Customer`, `Access`, `Limits`, `Guard`, `Priorities`, `TrustedCustomer`                                |
| `config.get`           | `view`                    | Aucune                                                                                                           |
| `config.preview`       | `manage`                  | `YAML`                                                                                                           |
| `config.apply`         | `manage` et `manage_keys` | `YAML`, `Confirmation`                                                                                           |
| `config.history`       | `view`                    | Aucune                                                                                                           |
| `config.rollback`      | `manage` et `manage_keys` | `Version`, `Confirmation`                                                                                        |
| `config.import`        | `manage`                  | `YAML`                                                                                                           |
| `cache.invalidate`     | `manage`                  | Aucune                                                                                                           |
| `backup.create`        | `manage_keys`             | `Password`                                                                                                       |
| `backup.restore`       | `manage` et `manage_keys` | `Password`, `Archive`, `Confirmation`, `SourceWorkspace`, `GrantMappings`                                        |

### Clés virtuelles et exécutions

| Action                    | Autorisation      | Entrée                                                                                |
| ------------------------- | ----------------- | ------------------------------------------------------------------------------------- |
| `key.list`                | `view`            | Aucune                                                                                |
| `key.issue`               | `manage` et `use` | `Name`, `Owner`, `Models`, `Providers`, `Requests`, `Tokens`, `MicroUSD`, `ExpiresAt` |
| `key.update`              | `manage`          | `KeyID` et les champs à modifier                                                      |
| `key.rotate`              | `manage` et `use` | `KeyID`, `OverlapSeconds`                                                             |
| `key.schedule`            | `manage` et `use` | `KeyID`, `At`, `Destination`, `OverlapSeconds`                                        |
| `key.cancel`              | `manage`          | `KeyID`                                                                               |
| `key.derive`              | `manage` et `use` | `KeyID`, `ExpiresAt`, `Name`, `RunID` et les limites de `key.issue`                   |
| `key.revoke`              | `manage`          | `KeyID`, `VersionID`                                                                  |
| `run.start`               | `use`             | `KeyID`, `ParentID`, `Runtime`, `Requests`, `Tokens`, `MicroUSD`                      |
| `run.list`                | `view`            | Aucune                                                                                |
| `run.get`                 | `view`            | `RunID`                                                                               |
| `tool.record`             | `use`             | `RunID`, `RequestID`, `CallID`, `Name`, `DurationMS`, `Outcome`, `Rule`               |
| `run.stop`, `run.confirm` | `manage`          | `RunID`                                                                               |

### Requêtes, utilisation et supervision

| Action                                       | Autorisation | Entrée                                                                             |
| -------------------------------------------- | ------------ | ---------------------------------------------------------------------------------- |
| `request.list`                               | `view`       | Aucune                                                                             |
| `request.get`                                | `view`       | `ID`                                                                               |
| `playground`                                 | `use`        | `Token`, `Models`, `Text`, `Confirm`                                               |
| `shadow.compare`                             | `view`       | `From`, `To`                                                                       |
| `video.cancel`                               | `manage`     | `ID`, `Key`, `RunID`                                                               |
| `usage.get`, `usage.list`                    | `view`       | `From`, `To`, `GroupBy` et [filtres](/fr/guide/gateway/usage#group)                |
| `usage.reconcile`                            | `manage`     | `ID`, `ChargeUSD`, `Input`, `Output`                                               |
| `billing.get`                                | `view`       | `Account`, `Provider`, `From`, `To`, `Currency`                                    |
| `billing.set`                                | `manage`     | Les champs de `billing.get` et `MicroUSD`                                          |
| `budget.alerts`, `status.get`, `monitor.get` | `view`       | Aucune                                                                             |
| `monitor.configure`                          | `manage`     | `Rules`, `Publish`                                                                 |
| `monitor.replay`                             | `manage`     | `ID`                                                                               |
| `audit.list`                                 | `manage`     | Aucune. Sans espace de travail, uniquement pour le propriétaire de l’installation. |

### Comptes et accès

Ces actions ne nécessitent pas d’espace de travail. La passerelle vérifie votre rôle dans l’organisation ou l’équipe indiquée en entrée.

| Action                          | Personnes autorisées                                         | Entrée                                              |
| ------------------------------- | ------------------------------------------------------------ | --------------------------------------------------- |
| `login`                         | Tout le monde                                                | `Email`, `Password`                                 |
| `accept`, `reset`               | Toute personne disposant du jeton à usage unique             | `Token`, `Password`                                 |
| `oidc.login`                    | Toute personne disposant d’un compte lié                     | `Token`                                             |
| `oidc.link`                     | Votre compte                                                 | `Token`                                             |
| `identity.list`, `session.list` | Votre compte                                                 | Aucune                                              |
| `session.revoke`                | Votre compte                                                 | `ID`                                                |
| `organization.create`           | Propriétaire de l’installation                               | `Name`                                              |
| `team.create`                   | `manage` sur l’organisation                                  | `Name`, `Organization`                              |
| `workspace.create`              | `manage` sur l’équipe                                        | `Name`, `Team`                                      |
| `invite`                        | `manage_roles` sur le périmètre                              | `Email`, `Scope`, `Role`                            |
| `role.bind`                     | `manage_roles` sur le périmètre                              | `User`, `Scope`, `Role`                             |
| `role.remove`                   | `manage_roles` sur le périmètre                              | `User`, `Scope`                                     |
| `team.transfer`                 | `manage_roles` sur les deux équipes                          | `User`, `Scope`, `Team`, `Role`                     |
| `service.create`                | `manage_roles` sur le périmètre                              | `Name`, `Scope`, `Role`, `Permissions`, `ExpiresAt` |
| `service.revoke`                | Le créateur ou le titulaire de l’autorisation `manage_roles` | `ID`                                                |
| `recover`                       | Propriétaire de l’installation                               | `User`                                              |
| `hybrid.status`                 | Propriétaire de l’installation                               | Aucune                                              |
| `hybrid.replay`                 | Propriétaire de l’installation                               | `ID`                                                |

Un compte de service peut utiliser `identity.list`, mais pas les autres actions de ce tableau.

## Appeler directement l’API de gestion {#api}

La console et l’interface en ligne de commande utilisent la même API. Un programme peut l’appeler avec HTTP et JSON :

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` est l’objet d’entrée sous forme de chaîne JSON. Un message peut atteindre 16 Mio.
- Une réponse en cas de réussite contient `requestId` et `resultJson`. Décodez `resultJson` au format JSON.
- En cas d’erreur, le champ `code` contient un code [Connect](https://connectrpc.com/docs/protocol/#error-codes) et le champ `message` contient le code de la passerelle. L’en-tête `X-Request-ID` contient l’identifiant de la requête.

| `code`                | `message`                 | Signification                                                                     |
| --------------------- | ------------------------- | --------------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | Action ou champ inconnu, ou valeur non autorisée.                                 |
| `unauthenticated`     | `authentication_required` | Le jeton est absent, incorrect ou expiré.                                         |
| `permission_denied`   | `permission_denied`       | Le rôle ne permet pas cette action ou l’objet appartient à un autre périmètre.    |
| `already_exists`      | `conflict`                | L’objet existe ou son état ne permet pas la modification.                         |
| `failed_precondition` | `preview_required`        | La confirmation ne correspond pas à l’état actuel.                                |
| `not_found`           | `resource_unavailable`    | L’objet n’existe pas.                                                             |
| `unavailable`         | `provider_unavailable`    | Impossible de lire la liste des modèles du fournisseur.                           |
| `unavailable`         | `state_unavailable`       | La base de données est indisponible. La modification a peut-être été enregistrée. |
