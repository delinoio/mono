# Exploiter avec un agent d’IA

Un agent d’IA tel que Claude Code, Codex ou OpenCode peut exploiter la passerelle à votre place. Il détermine pourquoi des requêtes échouent, affiche vos comptes et vos coûts, modifie les alias et vous aide à connecter un compte. Il ne reçoit jamais de clé de fournisseur.

Cette page concerne un agent qui gère la passerelle. Pour faire passer les requêtes de modèle d’un agent par la passerelle, [connectez l’agent de programmation](/fr/guide/gateway/applications#coding-agents). Pour limiter une exécution d’un agent, utilisez les [exécutions d’agents](/fr/guide/gateway/agent-runs).

Installez la [Delino CLI](/fr/guide/getting-started/downloads) pour utiliser MCP avec votre installation ou [Gateway Cloud](/fr/guide/gateway/cloud).

## Connecter le serveur MCP {#mcp}

`delino mcp` est un serveur local pour le Model Context Protocol (MCP). Il utilise votre [connexion enregistrée](/fr/guide/gateway/cli#saved-login) et appelle les mêmes actions de gestion que la CLI.

Remplacez les anciennes entrées de serveur par une seule entrée `delino`. Limitez l’accès avec `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` ou `--service sandrun`. Par défaut, la passerelle est en lecture seule et chaque service Sand est activé quand vous sélectionnez une organisation.

Le client affiche deux outils. Passez une fonction JavaScript dans `code` à `search` pour rechercher des opérations ou à `execute` pour les appeler. Chaque script s’exécute dans un nouveau bac à sable. Envoyez séparément les modifications qui nécessitent une approbation.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => call('gateway_overview')"}}
```

1. Enregistrez une connexion. Si possible, utilisez pour l’agent [son propre compte de service](#access).
2. Examinez la modification, puis enregistrez le serveur auprès du client :

   ```bash
   delino mcp install claude-code --dry-run
   delino mcp install claude-code
   ```

   Utilisez `codex` ou `opencode` pour les autres clients. Pour Gateway Cloud, ajoutez `--cloud`.

3. Redémarrez le client. Demandez ensuite, par exemple : « Pourquoi mes requêtes via la passerelle échouent-elles ? »

| Client      | Fichier modifié                     |
| ----------- | ----------------------------------- |
| Claude Code | `~/.claude.json`                    |
| Codex       | `~/.codex/config.toml`              |
| OpenCode 2  | `~/.config/opencode/opencode.jsonc` |

- `mcp install` fonctionne sous Linux et macOS. La commande ne modifie que sa propre entrée, conserve une sauvegarde et n’écrit aucun jeton dans le fichier. Pour supprimer l’entrée, utilisez `--undo`.
- Pour un autre client, enregistrez la commande `delino` avec l’argument `mcp`. Le serveur utilise l’entrée et la sortie standard.
- `--url` et `--workspace` sélectionnent une autre passerelle ou un autre espace de travail. L’entrée conserve ces options.

## Choisir ce que l’agent peut faire {#levels}

`--allow` définit le niveau du serveur. Pour le modifier, exécutez de nouveau `mcp install`.

| Niveau              | L’agent peut                                                                                                                                                           |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `read` (par défaut) | Consulter l’état : les problèmes et leurs causes, les comptes, les pools, les alias, les modèles, les changements de tarif, l’utilisation et la configuration.         |
| `configure`         | Modifier aussi les paramètres que vous pouvez rétablir : pools, alias, tarifs, règles d’alerte, politiques et configuration. Il ne peut pas modifier les fournisseurs. |
| `manage`            | Aussi connecter, reconnecter et supprimer des comptes, configurer un agent de programmation avec une nouvelle clé virtuelle et exécuter les autres actions de gestion. |

Commencez par `read`. Choisissez un niveau supérieur uniquement si la tâche l’exige.

Le niveau ne limite que le serveur MCP. Les [autorisations](/fr/guide/gateway/access#roles) de la connexion limitent chaque appel. Un agent qui peut exécuter des commandes avec votre compte utilisateur peut aussi utiliser directement votre connexion enregistrée.

## Donner à l’agent sa propre connexion {#access}

Une session personnelle prend fin au bout de 12 heures et dispose de toutes vos autorisations. Pour un agent, créez un [compte de service](/fr/guide/gateway/access#service-accounts) avec une date d’expiration et uniquement les autorisations dont il a besoin :

```bash
expires="$(date -u -d '+90 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "<workspace-id>" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view"],ExpiresAt:$expires}' |
  delino-gateway rpc service.create --input - --json > service.json
```

Sous macOS, utilisez `date -u -v+90d +%Y-%m-%dT%H:%M:%SZ` pour la première ligne. Enregistrez ensuite le jeton sur l’ordinateur de l’agent, avec son compte utilisateur, puis supprimez le fichier :

```bash
jq -er '.Token' service.json |
  delino-gateway login --token --save --url https://gateway.example.org
```

| Niveau      | Autorisations nécessaires              |
| ----------- | -------------------------------------- |
| `read`      | `view`                                 |
| `configure` | `view`, `manage`, `manage_keys`        |
| `manage`    | `view`, `use`, `manage`, `manage_keys` |

- Le jeton enregistré remplace votre propre connexion enregistrée pour la même passerelle. Si vous avez besoin des deux, exécutez l’agent avec un compte utilisateur distinct sur l’ordinateur.
- Un compte de service agit au nom de la personne qui l’a créé. Il peut utiliser et connecter vos [propres comptes](/fr/guide/gateway/account-pools).
- Pour mettre fin à l’accès, utilisez `service.revoke`. Les clés virtuelles que le compte de service a créées pour lui-même cessent de fonctionner en même temps.
- Pour Gateway Cloud, suivez [Donner à un programme son propre accès](/fr/guide/gateway/cloud#service-tokens).

## Approbations {#approvals}

L’agent a besoin de votre approbation avant d’effectuer l’une de ces opérations :

- Supprimer un élément, par exemple un compte.
- Créer une clé virtuelle ou accorder un accès.
- Remplacer une politique, les règles d’alerte ou l’intégralité de la configuration.
- Exécuter une action de gestion qui relève du niveau `manage`.

Si le client peut afficher une boîte de dialogue, il vous montre la modification et vous demande votre approbation. Sinon, l’agent reçoit un aperçu et une valeur de confirmation. Cette valeur est utilisable une seule fois, pendant 10 minutes et uniquement pour cette modification précise. L’agent doit d’abord vous montrer l’aperçu.

Pour modifier une politique, l’agent utilise l’outil `set_policy`, qui vous montre la nouvelle politique et celle qu’elle remplace. L’outil général `run_action` refuse `policy.set`.

**Avertissement :** Sans boîte de dialogue, la passerelle ne peut pas vérifier que l’agent vous a demandé votre accord. Utilisez les demandes d’autorisation de votre client pour les outils qui effectuent des modifications.

Ces tâches vous reviennent toujours :

- Déclarer qu’un compte est le vôtre et que les conditions du fournisseur autorisent son utilisation par l’intermédiaire d’une passerelle.
- Vous connecter, souscrire un forfait et accepter des conditions.
- Décider de relever des limites ou d’envoyer des requêtes payantes.

## Comment garder la clé hors de la conversation {#keys}

Lorsqu’un agent connecte un compte, la clé passe de votre navigateur à la passerelle. L’agent ne la voit jamais :

1. L’agent sélectionne le service, le nom et le pool. Une page s’ouvre sur votre ordinateur, à une adresse aléatoire sur `127.0.0.1`.
2. Vous créez une clé chez le fournisseur, vous la collez dans la page et vous confirmez la déclaration relative au compte.
3. La passerelle enregistre la clé sous forme chiffrée. L’agent ne reçoit que le résultat de la vérification et les étapes suivantes.

La page accepte un seul envoi et se ferme après 10 minutes. Elle n’est accessible que sur l’ordinateur où le serveur MCP s’exécute.

- Pour OpenRouter, l’agent peut lancer la procédure de connexion. Vous approuvez alors une nouvelle clé au lieu d’en copier une.
- Lorsque l’agent configure un agent de programmation, la clé virtuelle est placée dans un fichier privé. L’agent ne reçoit que son identifiant.
- Le serveur refuse une entrée qui contient un secret et masque les secrets dans les résultats.

N’envoyez pas de clé dans la conversation. Si vous l’avez fait, supprimez la clé chez le fournisseur et créez-en une nouvelle.

## Installer la compétence pour agents {#skill}

La compétence indique à un agent les procédures habituelles, les règles relatives aux secrets et les tâches qui nécessitent votre intervention. Elle aide aussi un agent qui n’utilise que la CLI. La première commande l’installe et la seconde affiche son contenu :

```bash
delino-gateway skill install claude-code
delino-gateway skill
```

Utilisez `--undo` pour supprimer la compétence et `--dry-run` pour consulter d’abord le fichier. La commande ne remplace pas une autre compétence du même nom.

Si le répertoire des compétences du client a changé après l’installation, une nouvelle installation s’arrête et affiche l’ancien fichier. Exécutez d’abord `skill install` avec `--undo`, qui supprime l’ancien fichier. Installez ensuite de nouveau la compétence.

## Utiliser un autre programme {#api}

- `delino-gateway actions --json` renvoie toutes les actions de gestion avec leur autorisation, leur schéma d’entrée et un exemple. Un autre programme peut appeler [`action.describe`](/fr/guide/gateway/cli#actions). `Destructive` signale une action qui nécessite l’approbation d’une personne. La commande utilise votre [connexion enregistrée](/fr/guide/gateway/cli#saved-login) ou `DELINO_GATEWAY_TOKEN`.
- `GET /llms.txt` sur la passerelle est un court texte public destiné aux agents. Il ne contient aucune donnée sur votre installation.

## Étapes suivantes

- [Pools de vos propres comptes](/fr/guide/gateway/account-pools) décrit les comptes qu’un agent peut connecter.
- [Utilisateurs et accès](/fr/guide/gateway/access) décrit les comptes de service et le journal d’audit.
- [Référence des commandes](/fr/guide/gateway/cli) répertorie toutes les commandes.
