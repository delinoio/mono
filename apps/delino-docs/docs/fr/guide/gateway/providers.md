# Fournisseurs et clés

Un fournisseur est un point de terminaison d’API en amont. Une clé de fournisseur est l’identifiant d’accès de votre compte chez ce fournisseur. Les applications ne reçoivent jamais de clé de fournisseur.

Pour modifier les fournisseurs et leurs clés, vous devez disposer de l’autorisation `manage_keys` dans l’espace de travail. Les [rôles de propriétaire et d’administrateur](/fr/guide/gateway/access#roles) disposent de cette autorisation.

**Avertissement :** Un appel à un fournisseur réel peut entraîner des frais facturés par ce fournisseur. Définissez des [limites](/fr/guide/gateway/policies) avant d’y diriger vos applications.

## Ajouter un fournisseur dans la console

1. Ouvrez **Fournisseurs**, puis sélectionnez l’onglet **Catalogue de préréglages**.
2. Recherchez le fournisseur. Si des paramètres de configuration par défaut sont disponibles pour ce fournisseur, son URL de base et le bouton **Utiliser le préréglage** s’affichent. Pour les autres entrées, sélectionnez **Configurer manuellement**.
3. Vérifiez les valeurs et modifiez-les si nécessaire :

   | Champ                                                 | Signification                                                                                                                                          |
   | ----------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
   | **Nom**                                               | Le nom utilisé par les routes. Il ne peut pas contenir `/`.                                                                                            |
   | **URL de base**                                       | L’origine de l’API, sans le chemin de l’opération. Par exemple, `https://api.openai.com`.                                                              |
   | **Fournisseur auto-hébergé**                          | Marque le fournisseur comme local. Seuls les [alias locaux uniquement](/fr/guide/gateway/routing#local-only) et les politiques vérifient ce paramètre. |
   | **Exiger une clé de fournisseur**                     | Refuse toute route sans clé de fournisseur.                                                                                                            |
   | **Chemins d’API autorisés, séparés par des virgules** | Les opérations que la passerelle peut envoyer à ce fournisseur.                                                                                        |

4. Sélectionnez **Ajouter un fournisseur**.

Un préréglage n’est qu’un ensemble de valeurs suggérées. Il ne garantit pas que votre compte peut utiliser l’API. Le [catalogue de modèles](#models) fournit les tarifs.

Un préréglage de type `subscription` est destiné à un forfait à prix fixe. Pour un tel forfait, lisez d’abord les règles du fournisseur, puis suivez [Pools de vos propres comptes](/fr/guide/gateway/account-pools). Ces préréglages nécessitent une version ultérieure à la 0.3.0.

La console ne permet d’ajouter que des fournisseurs portant un nouveau nom. Si le nom existe déjà, elle affiche **Ce fournisseur existe déjà. Choisissez un autre nom.** Pour modifier un fournisseur, utilisez la CLI.

## Ajouter un fournisseur avec la CLI

1. Recherchez les paramètres de configuration par défaut :

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, Kind, BaseURL, RequiresKey, Operations, Auth, SessionHeader, ForwardUserAgent, KeyURL}'
   ```

   Si `Auth`, `SessionHeader` ou `ForwardUserAgent` contient une valeur, copiez-la également. `KeyURL` est la page où vous créez une clé.

2. Enregistrez le fournisseur :

   ```bash
   printf '%s\n' '{
     "Name": "openai",
     "BaseURL": "https://api.openai.com",
     "RequiresKey": true,
     "Operations": ["/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/models"],
     "CreateOnly": true
   }' | delino-gateway rpc provider.set --input -
   ```

`provider.set` remplace l’intégralité du fournisseur. Avec `"CreateOnly": true`, la commande refuse un nom qui existe déjà. Lorsque vous modifiez un fournisseur, omettez `CreateOnly` et renvoyez tous les champs. Vous ne pouvez pas modifier `BaseURL` tant que le fournisseur possède une clé. Révoquez d’abord ses clés ou ajoutez un fournisseur sous un nouveau nom.

### Champs du fournisseur {#fields}

| Champ              | Valeur par défaut           | Signification                                                                                                                        |
| ------------------ | --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `Name`             | Obligatoire                 | Nom de 512 octets maximum, sans `/`.                                                                                                 |
| `BaseURL`          | Obligatoire                 | Origine HTTPS, avec un préfixe de chemin facultatif. Elle ne peut contenir ni nom d’utilisateur, ni chaîne de requête, ni fragment.  |
| `RequiresKey`      | `false`                     | Refuse toute route sans clé de fournisseur.                                                                                          |
| `Operations`       | Chat completions uniquement | [Chemins d’opérations](/fr/guide/gateway/inference-api#operations) autorisés. Sans ce champ, seul `/v1/chat/completions` fonctionne. |
| `Local`            | `false`                     | Les requêtes restent sur vos propres systèmes. N’activez cette option qu’après avoir vérifié où le fournisseur traite les requêtes.  |
| `Limits`           | Aucune                      | [Limites](/fr/guide/gateway/policies#limits) applicables à toutes les requêtes de l’espace de travail adressées à ce fournisseur.    |
| `Auth`             | En-tête de l’API native     | `bearer` envoie la clé comme jeton Bearer pour toutes les opérations.                                                                |
| `SessionHeader`    | Aucun                       | `x-opencode-session` envoie un pseudonyme de la [session](/fr/guide/gateway/routing#sessions). OpenCode Go en a besoin.              |
| `ForwardUserAgent` | `false`                     | Envoie au fournisseur le `User-Agent` du client.                                                                                     |
| `Mock`             | `false`                     | Crée un [fournisseur simulé](#mock). Il n’a ni `BaseURL` ni clé.                                                                     |
| `Steps`            | Aucune                      | Réponses prédéfinies d’un fournisseur simulé.                                                                                        |

Le HTTP non chiffré ne fonctionne que pour `localhost` et les adresses IP de bouclage, par exemple pour Ollama, LM Studio ou vLLM sur l’hôte de la passerelle. Dans un conteneur, une adresse de bouclage désigne le conteneur lui-même.

Écrivez les opérations Gemini en utilisant le texte littéral `{model}`, par exemple `/v1beta/models/{model}:generateContent`.

La passerelle envoie la clé de fournisseur dans l’en-tête de l’API native : `X-Api-Key` pour `/v1/messages`, `X-Goog-Api-Key` pour les chemins Gemini et `Authorization: Bearer` pour tous les autres chemins. Avec `"Auth": "bearer"`, elle utilise `Authorization: Bearer` pour tous les chemins. Elle ne prend pas en charge les autres mécanismes d’authentification, tels que les requêtes signées.

## Ajouter une clé de fournisseur {#keys}

Dans la console, ouvrez **Clés de fournisseur** et sélectionnez **+ Enregistrer une clé de fournisseur**. Saisissez le nom du fournisseur, un nom de clé et le secret, puis sélectionnez **Enregistrer une clé de fournisseur**.

Avec la CLI, transmettez le secret par l’entrée standard :

```bash
read -rs -p 'Provider key: ' secret
printf '%s' "$secret" |
  jq -Rs '{Name: "service", Provider: "openai", Secret: .}' |
  delino-gateway rpc credential.set --input -
unset secret
```

La passerelle chiffre le secret avec la clé d’installation. Aucune commande ni aucune page ne l’affiche à nouveau.

### Restreindre l’utilisation d’une clé de fournisseur {#restrict}

| Champ        | Signification                                                                                                                                                                                    |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `Account`    | Nom du compte en amont. Les clés ayant la même valeur `Account` comptent comme un seul compte dans les statistiques d’utilisation. Vous ne pouvez pas modifier cette valeur par la suite.        |
| `QuotaGroup` | Nom désignant les clés qui partagent un même quota en amont.                                                                                                                                     |
| `Users`      | Identifiants des utilisateurs et des comptes de service dont les clés virtuelles peuvent utiliser cette clé.                                                                                     |
| `Keys`       | Identifiants des clés virtuelles qui peuvent utiliser cette clé.                                                                                                                                 |
| `Models`     | Modèles en amont que cette clé peut appeler.                                                                                                                                                     |
| `Limits`     | [Limites](/fr/guide/gateway/policies#limits) applicables à cette clé.                                                                                                                            |
| `OwnAccount` | `true` déclare que le compte est le vôtre. Seules vos propres clés virtuelles peuvent alors utiliser cette clé. Consultez [Pools de vos propres comptes](/fr/guide/gateway/account-pools#rules). |
| `Endpoints`  | Autres fournisseurs du même hôte qui acceptent cette clé, par exemple pour un autre format d’API. Ils partagent un même quota.                                                                   |

Si vous omettez une liste, elle n’ajoute aucune restriction. Une liste vide n’autorise rien.

### Utiliser un coffre de secrets {#secret-reference}

La passerelle peut lire une clé de fournisseur depuis Vault, Infisical, AWS Secrets Manager, Google Secret Manager ou Azure Key Vault. L’opérateur enregistre le secret dans le [paramètre `SECRET_STORES`](/fr/guide/gateway/settings#secret-stores). Vous envoyez ensuite son nom de référence à la place du secret :

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

La passerelle interroge le coffre à chaque requête. Si le coffre ne répond pas, la passerelle n’utilise pas d’ancienne valeur. Elle ignore les routes de cette clé pendant 30 secondes et essaie une autre route si l’alias en possède une.

### Renouveler une clé de fournisseur {#rotate}

1. Créez une nouvelle clé chez le fournisseur.
2. Enregistrez-la sous le même nom et pour le même fournisseur. Dans la console, sélectionnez **Renouveler** sur la ligne de la clé. Les restrictions sont conservées et les nouvelles requêtes utilisent immédiatement le nouveau secret.
3. Révoquez l’ancienne clé chez le fournisseur.

### Révoquer une clé de fournisseur {#revoke}

Dans la console, sélectionnez **Révoquer**. Avec la CLI :

```bash
printf '%s\n' '{"Name":"service"}' |
  delino-gateway rpc credential.revoke --input -
```

**Avertissement :** Cette commande supprime également toutes les routes qui utilisent la clé. Tout alias qui ne possède aucune autre route est supprimé. Si vous enregistrez ultérieurement une clé sous le même nom, vous devrez de nouveau associer les routes.

## Catalogue de modèles et tarifs {#models}

Le catalogue d’un espace de travail contient la taille du contexte, les tarifs, les fonctionnalités et la date de retrait des modèles. La passerelle utilise ces valeurs pour les routes qui ne les précisent pas.

Pour chaque valeur, la passerelle utilise la première de ces sources qui la contient :

1. **Votre valeur :** Celle que vous définissez dans la console ou avec `model.set`.
2. **Le fournisseur :** La passerelle lit la liste des modèles du fournisseur une fois par jour, ainsi que peu après l’enregistrement d’une nouvelle clé de fournisseur. Les `Operations` du fournisseur doivent contenir `/v1/models`.
3. **models.dev :** Le catalogue public de [models.dev](https://models.dev) contient des tarifs, des tailles de contexte et des fonctionnalités. La passerelle l’utilise pour un fournisseur dont l’URL de base est celle d’un préréglage.

La passerelle télécharge le catalogue de models.dev au maximum une fois par jour. La requête ne contient aucune donnée sur votre installation. Sans accès à Internet, la passerelle utilise la copie incluse dans sa version. Le [paramètre `MODELS_DEV_URL`](/fr/guide/gateway/settings) vous permet de choisir un miroir ou d’arrêter le téléchargement. Les mises à jour quotidiennes nécessitent une version ultérieure à la 0.3.0.

Pour lire immédiatement la liste des modèles d’un fournisseur, ouvrez **Modèles** et sélectionnez **Synchroniser les modèles**, ou utilisez la CLI :

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- La synchronisation lit `<BaseURL>/v1/models` avec un jeton Bearer et attend une liste au format OpenAI. Elle ne fonctionne pas avec les listes de modèles natives d’Anthropic et de Gemini.
- La plupart des fournisseurs ne renvoient que les identifiants des modèles. OpenRouter renvoie également les tarifs, les tailles de contexte et les fonctionnalités. Pour un fournisseur présent dans models.dev, la passerelle ajoute ces valeurs. Pour les autres fournisseurs, ajoutez-les au modèle ou à la route.
- Si une synchronisation que vous avez lancée échoue, la passerelle marque tous les modèles de ce fournisseur comme obsolètes et refuse les routes vers ces modèles avec le motif `stale_model`. Corrigez le problème et relancez la synchronisation. Les modèles absents du catalogue ne sont pas concernés. Si la synchronisation quotidienne échoue, la dernière liste reste utilisée.
- La synchronisation quotidienne n’utilise jamais une clé de fournisseur partagée soumise à une restriction `Users` ou `Keys`. Si un fournisseur ne possède que de telles clés, lancez vous-même la synchronisation.

Pour ajouter ou corriger des valeurs, sélectionnez **+ Mettre à jour un modèle** ou utilisez la CLI. Les tarifs sont exprimés en USD par jeton, sous forme de chaînes décimales. Par exemple, 2,50 USD par million de jetons correspond à `0.0000025`.

```bash
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "InputUSD": "<usd-per-input-token>",
  "OutputUSD": "<usd-per-output-token>",
  "Context": 128000,
  "Features": ["streaming", "tools", "structured_outputs"]
}' | delino-gateway rpc model.set --input -
```

Vous pouvez également définir `CachedUSD`, `CacheWriteUSD` et [`Tiers`](/fr/guide/gateway/routing#price-tiers). Si vous définissez `InputUSD`, définissez aussi les tarifs du cache, car ceux des autres sources ne s’appliquent alors plus. Une valeur que vous définissez est conservée même si une synchronisation ultérieure indique une autre valeur. Pour revenir à la valeur de la source suivante, indiquez le nom du champ dans `Clear` :

```bash
printf '%s\n' '{"Provider":"openai","ID":"<upstream-model>","Clear":["InputUSD"]}' |
  delino-gateway rpc model.set --input -
```

`model.list` affiche la source de chaque valeur dans `Fields` et les valeurs qui ne sont pas utilisées dans `Hidden`. Ce comportement nécessite une version ultérieure à la 0.3.0.

### Examiner les changements de tarif importants {#price-review}

Une synchronisation applique immédiatement le premier tarif d’un modèle et les petits changements de tarif. Un changement attend votre décision s’il ramène un tarif à zéro, s’il le multiplie par plus de 4 ou s’il le divise par plus de 4. En attendant, le tarif actuel reste en vigueur.

Dans la console, ouvrez **Modèles**. Si un changement est en attente, le tableau **Changements de prix à examiner** affiche le tarif actuel et le nouveau tarif par million de jetons. Comparez le nouveau tarif à la page de tarifs du fournisseur, puis sélectionnez **Accepter** ou **Garder l’actuel**.

Avec la CLI :

```bash
delino-gateway rpc model.review --json |
  jq '.[] | {Provider, Model, Current, Proposed, Source, Proposal}'
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "Proposal": "<proposal>",
  "Decision": "accept"
}' | delino-gateway rpc model.resolve --input -
```

- Avec la décision `keep`, la passerelle ne vous interroge de nouveau que si le nouveau tarif change.
- Si le nouveau tarif a changé après votre lecture, la commande échoue avec le code `already_exists`. Relisez la liste.
- Un tarif que vous définissez vous-même s’applique immédiatement et met fin à l’examen.

### Tarifs nuls {#zero-prices}

La passerelle ne marque jamais une route comme gratuite simplement parce que son tarif est nul dans le catalogue.

- Pour un préréglage de type `subscription`, un tarif nul de models.dev est un tarif connu. Les requêtes fonctionnent et comptent dans les limites de jetons et de requêtes, mais pas dans un budget.
- Pour un préréglage de type `metered`, un premier tarif nul de models.dev peut aussi signifier que le tarif est absent. Le tarif reste alors inconnu et la passerelle refuse la route. Si le modèle est gratuit, définissez `Free` sur la route.

### Retrait des modèles {#retirement}

Un modèle peut avoir une date de retrait et un modèle de remplacement. À partir de cette date, la passerelle refuse le modèle avec le motif `retired_model`.

Ouvrez l’onglet **Retraits à venir** ou utilisez `model.retirements` avec `{"Days":90}`. Le résultat indique les alias qui utilisent chaque modèle, les requêtes des 30 derniers jours et deux listes de clés distinctes : `RecentKeys` pour les clés qui ont appelé le modèle au cours des 30 derniers jours (y compris les clés révoquées) et `PotentialKeys` pour les clés actives dont les autorisations statiques actuelles permettent d’utiliser une route configurée. Une [règle d’alerte](/fr/guide/gateway/monitoring#alerts) peut envoyer un webhook avant la date de retrait.

## Utiliser un fournisseur simulé {#mock}

Un fournisseur simulé renvoie des réponses prédéfinies. Utilisez-le pour des tests et des démonstrations, et pour vérifier le comportement de basculement.

Sans étapes, il renvoie une réponse de chat dont le contenu est `Mock`, ou le même contenu sous forme de flux. Pour les formats Anthropic et Gemini, fournissez un corps de réponse au format correspondant.

Ce fournisseur échoue une fois, puis réussit :

```bash
printf '%s\n' '{
  "Name": "flaky",
  "Mock": true,
  "Steps": [
    {"Status": 503},
    {"Status": 200, "Body": "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"Hello!\"}}]}"}
  ]
}' | delino-gateway rpc provider.set --input -
```

Chaque requête utilise l’étape suivante. Après la dernière étape, le fournisseur répète celle-ci. Lorsque vous enregistrez de nouveau le fournisseur, il recommence à la première étape.

| Champ de l’étape | Signification                                                                                                         |
| ---------------- | --------------------------------------------------------------------------------------------------------------------- |
| `Status`         | Code d’état HTTP de 200 à 599. La valeur par défaut est 200.                                                          |
| `Body`           | Corps de la réponse.                                                                                                  |
| `ContentType`    | La valeur par défaut est `application/json`.                                                                          |
| `Chunks`         | Liste d’événements bruts envoyés par le serveur (SSE), pour un flux. Chaque bloc doit se terminer par une ligne vide. |
| `Delay`          | Délai avant la réponse, en nanosecondes.                                                                              |
| `Ambiguous`      | Simule une connexion qui s’interrompt après la requête. Le résultat est `uncertain`.                                  |

Un même alias ne peut pas avoir à la fois des routes simulées et des routes réelles.

## Supprimer un fournisseur

Un fournisseur qui possède une route ou une clé de fournisseur ne peut pas être supprimé. Supprimez ses alias ou ses routes, révoquez ses clés, puis supprimez-le dans **Fournisseurs** ou avec `provider.delete` et `{"Name":"<provider>"}`.

## Étapes suivantes

- [Alias et routage](/fr/guide/gateway/routing) explique comment rendre le fournisseur accessible aux applications.
- [Pools de vos propres comptes](/fr/guide/gateway/account-pools) explique comment connecter plusieurs abonnements avec une seule commande.
