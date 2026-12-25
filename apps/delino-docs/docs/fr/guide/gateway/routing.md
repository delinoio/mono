# Alias et routage

Un alias est le nom de modèle envoyé par les applications. Ses routes indiquent à la passerelle quels fournisseurs et modèles peuvent répondre, dans quel ordre et à quel prix.

Pour modifier les alias, vous devez disposer de l’autorisation `manage` dans l’espace de travail.

## Associer un alias

Dans la console :

1. Ouvrez **Alias**, puis sélectionnez **Associer un alias**.
2. Saisissez le **Nom de l’alias** et les valeurs de la première route.
3. Pour ajouter une autre route, sélectionnez **+ Ajouter une route de secours**. Utilisez **Monter** et **Descendre** pour modifier l’ordre.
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

`alias.set` remplace l’intégralité de l’alias. Le formulaire de la console n’affiche qu’une partie des paramètres et conserve ceux qu’il n’affiche pas.

Pour les chemins Gemini, le nom de l’alias fait partie de l’URL. Utilisez uniquement des lettres, des chiffres et les caractères `.`, `_` et `-` dans ce nom.

### Champs des routes {#route-fields}

| Champ                                          | Signification                                                                                                                                                                                                                  |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `Provider`                                     | Nom du fournisseur. Obligatoire.                                                                                                                                                                                               |
| `Model`                                        | Identifiant du modèle chez le fournisseur. Obligatoire.                                                                                                                                                                        |
| `Key`                                          | Nom de la clé du fournisseur. Obligatoire si le fournisseur exige une clé.                                                                                                                                                     |
| `Context`                                      | Taille du contexte en jetons. Pour un fournisseur réel, définissez-la ici ou dans le catalogue de modèles. En l’absence de valeur, la passerelle refuse la route avec le code `context_limit`. Une route simulée utilise 8192. |
| `Features`                                     | Fonctionnalités prises en charge par le modèle : `streaming`, `tools`, `structured_outputs`, `images`, `reasoning`. Si une requête nécessite une fonctionnalité absente de la liste, la passerelle refuse la route.            |
| `InputUSD`, `OutputUSD`                        | Prix en USD par jeton.                                                                                                                                                                                                         |
| `CachedUSD`, `ReasoningUSD`                    | Prix des jetons d’entrée mis en cache et des jetons de raisonnement. Par défaut, les prix d’entrée et de sortie s’appliquent respectivement.                                                                                   |
| `ImageUSD`, `AudioSecondUSD`, `VideoSecondUSD` | Prix par image, par seconde d’audio et par seconde de vidéo.                                                                                                                                                                   |
| `Free`                                         | `true` si la route est gratuite. Vous ne pouvez pas combiner ce paramètre avec un prix.                                                                                                                                        |
| `Priority`, `KeyPriority`                      | Ordre des routes. Le nombre le plus faible passe en premier. La valeur par défaut est 0.                                                                                                                                       |
| `Weight`                                       | Répartition des requêtes entre les routes de même priorité.                                                                                                                                                                    |
| `TimeoutSeconds`                               | Délai maximal d’une tentative sur cette route. La valeur par défaut est de 120 secondes. Le délai maximal de l’espace de travail s’applique également.                                                                         |
| `Region`, `RetentionDays`                      | Informations sur la route que les [règles d’accès](/fr/guide/gateway/policies#access) peuvent contrôler. La passerelle ne les vérifie pas.                                                                                     |
| `Version`                                      | Nom de la version du modèle. Le [cache des résultats](/fr/guide/gateway/configuration#cache) en a besoin.                                                                                                                      |
| `ExpectedOutput`, `BytesPerToken`              | Valeurs utilisées pour estimer le coût. Les valeurs par défaut sont de 256 jetons de sortie et de 4 octets par jeton.                                                                                                          |

**Une route dont le prix est inconnu ne fonctionne pas.** La passerelle ne peut pas vérifier un budget sans connaître le prix ; elle renvoie donc `price_unknown`. Définissez les prix ou indiquez que la route est gratuite. Un administrateur peut autoriser les prix inconnus avec `AllowUnknownPrice` dans la [configuration de l’espace de travail](/fr/guide/gateway/configuration#settings).

C’est vous qui déclarez la valeur de `Free` et la liste des fonctionnalités. Vérifiez ces informations dans la documentation du fournisseur.

## Tester la route avant d’envoyer du trafic {#simulate}

Une simulation prend la même décision qu’une requête réelle, mais n’envoie rien et ne réserve rien.

Dans la console, ouvrez **Alias**, puis l’onglet **Simulateur et estimateur de coûts**. Saisissez l’identifiant de la clé virtuelle (et non le jeton), l’alias et une entrée. Sélectionnez **Simuler le routage** ou **Estimer le coût**.

Avec la CLI :

```bash
printf '%s\n' '{"Key":"<virtual-key-id>","Model":"coding","Text":"Hello"}' |
  delino-gateway rpc simulate --input - --json |
  jq '{Routes: [.Routes[]? | {Provider, Model, Cost}], Denied, Denial, Selected}'
```

- `Routes` répertorie les routes autorisées dans leur ordre d’utilisation. `Cost` est l’estimation en micro-USD.
- `Denied` répertorie chaque route refusée avec les [motifs du refus](/fr/guide/gateway/troubleshooting#denied).
- `Selected` est l’indice de la route que les limites permettent actuellement d’utiliser, ou `-1`.

Pour simuler une requête complète, envoyez `Path` et `Body` au lieu de `Text`. Par exemple, un corps contenant `"stream": true` permet de savoir si la route prend en charge la diffusion en continu.

## Comment la passerelle sélectionne une route {#order}

Pour chaque requête, la passerelle écarte les routes que la requête ne peut pas utiliser. Elle trie ensuite les autres routes selon les critères suivants, dans cet ordre :

1. Le modèle de la première [règle de routage](#rules) qui correspond à la requête.
2. La clé du fournisseur qui a servi la même [session](#sessions) en dernier.
3. `Priority`, puis `KeyPriority`.
4. La stratégie de l’alias.
5. Le quota restant indiqué par le fournisseur.
6. Le poids.
7. L’ordre dans la liste.

La stratégie d’un alias correspond à l’une des valeurs suivantes de `Strategy` :

| Stratégie               | Ordre entre les routes de même priorité                                               |
| ----------------------- | ------------------------------------------------------------------------------------- |
| `priority` (par défaut) | Aucune règle supplémentaire.                                                          |
| `cost`                  | Coût estimé le plus faible en premier.                                                |
| `latency`               | Latence moyenne la plus faible en premier. Les routes sans mesure passent en dernier. |
| `availability`          | Taux de réussite le plus élevé en premier.                                            |

Pour envoyer environ 10 % des requêtes à un nouveau modèle, attribuez à deux routes la même priorité et des poids de 90 et 10.

Si les limites de la première route sont atteintes, par exemple si le budget de son fournisseur est épuisé, la passerelle utilise la route suivante dans l’ordre établi.

### Sessions {#sessions}

Une session correspond à une conversation d’un client. La passerelle maintient la session sur la clé du fournisseur qui l’a servie en dernier afin que le fournisseur puisse réutiliser son cache de prompts. Si cette clé ne peut pas traiter une requête, la passerelle utilise une autre route autorisée et la session passe à la clé qui a permis de traiter la requête avec succès. Une session prend fin après 24 heures sans requête réussie.

La passerelle utilise le premier des identifiants suivants :

| Client                              | Identifiant                                                                                         |
| ----------------------------------- | --------------------------------------------------------------------------------------------------- |
| Votre application                   | En-tête `X-Delino-Gateway-Session`                                                                  |
| Claude Code                         | En-tête `X-Claude-Code-Session-Id`                                                                  |
| OpenCode                            | En-tête `X-OpenCode-Session`                                                                        |
| Codex                               | En-tête `Session-Id` ou `Session_id`                                                                |
| Claude Code                         | `session_id` dans la chaîne JSON de `metadata.user_id` dans le corps d’une requête à `/v1/messages` |
| Codex et autres clients pour OpenAI | `prompt_cache_key` dans le corps d’une requête à `/v1/responses` ou `/v1/chat/completions`          |

- Les sessions sont distinctes pour chaque espace de travail, clé virtuelle et alias. La passerelle ne conserve qu’un hachage de l’identifiant.
- La passerelle ignore les identifiants de plus de 512 octets. Une simple valeur de `metadata.user_id` ne permet pas de sélectionner une session.
- Une session ne permet jamais de contourner une politique, une limite ou le blocage d’une clé de fournisseur.
- La passerelle ne transmet pas ces en-têtes. Pour un fournisseur sur `opencode.ai`, qui exige un en-tête de session, elle envoie un pseudonyme de la session.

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

- `Task` compare la valeur à celle de l’en-tête `X-Delino-Gateway-Task`.
- `Keywords` correspond si l’entrée contient l’un des mots. La comparaison ne tient pas compte de la casse.
- `MinComplexity` est la taille minimale de l’entrée en nombre estimé de jetons, à raison de 4 octets par jeton.

La passerelle évalue les règles dans l’ordre de la liste. Le formulaire de la console n’affiche ni les règles ni les stratégies. Définissez-les avec la CLI ou dans la [configuration YAML](/fr/guide/gateway/configuration).

### Alias exclusivement locaux {#local-only}

Avec `"LocalOnly": true`, la passerelle accepte uniquement les routes vers les fournisseurs marqués comme locaux et les fournisseurs simulés. Elle refuse d’enregistrer un alias qui contient une autre route.

## Basculement {#fallback}

La passerelle essaie la route suivante après les échecs suivants :

- Le fournisseur répond avec un code d’état 401, 402, 403 ou 429, ou avec un code d’état compris entre 500 et 599.
- La passerelle ne parvient pas à se connecter au fournisseur.
- La passerelle ne parvient pas à lire la clé du fournisseur dans son coffre de secrets.

Après un code 401, 402 ou 403, la passerelle ne réutilise pas la même clé de fournisseur pour la requête. Il en va de même lorsqu’un code 429 indique que le quota du compte est épuisé. Après un autre type de code 429 ou une erreur du serveur, elle peut utiliser un autre modèle avec la même clé.

Elle n’essaie pas d’autre route dans les cas suivants :

- Le fournisseur refuse la requête avec un autre code d’état, par exemple 400, 404 ou 422. La passerelle renvoie ce code d’état accompagné du code `upstream_failure`.
- La requête fait référence à une réponse enregistrée, à un fichier, à un lot ou à une vidéo. Elle reste associée à la clé du fournisseur propriétaire de cet objet.
- L’envoi de la réponse a déjà commencé, même si seul un commentaire de flux a été envoyé.
- La passerelle a envoyé la requête, mais la connexion a été interrompue ou le délai d’attente a expiré. Le fournisseur a peut-être effectué le travail ; une deuxième requête risquerait donc de doubler le coût. Le code est `uncertain` ou `timeout`. Voir [Régler une requête au résultat incertain](/fr/guide/gateway/usage#settle).

Si toutes les routes autorisées échouent, l’application reçoit l’erreur la plus utile dans cet ordre : une limite de débit, une panne, un compte sans solde ou sans quota, un refus et une clé de fournisseur rejetée. En cas de limite de débit ou de compte sans quota, `Retry-After` indique le nombre de secondes avant que la première route soit de nouveau disponible. Si toutes les routes attendent uniquement l’expiration d’un tel délai, la passerelle répond avec le code d’état 429 et `Retry-After`, sans appeler de fournisseur.

Le journal des requêtes affiche chaque tentative avec son état, sa durée et le fournisseur suivant.

## État de santé et rétablissement {#health}

La passerelle enregistre le résultat de chaque tentative réelle pour chaque fournisseur et chaque modèle.

- Après 3 échecs consécutifs (erreurs du serveur ou expirations du délai d’attente), le modèle est considéré comme défaillant. La passerelle refuse ses routes avec le motif `provider_unhealthy`.
- Lorsqu’une clé de fournisseur est rejetée ou que les ressources d’un compte sont épuisées, la passerelle [bloque la clé](#blocked-keys) pendant un certain temps. Le motif est `key_unavailable`. Ces résultats ne comptent pas comme des échecs du modèle.
- Si le fournisseur indique son quota restant dans les en-têtes de réponse, la passerelle refuse toute route dont le quota est insuffisant jusqu’à l’heure de réinitialisation. Le motif est `quota_exhausted`. Si la passerelle ne peut pas lire l’heure de réinitialisation, elle cesse de tenir compte du quota après une minute.

**Un modèle défaillant ne se rétablit qu’après une sonde de santé réussie.** Le temps seul ne suffit pas à le rétablir et, sans sondes, le modèle reste indisponible. Les sondes sont désactivées par défaut. Activez-les avant d’utiliser un alias en production :

1. Ajoutez `/v1/models` aux `Operations` du fournisseur. La sonde consulte ce chemin et recherche l’identifiant du modèle dans la liste.
2. Définissez un intervalle entre les sondes dans la [configuration de l’espace de travail](/fr/guide/gateway/configuration). Les durées sont exprimées en nanosecondes. Dans cet exemple, chaque modèle est sondé toutes les 30 secondes :

   ```yaml
   Health:
     Failures: 3
     Recoveries: 1
     ProbeInterval: 30000000000
     KeyCooldown: 60000000000
   ```

Une sonde nécessite une liste de modèles au format OpenAI avec authentification Bearer et n’utilise jamais de clé de fournisseur soumise à une restriction `Users` ou `Keys`. Si la politique de l’espace de travail impose des restrictions sur les `CIDRs`, la liste doit contenir `127.0.0.1`, car la sonde utilise cette adresse. Les API natives d’Anthropic et de Gemini ne proposent pas de telle liste. Pour ces fournisseurs, n’ajoutez pas `/v1/models` : le refus de la sonde empêcherait l’utilisation de la clé. Définissez plutôt `Failures` sur une valeur élevée, par exemple `1000000`.

Si un modèle est déjà défaillant et que vous ne pouvez pas utiliser de sondes, enregistrez le même point de terminaison comme fournisseur sous un nouveau nom, ajoutez sa clé et associez-lui les routes.

### Clés de fournisseur bloquées {#blocked-keys}

La réponse d’un fournisseur peut entraîner le blocage d’une clé de fournisseur pour toutes les requêtes. `credential.list` indique la cause dans `Block.Reason` et la fin du blocage dans `Block.Until` :

| Motif          | Réponse du fournisseur                                                                                                         | Durée                                                                                                                       |
| -------------- | ------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------- |
| `throttled`    | 429                                                                                                                            | Durée indiquée par le fournisseur. À défaut, une minute, puis le double à chaque nouveau refus, dans la limite de 1 heure.  |
| `unauthorized` | 401                                                                                                                            | Une minute.                                                                                                                 |
| `exhausted`    | 402, ou 403 ou 429 accompagné d’un code d’erreur connu signalant un solde insuffisant, un quota épuisé ou un abonnement expiré | Durée indiquée dans `Retry-After`. À défaut, 10 minutes, puis le double à chaque nouveau refus, dans la limite de 6 heures. |

- La passerelle limite à 24 heures la durée indiquée par le fournisseur.
- `Health.KeyCooldown` dans la [configuration de l’espace de travail](/fr/guide/gateway/configuration) permet de modifier la durée d’une minute. Le premier blocage pour le motif `exhausted` dure 10 fois cette valeur.
- Tout autre code d’état 403 entraîne uniquement le refus de la requête concernée. Il ne bloque pas la clé.
- Une requête réussie met fin au blocage. Après avoir ajouté des fonds ou renouvelé un abonnement, [enregistrez de nouveau la clé du fournisseur](/fr/guide/gateway/providers#rotate) sous le même nom pour mettre immédiatement fin au blocage.

### Consulter l’état de santé

Pour consulter l’état de santé, ouvrez **Fournisseurs**. Avec la CLI, utilisez `provider.list` : `Status` prend la valeur `healthy`, `unhealthy`, `stale` (aucun résultat au cours de la dernière heure) ou `unknown`.

## Étapes suivantes

- Les [politiques et budgets](/fr/guide/gateway/policies) limitent l’accès aux routes.
- Les [clés virtuelles](/fr/guide/gateway/virtual-keys) donnent accès aux applications.
