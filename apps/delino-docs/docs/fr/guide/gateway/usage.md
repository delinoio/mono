# Utilisation et coûts

La passerelle enregistre le nombre de jetons et le coût de chaque requête réelle. Elle utilise ces données pour les budgets, les rapports et la comparaison avec les factures de vos fournisseurs. Les requêtes simulées ne sont pas enregistrées.

Les montants sont exprimés en micro-USD : 1 USD vaut 1 000 000 micro-USD. La passerelle calcule et compare les coûts. Elle ne paie pas le fournisseur et ne vous facture rien.

## Consulter les coûts

Dans la console, ouvrez **Utilisation**. L’onglet **Répartition** affiche le coût total, le nombre de jetons et le nombre de requêtes pour une période donnée, ainsi que la part de chaque groupe. L’onglet **Enregistrements d’utilisation** affiche une ligne par requête. Les heures sont indiquées dans votre fuseau horaire local.

Dans **Répartition**, un groupe dont toutes les requêtes ont la base `unknown` affiche **Sans prix** au lieu de `$0.00`. Un groupe qui mêle des requêtes sans prix et des requêtes tarifées, ainsi que **Dépenses totales** lorsqu’au moins une requête est sans prix, sont marqués comme partiels. Dans **Requêtes**, la trace de la requête affiche **Non clôturées** au lieu d’un coût tant que la requête n’est pas régularisée.

Avec la CLI, `usage.get` renvoie les totaux et `usage.list` renvoie les relevés :

```bash
printf '%s\n' '{
  "From": "2027-01-01T00:00:00Z",
  "To": "2027-02-01T00:00:00Z",
  "GroupBy": "model"
}' | delino-gateway rpc usage.get --input - --json |
  jq '.Groups | map_values({Requests, Tokens, MicroUSD, Unpriced})'
```

La borne `From` est incluse et la borne `To` est exclue. Vous devez disposer de l’autorisation `view`.

### Regrouper et filtrer {#group}

`GroupBy` accepte les valeurs `workspace`, `user`, `team`, `customer`, `key`, `providerkey`, `model`, `alias`, `provider`, `account`, `run` et `tag:<name>`. Par exemple, `tag:project` regroupe les relevés selon l’étiquette `project` de l’[en-tête `X-Delino-Gateway-Tags`](/fr/guide/gateway/applications#labels). Les relevés sans valeur sont placés dans le groupe dont le nom est vide. La console les affiche sous le nom **Non renseigné**.

Les filtres suivants fonctionnent avec les deux actions : `Provider`, `Account`, `ProviderKey`, `Key`, `Customer`, `Model`, `Alias`, `Run`, `Team`, `User` et `Tags`. `Tags` est un objet et un relevé doit contenir toutes ses valeurs.

## Calcul du coût {#basis}

La passerelle utilise le tarif en vigueur au moment de l’exécution de la requête. Une modification ultérieure du tarif ne change pas les anciens relevés. Le champ `Basis` d’un relevé indique l’origine du montant :

| Basis       | Signification                                                                                                                                                   |
| ----------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `measured`  | Nombre de jetons communiqué par le fournisseur, multiplié par le tarif de la route.                                                                             |
| `provider`  | Le fournisseur a communiqué le coût, comme le fait OpenRouter, ou une personne a régularisé la requête.                                                         |
| `estimated` | Le fournisseur n’a pas communiqué le nombre de jetons d’une réponse qui n’est pas un flux. La passerelle a utilisé sa propre estimation préalable à la requête. |
| `free`      | La route est gratuite.                                                                                                                                          |
| `unknown`   | Le tarif ou une quantité manque. `Unpriced` comptabilise ces requêtes et leur coût n’est pas inclus dans le total.                                              |

Pour l’entrée, l’estimation utilise le paramètre `BytesPerToken` de la route (4 octets par jeton par défaut). Pour la sortie, elle retient la plus petite valeur entre le paramètre `ExpectedOutput` de la route (256 jetons par défaut) et la limite de sortie de l’opération, que la requête peut définir si l’opération le permet. L’estimation peut être largement inférieure au coût réel d’une réponse longue. Les flux compatibles avec OpenAI ne communiquent le nombre de jetons que si la requête le demande. Envoyez ce champ dans chaque requête de chat en streaming :

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

Dans les versions ultérieures à la 0.6.4, la passerelle n’estime pas un flux terminé qui ne communique pas le nombre de jetons. Sauf si la route est gratuite, la requête reste [à régulariser](#settle) et sa base est `unknown` jusqu’à ce que vous la régularisiez. Pour les flux en tableau JSON `:streamGenerateContent` de Gemini, la passerelle règle l’utilisation à partir du résumé cumulatif final `usageMetadata` lorsque le tableau se termine par un motif de fin ou de blocage et ne contient aucun élément d’erreur.

Les décomptes des jetons d’entrée et de sortie incluent les jetons mis en cache et les jetons de raisonnement. `CacheWrite` compte les jetons que le fournisseur a écrits dans son cache. Si ni la route ni le [catalogue de modèles](/fr/guide/gateway/providers#models) ne contiennent `CachedUSD` ou `CacheWriteUSD`, la passerelle leur applique le tarif d’entrée normal. Les [écritures dans le cache d’Anthropic](/fr/guide/gateway/routing#price-tiers) font exception : elles coûtent plus cher, selon leur durée de vie. Sans `ReasoningUSD`, elle applique le tarif de sortie.

Pour un abonnement, le coût est la valeur de l’utilisation aux tarifs publics, et non un montant facturé par le fournisseur. [Pools de vos propres comptes](/fr/guide/gateway/account-pools#usage) explique comment le comparer au prix du forfait.

## Régulariser une requête au coût incertain {#settle}

Une requête reste à régulariser si la passerelle ne connaît pas son coût définitif. Cela peut être dû à une interruption de la connexion, à l’expiration du délai après l’envoi de la requête, à l’annulation d’un flux, au blocage d’une réponse ou à l’arrêt d’un processus de la passerelle. Dans ces cas, l’état de la requête est `uncertain`. Dans les versions ultérieures à la 0.6.4, un flux terminé sans nombre de jetons sur une route payante, ainsi qu’un [lot](/fr/guide/gateway/inference-api#resources) dont l’utilisation n’est pas encore enregistrée, restent aussi à régulariser, même si la requête n’a pas échoué. Dans les versions ultérieures à la 0.7.4, une [réponse en arrière-plan](/fr/guide/gateway/inference-api#resources) sur une route payante reste aussi à régulariser tant qu’une consultation ou une annulation n’a pas communiqué son utilisation. Le montant réservé d’une requête à régulariser reste bloqué dans tous les budgets.

1. Dans la console, ouvrez **Requêtes** et sélectionnez le filtre **Non clôturées**. Avec la CLI :

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. Recherchez la requête dans les relevés d’utilisation du fournisseur. Ne supposez pas qu’une requête interrompue n’a rien coûté.
3. Dans **Utilisation**, sélectionnez **Clôturer une requête**. Saisissez l’identifiant de la requête et le montant facturé vérifié en USD. Avec la CLI, `ChargeUSD` est une chaîne décimale, et `Input` et `Output` sont des nombres de jetons facultatifs :

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

L’état passe à `reconciled`. Le coût est imputé à la période budgétaire au cours de laquelle la requête a commencé. Saisissez `0` uniquement si le fournisseur confirme qu’il n’a rien facturé.

## Comparer les coûts avec une facture fournisseur {#statements}

Un relevé de facturation correspond au montant qu’un fournisseur a facturé à un compte pour une période donnée. La passerelle affiche l’écart entre ce montant et celui de ses propres relevés.

1. Pour trouver le nom du compte, ouvrez l’onglet **Enregistrements d’utilisation** ou utilisez `usage.list`. La valeur est au format `<provider>/<account>`. Si la clé du fournisseur ne définit pas de champ `Account`, la deuxième partie correspond au nom de la clé.
2. Dans l’onglet **Rapprochement de facturation**, sélectionnez **Saisir le relevé**. Avec la CLI :

   ```bash
   printf '%s\n' '{
     "Account": "openai/service",
     "Provider": "openai",
     "From": "2027-01-01T00:00:00Z",
     "To": "2027-02-01T00:00:00Z",
     "Currency": "USD",
     "MicroUSD": 125000000
   }' | delino-gateway rpc billing.set --input - --json |
     jq '{MicroUSD, DeltaMicroUSD, Unpriced}'
   ```

3. Pour revoir la comparaison, sélectionnez **Comparer le relevé** ou utilisez `billing.get` avec le même compte, le même fournisseur, la même période et la même devise.

`DeltaMicroUSD` correspond au montant du relevé de facturation moins le montant calculé par la passerelle. Si l’écart est positif, recherchez les requêtes qui ne sont pas passées par la passerelle, les requêtes sans tarif et les tarifs incorrects. La seule devise acceptée est `USD`.

### Importer les coûts OpenAI chaque jour {#openai-billing}

La passerelle peut récupérer les coûts quotidiens d’un projet OpenAI et les enregistrer sous forme de relevés de facturation. L’opérateur définit `OPENAI_BILLING` sur chaque processus de la passerelle :

```json
[
  {
    "Workspace": "<workspace-id>",
    "Provider": "openai",
    "Account": "service",
    "Project": "proj_example",
    "TokenEnv": "STORE_OPENAI_ADMIN",
    "Days": 7,
    "IntervalMinutes": 120
  }
]
```

| Champ             | Valeur                                                                                                                 |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `Provider`        | Fournisseur de l’espace de travail dont l’URL de base est `https://api.openai.com`.                                    |
| `Account`         | Valeur du champ `Account` de la clé du fournisseur ou nom de la clé.                                                   |
| `Project`         | Identifiant du projet OpenAI. Utilisez un projet réservé à ce compte.                                                  |
| `TokenEnv`        | Nom de la variable d’environnement contenant une clé d’administration OpenAI. Le nom doit commencer par `STORE_`.      |
| `Days`            | Nombre de jours UTC complets à récupérer, de 1 à 31. `USAGE_TTL` doit être supérieur d’au moins un jour à cette durée. |
| `IntervalMinutes` | Délai minimal entre deux lectures des données d’une même journée, de 15 à 1440 minutes.                                |

Toute personne disposant de l’autorisation `view` dans l’espace de travail peut consulter le coût de l’ensemble du projet.

Pour une seule journée UTC, `billing.get` renvoie également `Sync`. `Sync.Failed` vaut `true` tant qu’aucune lecture n’a réussi depuis la dernière tentative. Le dernier relevé valide est alors conservé. Une lecture ultérieure peut remplacer un relevé que vous avez saisi pour la même journée.

## Conservation

La passerelle conserve les relevés d’utilisation pendant 365 jours et les détails des requêtes pendant 30 jours. Les requêtes à régulariser sont conservées jusqu’à leur régularisation. Les paramètres [`USAGE_TTL` et `REQUEST_TTL`](/fr/guide/gateway/settings) permettent de modifier ces durées.

## Étapes suivantes

- [Politiques et budgets](/fr/guide/gateway/policies) explique comment arrêter les requêtes lorsqu’un budget est atteint.
- [Requêtes et surveillance](/fr/guide/gateway/monitoring) explique comment envoyer une notification avant l’épuisement d’un budget.
