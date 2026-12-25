# Fournisseurs et clés

Un fournisseur est un point de terminaison d’API en amont. Une clé de fournisseur est l’identifiant secret de votre compte chez ce fournisseur. Les applications ne reçoivent jamais de clé de fournisseur.

Pour modifier les fournisseurs et leurs clés, vous devez disposer de l’autorisation `manage_keys` dans l’espace de travail. Les [rôles de propriétaire et d’administrateur](/fr/guide/gateway/access#roles) disposent de cette autorisation.

**Avertissement :** Un appel à un fournisseur réel peut entraîner des frais facturés par ce fournisseur. Définissez des [limites](/fr/guide/gateway/policies) avant de diriger les requêtes des applications vers lui.

## Ajouter un fournisseur dans la console

1. Ouvrez **Fournisseurs**, puis sélectionnez l’onglet **Catalogue de préréglages**.
2. Recherchez le fournisseur. Si des paramètres de configuration par défaut sont disponibles pour ce fournisseur, son URL de base et le bouton **Utiliser le préréglage** s’affichent. Pour les autres entrées, sélectionnez **Configurer manuellement**.
3. Vérifiez les valeurs et modifiez-les si nécessaire :

   | Champ                                                 | Signification                                                                                                                                              |
   | ----------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
   | **Nom**                                               | Le nom utilisé par les routes. Il ne peut pas contenir `/`.                                                                                                |
   | **URL de base**                                       | L’origine de l’API, sans le chemin de l’opération. Par exemple, `https://api.openai.com`.                                                                  |
   | **Fournisseur auto-hébergé**                          | Marque le fournisseur comme local. Seuls les [alias locaux uniquement](/fr/guide/gateway/routing#local-only) et les politiques utilisent cette indication. |
   | **Exiger une clé de fournisseur**                     | Refuse toute route sans clé de fournisseur.                                                                                                                |
   | **Chemins d’API autorisés, séparés par des virgules** | Les opérations que la passerelle peut envoyer à ce fournisseur.                                                                                            |

4. Sélectionnez **Ajouter un fournisseur**.

Un préréglage n’est qu’un ensemble de valeurs suggérées. Il ne garantit pas que votre compte peut utiliser l’API et ne contient aucun tarif.

La console ne permet d’ajouter que des fournisseurs dont le nom est nouveau. Si le nom existe déjà, elle affiche `That provider already exists. Choose a new name.` Pour modifier un fournisseur, utilisez la CLI.

## Ajouter un fournisseur avec la CLI

1. Recherchez les paramètres de configuration par défaut :

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, BaseURL, RequiresKey, Operations}'
   ```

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

`provider.set` remplace l’intégralité de la configuration du fournisseur. Avec `"CreateOnly": true`, la commande refuse un nom qui existe déjà. Lorsque vous modifiez un fournisseur, omettez `CreateOnly` et renvoyez tous les champs. Vous ne pouvez pas modifier `BaseURL` tant que le fournisseur possède une clé. Révoquez d’abord ses clés ou ajoutez un fournisseur sous un nouveau nom.

### Champs du fournisseur {#fields}

| Champ         | Valeur par défaut              | Signification                                                                                                                        |
| ------------- | ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------ |
| `Name`        | Obligatoire                    | Nom de 512 octets maximum, sans `/`.                                                                                                 |
| `BaseURL`     | Obligatoire                    | Origine HTTPS, avec un préfixe de chemin facultatif. Elle ne peut contenir ni nom d’utilisateur, ni chaîne de requête, ni fragment.  |
| `RequiresKey` | `false`                        | Refuser toute route sans clé de fournisseur.                                                                                         |
| `Operations`  | Complétions de chat uniquement | [Chemins d’opérations](/fr/guide/gateway/inference-api#operations) autorisés. Sans ce champ, seul `/v1/chat/completions` fonctionne. |
| `Local`       | `false`                        | Les requêtes restent sur vos propres systèmes. N’activez cette option qu’après avoir vérifié où le fournisseur traite les requêtes.  |
| `Limits`      | Aucune                         | [Limites](/fr/guide/gateway/policies#limits) applicables à toutes les requêtes de l’espace de travail adressées à ce fournisseur.    |
| `Mock`        | `false`                        | Créer un [fournisseur simulé](#mock). Il n’a ni `BaseURL` ni clé.                                                                    |
| `Steps`       | Aucune                         | Réponses prédéfinies d’un fournisseur simulé.                                                                                        |

Le HTTP non chiffré ne fonctionne que pour `localhost` et les adresses IP de bouclage, par exemple pour Ollama, LM Studio ou vLLM sur l’hôte de la passerelle. Dans un conteneur, une adresse de bouclage désigne le conteneur lui-même.

Écrivez les opérations Gemini en utilisant le texte littéral `{model}`, par exemple `/v1beta/models/{model}:generateContent`.

La passerelle envoie la clé de fournisseur dans l’en-tête de l’API native : `X-Api-Key` pour `/v1/messages`, `X-Goog-Api-Key` pour les chemins Gemini et `Authorization: Bearer` pour tous les autres chemins. Elle ne prend pas en charge les autres mécanismes d’authentification, tels que les requêtes signées.

## Ajouter une clé de fournisseur {#keys}

Dans la console, ouvrez **Clés de fournisseur** et sélectionnez **+ Enregistrer une clé de fournisseur**. Saisissez le nom du fournisseur, un nom de clé et le secret, puis sélectionnez **Enregistrer la clé de fournisseur**.

Avec la CLI, transmettez le secret via l’entrée standard :

```bash
read -rs -p 'Provider key: ' secret
printf '%s' "$secret" |
  jq -Rs '{Name: "service", Provider: "openai", Secret: .}' |
  delino-gateway rpc credential.set --input -
unset secret
```

La passerelle chiffre le secret avec la clé d’installation. Aucune commande ni aucune page ne l’affiche à nouveau.

### Restreindre l’utilisation d’une clé de fournisseur {#restrict}

| Champ        | Signification                                                                                                                                                                             |
| ------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Account`    | Nom du compte en amont. Les clés ayant la même valeur `Account` comptent comme un seul compte dans les statistiques d’utilisation. Vous ne pouvez pas modifier cette valeur par la suite. |
| `QuotaGroup` | Nom désignant les clés qui partagent un même quota en amont.                                                                                                                              |
| `Users`      | Identifiants des utilisateurs et des comptes de service dont les clés virtuelles peuvent utiliser cette clé.                                                                              |
| `Keys`       | Identifiants des clés virtuelles qui peuvent utiliser cette clé.                                                                                                                          |
| `Models`     | Modèles en amont que cette clé peut appeler.                                                                                                                                              |
| `Limits`     | [Limites](/fr/guide/gateway/policies#limits) applicables à cette clé.                                                                                                                     |

Si vous omettez une liste, elle n’ajoute aucune restriction. Une liste vide n’autorise rien.

### Utiliser un gestionnaire de secrets {#secret-reference}

La passerelle peut lire une clé de fournisseur depuis Vault, Infisical, AWS Secrets Manager, Google Secret Manager ou Azure Key Vault. L’opérateur enregistre le secret dans le [paramètre `SECRET_STORES`](/fr/guide/gateway/settings#secret-stores). Envoyez ensuite son nom de référence à la place du secret :

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

La passerelle interroge le gestionnaire de secrets à chaque requête. Si le gestionnaire ne répond pas, la passerelle n’utilise pas d’ancienne valeur. Elle ignore les routes de cette clé pendant 30 secondes et essaie une autre route si l’alias en possède une.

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

## Synchroniser le catalogue de modèles {#models}

Le catalogue d’un espace de travail contient la taille du contexte, les tarifs, les fonctionnalités et la date de retrait des modèles. La passerelle utilise ces valeurs pour les routes qui ne les précisent pas.

Pour lire la liste des modèles d’un fournisseur, ouvrez **Modèles** et sélectionnez **Synchroniser les modèles**, ou utilisez la CLI :

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- La synchronisation lit `<BaseURL>/v1/models` avec un jeton Bearer et attend une liste au format OpenAI. Elle ne fonctionne pas avec les listes de modèles natives d’Anthropic et de Gemini.
- La plupart des fournisseurs ne renvoient que les identifiants des modèles. OpenRouter renvoie également les tarifs, les tailles de contexte et les fonctionnalités. Pour les autres fournisseurs, ajoutez ces valeurs au modèle ou à la route.
- Si une synchronisation échoue, la passerelle marque tous les modèles de ce fournisseur comme obsolètes et refuse les routes vers ces modèles avec le motif `stale_model`. Corrigez le problème et relancez la synchronisation. Les modèles absents du catalogue ne sont pas concernés.

Pour ajouter ou corriger des valeurs, sélectionnez **+ Mettre à jour un modèle** ou utilisez la CLI. Les tarifs sont exprimés en USD par jeton, sous forme de chaînes de caractères représentant des nombres décimaux. Par exemple, 2,50 USD par million de jetons correspond à `0.0000025`.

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

Vous pouvez également définir `CachedUSD`, `CacheWriteUSD` et [`Tiers`](/fr/guide/gateway/routing#price-tiers). Une valeur que vous définissez est conservée même si une synchronisation ultérieure indique une autre valeur. Pour rétablir la valeur du fournisseur, indiquez le nom du champ dans `Clear` :

```bash
printf '%s\n' '{"Provider":"openai","ID":"<upstream-model>","Clear":["InputUSD"]}' |
  delino-gateway rpc model.set --input -
```

`model.list` affiche la source de chaque valeur dans `Fields` et les valeurs du fournisseur que vos valeurs remplacent dans `Hidden`. Ce comportement nécessite une version ultérieure à la version 0.2.1.

### Retrait des modèles {#retirement}

Un modèle peut avoir une date de retrait et un modèle de remplacement. À partir de cette date, la passerelle refuse le modèle avec le motif `retired_model`.

Ouvrez l’onglet **Retraits à venir** ou utilisez `model.retirements` avec `{"Days":90}`. Le résultat indique les alias qui utilisent chaque modèle, les clés qui peuvent l’appeler et les requêtes des 30 derniers jours. Une [règle d’alerte](/fr/guide/gateway/monitoring#alerts) peut envoyer un webhook avant la date de retrait.

## Utiliser un fournisseur simulé {#mock}

Un fournisseur simulé renvoie des réponses prédéfinies. Utilisez-le pour les tests, les démonstrations et l’examen du comportement de basculement.

Sans étapes, il renvoie une complétion de chat dont le contenu est `Mock`, ou le même contenu sous forme de flux. Pour les formats Anthropic et Gemini, fournissez un corps de réponse au format correspondant.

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

| Champ de l’étape | Signification                                                                                                  |
| ---------------- | -------------------------------------------------------------------------------------------------------------- |
| `Status`         | Code d’état HTTP de 200 à 599. La valeur par défaut est 200.                                                   |
| `Body`           | Corps de la réponse.                                                                                           |
| `ContentType`    | La valeur par défaut est `application/json`.                                                                   |
| `Chunks`         | Liste d’événements bruts envoyés par le serveur pour un flux. Chaque bloc doit se terminer par une ligne vide. |
| `Delay`          | Délai avant la réponse, en nanosecondes.                                                                       |
| `Ambiguous`      | Simule une connexion qui s’interrompt après la requête. Le résultat est `uncertain`.                           |

Un même alias ne peut pas avoir à la fois des routes simulées et des routes réelles.

## Supprimer un fournisseur

Un fournisseur qui possède une route ou une clé de fournisseur ne peut pas être supprimé. Supprimez ses alias ou ses routes, révoquez ses clés, puis supprimez-le dans **Fournisseurs** ou avec `provider.delete` et `{"Name":"<provider>"}`.

## Étapes suivantes

- [Alias et routage](/fr/guide/gateway/routing) explique comment rendre le fournisseur accessible aux applications.
