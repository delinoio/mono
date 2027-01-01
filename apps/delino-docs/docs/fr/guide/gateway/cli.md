# Référence des commandes

`delino-gateway` regroupe le serveur et l’outil de gestion dans un seul exécutable. `init` et le champ `ExpiresAt` de `service.create` ont été ajoutés dans la version 0.3.0. Ces fonctionnalités nécessitent la version 0.4.0 ou une version ultérieure : `setup`, `whoami`, `logout`, les options `--save` et `--token`, les actions relatives à l’examen des tarifs, ainsi que les champs `CachedUSD`, `CacheWriteUSD`, `Tiers` et `Clear`. `actions` et les actions relatives aux comptes et aux pools nécessitent la version 0.5.0 ou une version ultérieure. `account` et `skill` nécessitent la version 0.6.0 ou une version ultérieure. `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` nécessite la version 0.7.0 ou une version ultérieure.

## Commandes

| Commande                                                               | Fonction                                                                                                               |
| ---------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                 | Démarre le serveur. Lit les [paramètres](/fr/guide/gateway/settings).                                                  |
| `delino-gateway bootstrap <email>`                                     | Crée le compte propriétaire d’une nouvelle installation, une seule fois. Se connecte directement à la base de données. |
| `delino-gateway init [<directory>]`                                    | Écrit les fichiers d’une [installation Docker Compose](/fr/guide/gateway/docker-compose).                              |
| `delino-gateway login <email>`                                         | Vous connecte et affiche une session personnelle.                                                                      |
| `delino-gateway whoami`                                                | Vérifie la [connexion enregistrée](#saved-login) et affiche le compte et l’espace de travail associés.                 |
| `delino-gateway logout`                                                | Met fin à la session et supprime la connexion enregistrée.                                                             |
| `delino-gateway rpc <action> [--input <file>]`                         | Exécute une [action de gestion](#actions).                                                                             |
| `delino-gateway actions [<action>]`                                    | Répertorie les actions de gestion, ou affiche le schéma d’entrée et un exemple d’une action.                           |
| `delino-gateway setup <client> --model <alias>`                        | Configure [Claude Code, Codex ou OpenCode](/fr/guide/gateway/applications#coding-agents) pour un alias.                |
| `delino-gateway account connect <service> --name <name> --pool <pool>` | Connecte l’un de [vos propres comptes](/fr/guide/gateway/account-pools#connect).                                       |
| `delino-gateway account list`                                          | Répertorie les comptes avec leur état et l’étape suivante.                                                             |
| `delino-gateway account status [<name>]`                               | Affiche le forfait, les fenêtres d’utilisation et toutes les étapes suivantes.                                         |
| `delino-gateway account reconnect <name>`                              | Remplace la clé d’un compte.                                                                                           |
| `delino-gateway account remove <name>`                                 | Supprime un compte de la passerelle.                                                                                   |
| `delino-gateway account help`                                          | Affiche toutes les options des commandes `account`.                                                                    |
| `delino mcp [--allow <level>]`                                         | Exécute le [serveur MCP](/fr/guide/gateway/ai-agents) pour un agent d’IA.                                              |
| `delino mcp install <client>`                                          | Enregistre le serveur MCP dans Claude Code, Codex ou OpenCode.                                                         |
| `delino-gateway skill`                                                 | Affiche la [compétence pour agents](/fr/guide/gateway/ai-agents#skill).                                                |
| `delino-gateway skill install <client>`                                | Installe la compétence pour agents dans un client.                                                                     |
| `delino-gateway cloud login`                                           | Se connecte à [Gateway Cloud](/fr/guide/gateway/cloud) et affiche un jeton d’accès.                                    |
| `delino-gateway cloud whoami`                                          | Vérifie la connexion enregistrée à Gateway Cloud.                                                                      |
| `delino-gateway cloud logout`                                          | Révoque et supprime la connexion enregistrée à Gateway Cloud.                                                          |
| `delino-gateway cloud rpc <action> [--input <file>]`                   | Exécute une action de gestion dans Gateway Cloud.                                                                      |
| `delino-gateway cloud register <name>`                                 | Enregistre une installation pour Hybrid.                                                                               |
| `delino-gateway cloud list`                                            | Répertorie vos installations.                                                                                          |
| `delino-gateway cloud get <id> [<before-unix>]`                        | Affiche la politique, l’état et l’utilisation d’une installation.                                                      |
| `delino-gateway cloud publish <id> <expected-version> --input <file>`  | Publie une politique.                                                                                                  |
| `delino-gateway cloud rotate <id>`                                     | Remplace les identifiants d’une installation.                                                                          |
| `delino-gateway cloud revoke <id>`                                     | Met définitivement fin à un enregistrement.                                                                            |
| `delino-gateway version`                                               | Affiche la version.                                                                                                    |
| `delino-gateway help`                                                  | Affiche la liste des commandes.                                                                                        |

Après une commande `delino-gateway`, `-h`, `--help` et `--version` affichent uniquement l’aide ou la version, et la commande n’est pas exécutée. `delino mcp` prend en charge `-h` et `--help`, mais pas `--version`.

`<client>` est `claude-code`, `codex` ou `opencode`. Pour Gateway Cloud, ajoutez `--cloud` à `setup`, `account`, `delino mcp` et `delino mcp install`.

## Options

| Option             | Valeur par défaut                                                                       | Signification                                                                                                                                                                                              |
| ------------------ | --------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--input <file>`   | `{}`                                                                                    | Fichier contenant un seul objet JSON de 64 Mio maximum. `-` lit l’entrée standard. Uniquement pour `rpc`, `cloud rpc` et `cloud publish`. La passerelle limite aussi la [requête](#api) qui le transporte. |
| `--save`           | Désactivée                                                                              | Enregistre la connexion. Uniquement pour `login` et `cloud login`.                                                                                                                                         |
| `--token`          | Désactivée                                                                              | Lit le jeton d’un compte de service depuis l’entrée standard. Uniquement pour `login` et `cloud login`, avec `--save`.                                                                                     |
| `--cloud`          | Désactivée                                                                              | Utilise Gateway Cloud et sa connexion. Uniquement pour `setup`, `account`, `delino mcp` et `delino mcp install`.                                                                                           |
| `--dry-run`        | Désactivée                                                                              | Affiche les modifications sans rien écrire. Uniquement pour `init`, `setup`, `delino mcp install` et `skill install`.                                                                                      |
| `--undo`           | Désactivée                                                                              | Rétablit l’état précédent. Uniquement pour `setup`, `delino mcp install` et `skill install`.                                                                                                               |
| `--json`           | Désactivée                                                                              | Affiche le résultat et les erreurs au format JSON. Uniquement pour les commandes `delino-gateway` ; `delino mcp install` utilise `--output json`, et `delino mcp` ne prend pas en charge la sortie JSON.   |
| `--url <url>`      | `DELINO_GATEWAY_URL`, le serveur de la connexion enregistrée ou `http://127.0.0.1:8080` | Adresse de la passerelle. Pour les commandes `cloud` et avec `--cloud`, la valeur par défaut est `https://gateway.api.delino.io`.                                                                          |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE` ou l’espace de travail de la connexion enregistrée           | Espace de travail de l’action. Les commandes `cloud` n’utilisent pas la variable.                                                                                                                          |

L’adresse doit utiliser HTTPS. HTTP fonctionne uniquement avec une adresse IP de bouclage, telle que `127.0.0.1`. Le nom `localhost` est refusé.

## Variables d’environnement

| Variable                               | Signification                                                                                                                                                                                               |
| -------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_URL`                   | Adresse de votre installation pour `login`, `rpc` et les autres commandes de gestion.                                                                                                                       |
| `DELINO_GATEWAY_TOKEN`                 | Jeton d’une session personnelle ou d’un compte de service pour des commandes comme `rpc`, `actions`, `account` et `delino mcp`. Sans lui, ces commandes utilisent la [connexion enregistrée](#saved-login). |
| `DELINO_GATEWAY_WORKSPACE`             | ID de l’espace de travail pour ces commandes.                                                                                                                                                               |
| `DELINO_GATEWAY_PASSWORD`              | Mot de passe pour `bootstrap` et `login`. Si la variable n’est pas définie, transmettez le mot de passe par un tube.                                                                                        |
| `DELINO_GATEWAY_KEY`                   | Clé virtuelle pour `setup`.                                                                                                                                                                                 |
| `DELINO_GATEWAY_PROVIDER_KEY`          | Clé de fournisseur pour `account connect` et `account reconnect`.                                                                                                                                           |
| `DELINO_GATEWAY_CLOUD_TOKEN`           | Jeton d’accès ou jeton de service pour les commandes `cloud` et pour `--cloud`.                                                                                                                             |
| `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` | ID de votre organisation dans Gateway Cloud. La CLI l’envoie avec les requêtes adressées à Gateway Cloud.                                                                                                   |
| `DELINO_GATEWAY_LOGTO_ENDPOINT`        | Point de terminaison de connexion pour `cloud login`.                                                                                                                                                       |
| `DELINO_GATEWAY_LOGTO_APP_ID`          | Identifiant de l’application pour `cloud login`.                                                                                                                                                            |
| `DELINO_GATEWAY_LOGIN_STORE`           | `keychain` (par défaut) ou `file`. Emplacement de stockage d’une [connexion enregistrée](#saved-login).                                                                                                     |
| `NO_COLOR`                             | Toute valeur désactive la coloration des erreurs.                                                                                                                                                           |

La commande ne demande jamais de mot de passe dans le terminal. Elle n’enregistre la connexion qu’avec `--save`.

## Enregistrer une connexion {#saved-login}

Avec `--save`, les commandes suivantes utilisent la connexion, le serveur et l’espace de travail associés sans avoir besoin de variables d’environnement :

```bash
read -rs -p 'Password: ' password
printf '%s\n' "$password" |
  delino-gateway login <email> --save --url https://gateway.example.org
unset password
delino-gateway whoami
delino-gateway rpc policy.get
```

Une session personnelle prend fin au bout de 12 heures. Pour un agent d’IA ou un autre programme, enregistrez le jeton d’un [compte de service](/fr/guide/gateway/access#service-accounts). La commande lit le jeton depuis l’entrée standard :

```sh
delino-gateway login --token --save --url https://gateway.example.org < <token-file>
```

- La CLI conserve la connexion dans le trousseau de clés du système d’exploitation. Si aucun trousseau n’est utilisable, elle écrit le jeton sans chiffrement dans `delino-gateway/logins.json` sous votre répertoire de configuration, par exemple `~/.config`, et vous en informe. Seul votre compte utilisateur peut lire le fichier.
- Sur un ordinateur où le trousseau de clés est verrouillé, par exemple dans le cas d’une tâche planifiée, définissez `DELINO_GATEWAY_LOGIN_STORE=file` lors de la connexion.
- La CLI envoie le jeton uniquement à l’URL pour laquelle vous l’avez enregistré. `DELINO_GATEWAY_TOKEN` est prioritaire sur une connexion enregistrée.
- `whoami` vérifie la connexion et affiche le serveur, le compte, l’espace de travail et la date d’expiration. Cette commande n’affiche jamais de jeton.
- `logout` met fin à la session sur le serveur et supprime la connexion enregistrée. Cette commande ne révoque pas le jeton d’un compte de service.
- `cloud login`, `cloud whoami` et `cloud logout` font la même chose pour [Gateway Cloud](/fr/guide/gateway/cloud#sign-in).

## Conserver une session dans le terminal {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

La session expire au bout de 12 heures. `login` sélectionne votre premier espace de travail. Pour répertorier tous vos espaces de travail, utilisez `delino-gateway rpc identity.list`. Pour les programmes, utilisez le jeton d’un [compte de service](/fr/guide/gateway/access#service-accounts).

## Sortie et code de sortie

- Les résultats sont écrits sur la sortie standard et les erreurs sur la sortie d’erreur standard.
- Sans `--json`, la sortie commence par le `Request ID` de l’opération et affiche un champ par ligne. Une liste vide affiche `No results.`
- Si une entrée est incorrecte, l’erreur contient un `message`, le `field` et souvent un `hint`. `field` est un chemin dans l’entrée, tel que `/Routes/0/Provider`.
- Le code de sortie est 0 en cas de réussite et 1 pour toute erreur.
- Chaque appel est limité à deux minutes. La commande ne répète jamais un appel.

Si la connexion est interrompue pendant une modification, consultez l’état actuel ou le [journal d’audit](/fr/guide/gateway/access#audit) avant de renvoyer la modification.

## Actions de gestion {#actions}

Envoyez les champs dans un seul objet JSON. Les noms des champs commencent par une majuscule. Une action de liste renvoie toutes les entrées de l’espace de travail, sans pagination.

La colonne **Autorisation** indique l’[autorisation](/fr/guide/gateway/access#roles) requise dans l’espace de travail.

La passerelle peut décrire ses propres actions. Les deux commandes utilisent votre [connexion enregistrée](#saved-login) ou `DELINO_GATEWAY_TOKEN`. La première commande répertorie toutes les actions avec leur autorisation, et la seconde affiche le schéma d’entrée et un exemple d’une action :

```bash
delino-gateway actions
delino-gateway actions alias.set
```

Avec `--json`, la description indique aussi les champs qui contiennent un secret, et si une action est disponible et destructrice.

### Fournisseurs et modèles

| Action              | Autorisation  | Entrée                                                                                                                                                                                                        |
| ------------------- | ------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                                                                                                                                       |
| `provider.list`     | `view`        | Aucune                                                                                                                                                                                                        |
| `provider.set`      | `manage_keys` | [Champs du fournisseur](/fr/guide/gateway/providers#fields), `CreateOnly`                                                                                                                                     |
| `provider.delete`   | `manage_keys` | `Name`                                                                                                                                                                                                        |
| `credential.list`   | `view`        | Aucune                                                                                                                                                                                                        |
| `credential.set`    | `manage_keys` | `Name`, `Provider`, `Secret` ou `Ref`, et [restrictions](/fr/guide/gateway/providers#restrict). Pour [votre propre compte](/fr/guide/gateway/account-pools#plan), également `OwnAccount`, `Plan`, `ExpiresAt` |
| `credential.revoke` | `manage_keys` | `Name`                                                                                                                                                                                                        |
| `account.connect`   | `manage_keys` | `Service`, `Name`, `Pool`, `Secret` ou `Ref`, `OwnAccount`, `Tier`, `Plan`, `ExpiresAt`                                                                                                                       |
| `account.usage`     | `view`        | Aucune                                                                                                                                                                                                        |
| `pool.list`         | `view`        | Aucune                                                                                                                                                                                                        |
| `pool.set`          | `manage_keys` | `Name`, `Strategy`, `Members`, `Models`                                                                                                                                                                       |
| `pool.delete`       | `manage_keys` | `Name`                                                                                                                                                                                                        |
| `model.sync`        | `manage_keys` | `Provider`, `Key`                                                                                                                                                                                             |
| `model.list`        | `view`        | `Provider`                                                                                                                                                                                                    |
| `model.status`      | `view`        | `Provider`                                                                                                                                                                                                    |
| `model.set`         | `manage`      | `Provider`, `ID`, `InputUSD`, `OutputUSD`, `CachedUSD`, `CacheWriteUSD`, `Tiers`, `Context`, `Features`, `RetiresAt`, `Deprecated`, `Replacement`, `Clear`                                                    |
| `model.review`      | `view`        | `Provider`, `All`. Répertorie les [changements de tarif](/fr/guide/gateway/providers#price-review) en attente                                                                                                 |
| `model.resolve`     | `manage`      | `Provider`, `ID`, `Proposal`, `Decision` : `accept` ou `keep`                                                                                                                                                 |
| `model.compare`     | `view`        | `Models` : liste de 2 à 32 objets contenant `Provider` et `ID`                                                                                                                                                |
| `model.retirements` | `view`        | `Days` de 0 à 3650, `Provider`                                                                                                                                                                                |

### Alias, politiques et configuration

| Action                 | Autorisation              | Entrée                                                                                                                  |
| ---------------------- | ------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `alias.list`           | `view`                    | Aucune                                                                                                                  |
| `alias.set`            | `manage`                  | `Name`, `Routes`, `Rules`, `Strategy`, `LocalOnly`                                                                      |
| `alias.delete`         | `manage`                  | `Name`                                                                                                                  |
| `simulate`, `estimate` | `use`                     | `Key`, `Model`, `Text` ou `Body`, ainsi que `Path`, `MaxTokens`, `IP`, `Task`, `Session`, `Run`, `Customer`, `Priority` |
| `policy.get`           | `view`                    | `Key`, `Customer`                                                                                                       |
| `policy.set`           | `manage`                  | `Key` ou `Customer`, `Access`, `Limits`, `Guard`, `Priorities`, `TrustedCustomer`                                       |
| `config.get`           | `view`                    | Aucune                                                                                                                  |
| `config.preview`       | `manage`                  | `YAML`                                                                                                                  |
| `config.apply`         | `manage` et `manage_keys` | `YAML`, `Confirmation`                                                                                                  |
| `config.history`       | `view`                    | Aucune                                                                                                                  |
| `config.rollback`      | `manage` et `manage_keys` | `Version`, `Confirmation`                                                                                               |
| `config.import`        | `manage`                  | `YAML`                                                                                                                  |
| `cache.invalidate`     | `manage`                  | Aucune                                                                                                                  |
| `backup.create`        | `view` et `manage_keys`   | `Password`                                                                                                              |
| `backup.restore`       | `manage` et `manage_keys` | `Password`, `Archive`, `Confirmation`, `SourceWorkspace`, `GrantMappings`                                               |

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

### Requêtes, utilisation et surveillance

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

| Action                          | Qui peut l’utiliser                                       | Entrée                                              |
| ------------------------------- | --------------------------------------------------------- | --------------------------------------------------- |
| `login`                         | Tout le monde                                             | `Email`, `Password`                                 |
| `accept`, `reset`               | Toute personne disposant du jeton à usage unique          | `Token`, `Password`                                 |
| `oidc.login`                    | Toute personne disposant d’un compte associé              | `Token`                                             |
| `oidc.link`                     | Votre compte                                              | `Token`                                             |
| `identity.list`, `session.list` | Votre compte                                              | Aucune                                              |
| `action.describe`               | Toute personne connectée                                  | `Action`                                            |
| `session.revoke`                | Votre compte                                              | `ID`                                                |
| `organization.create`           | Propriétaire de l’installation                            | `Name`                                              |
| `team.create`                   | `manage` sur l’organisation                               | `Name`, `Organization`                              |
| `workspace.create`              | `manage` sur l’équipe                                     | `Name`, `Team`                                      |
| `invite`                        | `manage_roles` sur le périmètre                           | `Email`, `Scope`, `Role`                            |
| `role.bind`                     | `manage_roles` sur le périmètre                           | `User`, `Scope`, `Role`                             |
| `role.remove`                   | `manage_roles` sur le périmètre                           | `User`, `Scope`                                     |
| `team.transfer`                 | `manage_roles` sur les deux équipes                       | `User`, `Scope`, `Team`, `Role`                     |
| `service.create`                | `manage_roles` sur le périmètre                           | `Name`, `Scope`, `Role`, `Permissions`, `ExpiresAt` |
| `service.revoke`                | Le créateur ou toute personne disposant de `manage_roles` | `ID`                                                |
| `recover`                       | Propriétaire de l’installation                            | `User`                                              |
| `hybrid.status`                 | Propriétaire de l’installation                            | Aucune                                              |
| `hybrid.replay`                 | Propriétaire de l’installation                            | `ID`                                                |

Un compte de service peut utiliser `identity.list` et `action.describe`, mais pas les autres actions de ce tableau.

## Appeler directement l’API de gestion {#api}

La console et la CLI utilisent la même API. Un programme peut l’appeler avec HTTP et JSON :

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` est l’objet d’entrée sous forme de chaîne JSON. Un message peut atteindre 16 Mio. Un message `backup.restore` peut atteindre 64 Mio s’il n’est pas compressé et provient d’un appelant connecté.
- Une réponse en cas de réussite contient `requestId` et `resultJson`. Décodez `resultJson` au format JSON.
- En cas d’erreur, `code` contient un code [Connect](https://connectrpc.com/docs/protocol/#error-codes) et `message` contient le code de la passerelle. L’en-tête `X-Request-ID` contient l’identifiant de la requête.
- Si une entrée est incorrecte, les détails de l’erreur contiennent un texte, le `field` et souvent un `hint`.

| `code`                | `message`                 | Signification                                                                                                     |
| --------------------- | ------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | Action ou champ inconnu, ou valeur non autorisée.                                                                 |
| `unauthenticated`     | `authentication_required` | Le jeton est manquant, incorrect ou expiré.                                                                       |
| `permission_denied`   | `permission_denied`       | Le rôle ne permet pas l’action ou l’objet appartient à un autre périmètre.                                        |
| `already_exists`      | `conflict`                | L’objet existe déjà ou son état ne permet pas la modification.                                                    |
| `failed_precondition` | `preview_required`        | La confirmation ne correspond pas à l’état actuel.                                                                |
| `resource_exhausted`  | `request_too_large`       | La requête dépasse sa limite de taille. Rien n’a été modifié.                                                     |
| `resource_exhausted`  | `archive_too_large`       | `backup.create` ne peut pas renvoyer une archive qui respecte les limites de taille.                              |
| `resource_exhausted`  | `rate_limited`            | Trop de tentatives de mot de passe, d’invitation ou de récupération. Attendez le délai indiqué par `Retry-After`. |
| `not_found`           | `resource_unavailable`    | L’objet n’existe pas.                                                                                             |
| `unavailable`         | `provider_unavailable`    | Impossible de lire la liste des modèles du fournisseur.                                                           |
| `unavailable`         | `state_unavailable`       | La base de données est indisponible. La modification a peut-être été enregistrée.                                 |
