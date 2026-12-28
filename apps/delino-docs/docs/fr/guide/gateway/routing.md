# Alias et routage

Un alias est le nom de modèle que les applications envoient. Ses routes indiquent à la passerelle quels fournisseurs et modèles peuvent répondre, dans quel ordre et à quel prix.

Pour modifier les alias, vous devez disposer de l’autorisation `manage` dans l’espace de travail.

## Associer un alias {#bind}

Dans la console :

1. Ouvrez **Alias**, puis sélectionnez **Associer un alias**.
2. Saisissez le **Nom de l’alias** et les valeurs de la première route. Pour utiliser un [pool de vos propres comptes](/fr/guide/gateway/account-pools), sélectionnez **Pool de comptes** sous **Router vers** et saisissez le nom du pool.
3. Pour ajouter une autre route, sélectionnez **+ Ajouter une route de repli**. Utilisez **Monter** et **Descendre** pour modifier l’ordre.
4. Sélectionnez **Associer un alias**.

Avec la CLI :

```bash
printf '%s\n' '{
  "Name": "coding",
  "Routes": [
    {
      "Provider": "openai",
      "Key": "service",
      "Model": "<upstream-model>",
      "Context": 128000,
      "Features": ["streaming", "tools", "structured_outputs"],
      "InputUSD": "<usd-per-input-token>",
      "OutputUSD": "<usd-per-output-token>"
    },
    {
      "Provider": "openrouter",
      "Key": "openrouter-service",
      "Model": "<fallback-model>",
      "Context": 128000,
      "Features": ["streaming", "tools", "structured_outputs"],
      "InputUSD": "<usd-per-input-token>",
      "OutputUSD": "<usd-per-output-token>"
    }
  ]
}' | delino-gateway rpc alias.set --input -
```

`alias.set` remplace l’intégralité de l’alias. Le formulaire de la console n’affiche qu’une partie des paramètres et conserve ceux qu’il n’affiche pas. Si vous remplacez le fournisseur d’une route par un pool, le formulaire supprime les paramètres qu’une route vers un pool [ne peut pas avoir](/fr/guide/gateway/account-pools#pool).

Pour les chemins Gemini, le nom de l’alias fait partie de l’URL. Utilisez uniquement des lettres, des chiffres et les caractères `.`, `_` et `-` dans ce nom.

### Champs d’une route {#route-fields}

| Champ                                          | Signification                                                                                                                                                                                                             |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Provider`                                     | Nom du fournisseur. Obligatoire, sauf pour une route avec `Pool`.                                                                                                                                                         |
| `Model`                                        | Identifiant du modèle chez le fournisseur. Obligatoire.                                                                                                                                                                   |
| `Key`                                          | Nom de la clé du fournisseur. Obligatoire si le fournisseur exige une clé.                                                                                                                                                |
| `Pool`                                         | Nom d’un [pool de vos propres comptes](/fr/guide/gateway/account-pools#pool). Il remplace `Provider` et `Key`.                                                                                                            |
| `Context`                                      | Taille du contexte en jetons. Pour un fournisseur réel, définissez-la ici ou dans le catalogue de modèles. Sans cette valeur, la passerelle refuse la route avec le code `context_limit`. Une route simulée utilise 8192. |
| `Features`                                     | Fonctionnalités prises en charge par le modèle : `streaming`, `tools`, `structured_outputs`, `images`, `reasoning`. Si une requête nécessite une fonctionnalité absente de la liste, la passerelle refuse la route.       |
| `InputUSD`, `OutputUSD`                        | Prix en USD par jeton.                                                                                                                                                                                                    |
| `CachedUSD`, `CacheWriteUSD`, `ReasoningUSD`   | Prix des lectures et écritures en cache et du raisonnement. Par défaut : prix d’entrée pour le cache ([exceptions](#price-tiers)), de sortie pour le raisonnement.                                                        |
| `Tiers`                                        | [Tarifs plus élevés](#price-tiers) pour les requêtes dont l’entrée est volumineuse.                                                                                                                                       |
| `ImageUSD`, `AudioSecondUSD`, `VideoSecondUSD` | Prix par image, par seconde d’audio et par seconde de vidéo.                                                                                                                                                              |
| `Free`                                         | `true` si la route est gratuite. Ce champ ne peut pas être combiné avec un prix.                                                                                                                                          |
| `Priority`, `KeyPriority`                      | Ordre des routes. Le nombre le plus bas passe en premier. La valeur par défaut est 0.                                                                                                                                     |
| `Weight`                                       | Part des requêtes attribuée à chaque route de même priorité.                                                                                                                                                              |
| `TimeoutSeconds`                               | Délai maximal d’une tentative sur cette route. La valeur par défaut est de 120 secondes. Le délai maximal de l’espace de travail s’applique également.                                                                    |
| `Region`, `RetentionDays`                      | Informations sur la route que les [règles d’accès](/fr/guide/gateway/policies#access) peuvent contrôler. La passerelle ne les vérifie pas.                                                                                |
| `Version`                                      | Nom de la version du modèle. Le [cache des résultats](/fr/guide/gateway/configuration#cache) en a besoin.                                                                                                                 |
| `ExpectedOutput`, `BytesPerToken`              | Valeurs utilisées pour estimer le coût. Les valeurs par défaut sont de 256 jetons de sortie et de 4 octets par jeton.                                                                                                     |

**Une route dont le prix est inconnu ne fonctionne pas.** La passerelle ne peut pas vérifier un budget sans connaître le prix. Elle répond donc avec le code `price_unknown`. Pour de nombreux fournisseurs, le [catalogue de modèles](/fr/guide/gateway/providers#models) fournit les prix. Pour les autres, définissez les prix ou indiquez que la route est gratuite. Un administrateur peut autoriser les prix inconnus avec `AllowUnknownPrice` dans la [configuration de l’espace de travail](/fr/guide/gateway/configuration#settings).

La passerelle se fie aux valeurs que vous indiquez pour `Free` et la liste des fonctionnalités. Vérifiez-les dans la documentation du fournisseur.

### Tarifs pour les entrées volumineuses {#price-tiers}

Certains modèles coûtent plus cher au-delà d’une certaine taille d’entrée. Le champ `Tiers` décrit ces tarifs. Dans cet exemple, une requête comportant plus de 200 000 jetons d’entrée utilise les tarifs plus élevés pour tous ses jetons :

```json
{
  "InputUSD": "0.000002",
  "OutputUSD": "0.000012",
  "CachedUSD": "0.0000002",
  "Tiers": [
    {
      "AboveInput": 200000,
      "InputUSD": "0.000004",
      "OutputUSD": "0.000018",
      "CachedUSD": "0.0000004"
    }
  ]
}
```

- La taille de l’entrée inclut les lectures et les écritures dans le cache. La passerelle utilise le palier le plus élevé que la requête dépasse.
- Une route peut comporter jusqu’à 16 paliers, avec des valeurs de `AboveInput` croissantes.
- Un palier sans `InputUSD` ou `OutputUSD` conserve le tarif habituel pour l’entrée ou la sortie correspondante. Un palier qui définit un prix d’entrée, mais pas de prix pour le cache, applique son prix d’entrée au cache.
- Anthropic indique les écritures dans le cache dans `cache_creation_input_tokens`, avec une durée de vie de 5 minutes ou d’une heure. Sans `CacheWriteUSD`, une écriture de 5 minutes coûte 1,25 fois le prix d’entrée. Une écriture d’une heure coûte 2 fois le prix d’entrée, ou `CacheWriteUSD` si ce tarif est plus élevé. Avec un `CacheWriteUSD` égal à `0`, toutes les écritures sont gratuites. Ces prix s’appliquent à tous les fournisseurs qui indiquent les écritures dans le cache de cette manière. Si votre fournisseur facture un autre tarif, saisissez-le dans `CacheWriteUSD`.
- Toutes les autres écritures dans le cache coûtent `CacheWriteUSD` ou, à défaut, le prix d’entrée.
- `CacheWriteUSD` et `Tiers` nécessitent une version ultérieure à la 0.3.0. Les prix selon la durée de vie du cache nécessitent une version ultérieure à la 0.6.4.

Les prix d’une route sont prioritaires sur ceux du catalogue de modèles. Si une route définit `InputUSD`, la passerelle n’utilise pas les prix du cache ni les paliers du catalogue pour cette route.

## Tester la route avant d’envoyer du trafic {#simulate}

Une simulation aboutit à la même décision qu’une requête réelle, mais n’envoie rien et ne réserve rien.

Dans la console, ouvrez **Alias**, puis l’onglet **Simulateur et estimation des coûts**. Saisissez l’identifiant de la clé virtuelle (et non le jeton), l’alias et une entrée. Sélectionnez **Simuler le routage** ou **Estimer le coût**.

Avec la CLI :

```bash
printf '%s\n' '{"Key":"<virtual-key-id>","Model":"coding","Text":"Hello"}' |
  delino-gateway rpc simulate --input - --json |
  jq '{Routes: [.Routes[]? | {Provider, Model, Cost}], Denied, Denial, Selected}'
```

- `Routes` répertorie les routes autorisées dans leur ordre d’utilisation. `Cost` est l’estimation en micro-USD.
- `Denied` répertorie chaque route refusée et les [motifs du refus](/fr/guide/gateway/troubleshooting#denied).
- `Selected` est l’indice de la route que les limites autorisent actuellement, ou `-1`.

Pour simuler une requête complète, envoyez `Path` et `Body` au lieu de `Text`. Par exemple, un corps contenant `"stream": true` permet de voir si la route prend en charge le streaming.

## Comment la passerelle sélectionne une route {#order}

Pour chaque requête, la passerelle élimine les routes que la requête ne peut pas utiliser. Elle trie ensuite les autres routes selon les critères suivants, dans cet ordre :

1. Le modèle de la première [règle de routage](#rules) qui correspond à la requête.
2. La dernière clé de fournisseur qui a servi la même [session](#sessions).
3. `Priority`, puis `KeyPriority`.
4. La stratégie de l’alias.
5. Le quota restant indiqué par le fournisseur.
6. Le poids.
7. L’ordre dans la liste.

La stratégie d’un alias correspond à l’une des valeurs suivantes de `Strategy` :

| Stratégie               | Ordre entre les routes de même priorité                                               |
| ----------------------- | ------------------------------------------------------------------------------------- |
| `priority` (par défaut) | Aucune règle supplémentaire.                                                          |
| `cost`                  | Coût estimé le plus bas en premier.                                                   |
| `latency`               | Latence moyenne la plus faible en premier. Les routes sans mesure passent en dernier. |
| `availability`          | Taux de réussite le plus élevé en premier.                                            |

Pour envoyer environ 10 % des requêtes à un nouveau modèle, attribuez à deux routes la même priorité et des poids de 90 et 10.

Si la première route a atteint ses limites, par exemple le budget de son fournisseur, la passerelle utilise la route suivante dans l’ordre établi.

Une route vers un pool peut utiliser plusieurs comptes. La [stratégie du pool](/fr/guide/gateway/account-pools#pool) détermine leur ordre, et les routes qui la précèdent ou la suivent conservent leur place dans la liste.

### Sessions {#sessions}

Une session correspond à une conversation d’un client. La passerelle maintient la session sur la clé du fournisseur qui l’a servie en dernier afin que le fournisseur puisse réutiliser son cache de prompts. Si cette clé ne peut pas traiter une requête, la passerelle utilise une autre route autorisée et transfère la session à la clé qui réussit à traiter la requête. Une session se termine après 24 heures sans requête réussie.

La passerelle utilise le premier des identifiants suivants qu’elle trouve :

| Client                         | Identifiant                                                                                       |
| ------------------------------ | ------------------------------------------------------------------------------------------------- |
| Votre application              | En-tête `X-Delino-Gateway-Session`                                                                |
| Claude Code                    | En-tête `X-Claude-Code-Session-Id`                                                                |
| OpenCode                       | En-tête `X-OpenCode-Session`                                                                      |
| Codex                          | En-tête `Session-Id` ou `Session_id`                                                              |
| Claude Code                    | `session_id` dans la chaîne JSON de `metadata.user_id` dans le corps d’une requête `/v1/messages` |
| Codex et autres clients OpenAI | `prompt_cache_key` dans le corps d’une requête `/v1/responses` ou `/v1/chat/completions`          |

- Les sessions sont distinctes pour chaque espace de travail, clé virtuelle et alias. La passerelle ne stocke qu’un hachage de l’identifiant.
- La passerelle ignore les identifiants de plus de 512 octets. Une simple valeur `metadata.user_id` ne sélectionne pas de session.
- Une session ne permet jamais de passer outre une politique, une limite ou le blocage d’une clé de fournisseur.
- La passerelle ne transmet pas ces en-têtes. Si un fournisseur possède un [`SessionHeader`](/fr/guide/gateway/providers#fields) ou se trouve sur `opencode.ai`, la passerelle lui envoie un pseudonyme de la session.

### Règles de routage {#rules}

Une règle privilégie un modèle de l’alias lorsque toutes ses conditions sont remplies. Les autres routes restent disponibles en cas de basculement.

```json
{
  "Name": "assistant",
  "Routes": [
    { "Provider": "demo", "Model": "small" },
    { "Provider": "demo", "Model": "large" }
  ],
  "Rules": [
    { "Name": "review", "Model": "large", "Task": "review" },
    { "Name": "sql", "Model": "large", "Keywords": ["select ", "join "] },
    { "Name": "long", "Model": "large", "MinComplexity": 2000 }
  ]
}
```

- `Task` est comparé à l’en-tête `X-Delino-Gateway-Task`.
- `Keywords` correspond si l’entrée contient l’un des mots. La comparaison ne tient pas compte de la casse.
- `MinComplexity` est la taille minimale de l’entrée en nombre estimé de jetons, à raison de 4 octets par jeton.

La passerelle évalue les règles dans l’ordre de la liste. Le formulaire de la console n’affiche ni les règles ni les stratégies. Définissez-les avec la CLI ou dans la [configuration YAML](/fr/guide/gateway/configuration).

### Alias exclusivement locaux {#local-only}

Avec `"LocalOnly": true`, la passerelle accepte uniquement les routes vers des fournisseurs marqués comme locaux ou vers des fournisseurs simulés. Elle refuse d’enregistrer un alias qui comporte une autre route.

## Basculement {#fallback}

La passerelle essaie la route suivante après les échecs suivants :

- Le fournisseur répond avec le statut 401, 402, 403 ou 429, ou avec un statut compris entre 500 et 599.
- La passerelle ne parvient pas à se connecter au fournisseur.
- La passerelle ne parvient pas à lire la clé du fournisseur dans son coffre de secrets.

Après un statut 401, 402 ou 403, la passerelle ne réutilise pas la même clé de fournisseur pour la requête. Il en va de même lorsqu’un statut 429 indique que le quota du compte est épuisé. Après un autre type de statut 429 ou une erreur serveur, elle peut utiliser un autre modèle avec la même clé.

Elle n’essaie pas d’autre route dans les cas suivants :

- Le fournisseur refuse la requête avec un autre statut, comme 400, 404 ou 422. La passerelle renvoie ce statut avec le code `upstream_failure`.
- La requête fait référence à une réponse stockée, à un fichier, à un lot ou à une vidéo. Elle reste associée à la clé du fournisseur propriétaire de cet objet.
- La réponse a déjà commencé, même si seul un commentaire de flux a été envoyé.
- La passerelle a envoyé la requête, mais la connexion a été interrompue ou le délai d’attente a expiré. Le fournisseur a peut-être effectué le travail, et une deuxième requête pourrait donc doubler le coût. Le code est `uncertain` ou `timeout`. Consultez [Régulariser une requête au coût incertain](/fr/guide/gateway/usage#settle).

Si toutes les routes autorisées échouent, l’application reçoit l’erreur la plus utile selon l’ordre de priorité suivant : une limite de débit, une panne, un compte sans solde ou sans quota, un refus, puis une clé de fournisseur rejetée. En cas de limite de débit ou de compte sans quota, `Retry-After` indique le nombre de secondes avant qu’une première route redevienne disponible. Si toutes les routes sont uniquement en attente de l’expiration d’un tel délai, la passerelle répond avec le statut 429 et `Retry-After`, sans appeler de fournisseur.

Le journal des requêtes affiche chaque tentative avec son statut, sa durée et le fournisseur suivant.

## État de santé et rétablissement {#health}

La passerelle enregistre le résultat de chaque tentative réelle pour chaque fournisseur et chaque modèle.

- Après 3 échecs consécutifs (erreurs serveur ou expirations du délai d’attente), le modèle est considéré comme défaillant. La passerelle refuse alors ses routes pendant un certain temps avec le motif `provider_unhealthy`.
- Après le rejet d’une clé de fournisseur ou l’épuisement des ressources d’un compte, la passerelle [bloque la clé](#blocked-keys) pendant un certain temps. Le motif est `key_unavailable`. Ces résultats ne comptent pas comme des échecs du modèle.
- Si le fournisseur indique son quota restant dans les en-têtes de réponse, la passerelle refuse toute route dont le quota est insuffisant jusqu’à l’heure de réinitialisation. Le motif est `quota_exhausted`. Si la passerelle ne peut pas lire l’heure de réinitialisation, elle ignore le quota au bout d’une minute.

**Un modèle défaillant est réessayé après un délai d’attente.** Le délai commence au dernier échec et dure une minute, ou la valeur de `Health.KeyCooldown`. Ensuite, une requête essaie le modèle. Si cet essai échoue, le délai suivant est deux fois plus long, jusqu’à 1 heure au maximum. Le modèle redevient sain après `Health.Recoveries` réussites. Tant que toutes les routes capables de traiter une requête attendent ainsi, la passerelle répond avec le statut 429, le code `rate_limit` et `Retry-After`, sans appeler de fournisseur. Dans la version 0.7.1 et les versions antérieures, le temps ne suffit pas à rétablir un modèle ; seule une sonde de santé réussie le rétablit.

Une sonde de santé peut rétablir un modèle avant qu’une requête ait à l’essayer. Les sondes sont désactivées par défaut. Pour les activer :

1. Ajoutez `/v1/models` aux `Operations` du fournisseur. La sonde consulte ce chemin et recherche l’identifiant du modèle dans la liste.
2. Définissez un intervalle entre les sondes dans la [configuration de l’espace de travail](/fr/guide/gateway/configuration). Les durées sont exprimées en nanosecondes. Cet exemple vérifie chaque modèle toutes les 30 secondes :

   ```yaml
   Health:
     Failures: 3
     Recoveries: 1
     ProbeInterval: 30000000000
     KeyCooldown: 60000000000
   ```

Une sonde nécessite une liste de modèles au format OpenAI avec une authentification par jeton Bearer. Elle n’utilise jamais une clé de fournisseur soumise à une restriction `Users` ou `Keys`. Si la politique de l’espace de travail impose des restrictions sur les `CIDRs`, la liste doit contenir `127.0.0.1`, car la sonde utilise cette adresse. Les API natives d’Anthropic et de Gemini ne proposent pas de telle liste. Pour ces fournisseurs, n’ajoutez pas `/v1/models`, car le rejet de la sonde bloquerait la clé.

Dans la version 0.7.1 et les versions antérieures, définissez `Failures` sur une valeur élevée, par exemple `1000000`, pour les fournisseurs que vous ne pouvez pas sonder. Si un modèle est déjà défaillant et que vous ne pouvez pas utiliser de sondes, enregistrez le même point de terminaison comme fournisseur sous un nouveau nom, ajoutez sa clé et associez-lui les routes.

### Clés de fournisseur bloquées {#blocked-keys}

La réponse d’un fournisseur peut entraîner le blocage d’une clé de fournisseur pour toutes les requêtes. `credential.list` affiche la cause dans `Block.Reason` et la fin du blocage dans `Block.Until` :

| Motif          | Réponse du fournisseur                                                                                                 | Durée                                                                                                                           |
| -------------- | ---------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `throttled`    | 429                                                                                                                    | Durée indiquée par le fournisseur. À défaut, une minute, puis le double à chaque nouveau refus, jusqu’à un maximum de 1 heure.  |
| `unauthorized` | 401                                                                                                                    | Une minute.                                                                                                                     |
| `exhausted`    | 402, ou 403 ou 429 avec un code d’erreur connu indiquant un solde insuffisant, un quota épuisé ou un abonnement expiré | Durée indiquée dans `Retry-After`. À défaut, 10 minutes, puis le double à chaque nouveau refus, jusqu’à un maximum de 6 heures. |

- Si le fournisseur indique une durée plus longue, la passerelle la limite à 24 heures.
- `Health.KeyCooldown` dans la [configuration de l’espace de travail](/fr/guide/gateway/configuration) permet de modifier la durée d’une minute. Le premier blocage pour le motif `exhausted` dure 10 fois cette valeur.
- Tout autre statut 403 entraîne uniquement le refus de la requête concernée et ne bloque pas la clé.
- Une requête réussie met fin au blocage. Après avoir rechargé le compte ou renouvelé un abonnement, [enregistrez à nouveau la clé du fournisseur](/fr/guide/gateway/providers#rotate) sous le même nom pour mettre fin au blocage immédiatement.

### Consulter l’état de santé

Pour consulter l’état de santé des modèles, ouvrez **Fournisseurs**. Avec la CLI, utilisez `provider.list` : `Status` vaut `healthy`, `unhealthy`, `stale` (aucun résultat au cours de la dernière heure) ou `unknown`.

## Étapes suivantes

- [Politiques et budgets](/fr/guide/gateway/policies) explique comment restreindre l’accès aux routes.
- [Clés virtuelles](/fr/guide/gateway/virtual-keys) explique comment donner accès aux applications.
