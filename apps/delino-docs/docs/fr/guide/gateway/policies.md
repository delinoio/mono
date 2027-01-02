# Politiques et budgets

Une politique restreint les requêtes. Elle peut s’appliquer à l’espace de travail, à une clé virtuelle ou à un client. Toutes les politiques applicables doivent autoriser la requête.

Pour modifier une politique, vous devez disposer de l’autorisation `manage` dans l’espace de travail.

## Politiques applicables

Pour chaque requête, la passerelle vérifie les règles aux niveaux suivants :

1. La politique de l’espace de travail.
2. La politique du client, si la requête indique un client.
3. La politique et les plafonds de la clé virtuelle.
4. Les plafonds de la clé éphémère et de l’exécution de l’agent, si la requête les utilise.
5. Les limites du fournisseur et de la clé du fournisseur utilisés par la route.

Les listes d’accès se combinent par intersection, un fournisseur doit donc figurer dans toutes les listes existantes. Chaque niveau possède ses propres compteurs et chaque limite s’applique séparément. Aucune politique ne peut accorder plus de droits d’accès qu’une autre n’en autorise.

## Consulter la politique effective

Dans la console, ouvrez **Politiques**. Sélectionnez **Valeur par défaut de l’espace de travail** ou **Effective (clé virtuelle)**, ou utilisez **Rechercher par ID** pour saisir un identifiant de clé virtuelle ou un identifiant de client facultatif (si les deux champs restent vides, la politique de l’espace de travail s’affiche). La page affiche les limites, les règles d’accès, les règles de contenu et d’utilisation des outils, ainsi que les niveaux hérités.

Avec la CLI :

```bash
printf '%s\n' '{"Key":"<virtual-key-id>"}' |
  delino-gateway rpc policy.get --input - --json
```

`Inherited` répertorie les niveaux supérieurs, `Direct` correspond à la politique de la clé et `Effective` à l’intersection des règles d’accès.

## Remplacer une politique

**Avertissement :** `policy.set` remplace l’intégralité de la politique. Tout champ omis n’impose ensuite plus aucune restriction. Consultez d’abord la politique actuelle.

Dans la console, sélectionnez **Remplacer la politique**. Vous pouvez cibler la politique de l’espace de travail en laissant les deux champs d’identifiant vides, ou saisir soit un identifiant de clé virtuelle facultatif, soit un identifiant de client (pas les deux). Le formulaire reprend les valeurs actuelles de la politique choisie et n’enregistre que vos modifications : les autres paramètres sont conservés. Si vous videz un champ, vous supprimez la limite ou la restriction correspondante.

- Le formulaire **Assisté** contient le budget, le débit de requêtes, le nombre de requêtes simultanées, les plafonds de requêtes et de jetons, ainsi que les modèles et fournisseurs autorisés. Pour les fenêtres budgétaires, les limites de jetons par minute, les règles réseau et les autres paramètres, utilisez **JSON avancé**.
- Le champ **Règles de contenu et d’outils (JSON)** est toujours vide. Laissez-le vide pour conserver les règles enregistrées, ou saisissez `{}` pour les supprimer.

Pour enregistrer, cochez **Remplacer la politique sélectionnée**, puis sélectionnez **Remplacer la politique**. Dans la version 0.6.4 et les versions antérieures, le formulaire ne lit pas la politique actuelle et réinitialise les paramètres qu’il n’affiche pas.

Avec la CLI, indiquez le niveau d’application à l’aide de `Key` ou de `Customer`. Si vous omettez ces deux champs, vous remplacez la politique de l’espace de travail.

```bash
printf '%s\n' '{
  "Key": "<virtual-key-id>",
  "Limits": {
    "RPM": 60,
    "Concurrency": 5,
    "Windows": [
      {
        "Period": "daily",
        "Amount": 10000000,
        "Reset": "00:00",
        "TimeZone": "UTC",
        "Action": "block",
        "Thresholds": [80, 100]
      }
    ]
  }
}' | delino-gateway rpc policy.set --input -
```

## Limites {#limits}

Une valeur nulle ou un champ omis signifie qu’aucune limite ne s’applique.

| Champ         | Limite                                                                                    | Code en cas de refus de la requête                          |
| ------------- | ----------------------------------------------------------------------------------------- | ----------------------------------------------------------- |
| `RPM`         | Requêtes au cours des 60 dernières secondes.                                              | 429 `rate_limit`                                            |
| `TPM`         | Jetons au cours des 60 dernières secondes, avec une estimation pour les requêtes actives. | 429 `rate_limit`                                            |
| `Concurrency` | Requêtes actives. Un flux est comptabilisé jusqu’à sa fin.                                | 429 `capacity`, ou la requête [est mise en attente](#queue) |
| `Requests`    | Requêtes sur toute la durée de vie du niveau concerné.                                    | 402 `budget_exhausted`                                      |
| `Tokens`      | Jetons sur toute la durée de vie du niveau concerné.                                      | 402 `budget_exhausted`                                      |
| `Budget`      | Coût en micro-USD sur toute la durée de vie du niveau concerné.                           | 402 `budget_exhausted`                                      |
| `Windows`     | [Budgets](#budgets) pour une période calendaire.                                          | 402 `budget_exhausted` si l’action est `block`              |

Les montants sont exprimés en micro-USD : 1 USD correspond à 1000000 micro-USD. Les compteurs cumulés sur toute la durée de vie ne sont jamais remis à zéro. Pour autoriser davantage, augmentez la valeur.

## Budgets calendaires {#budgets}

Une fenêtre est un budget qui se renouvelle à chaque période. Chaque niveau peut avoir une fenêtre par valeur de `Period`.

| Champ        | Valeur                                                                                                         |
| ------------ | -------------------------------------------------------------------------------------------------------------- |
| `Period`     | `daily`, `weekly` ou `monthly`. La semaine commence le lundi et le mois le 1er.                                |
| `Amount`     | Budget en micro-USD. Ici, zéro correspond à un budget nul et non à un budget illimité.                         |
| `Reset`      | Heure de début de la période, au format `HH:MM` sur 24 heures.                                                 |
| `TimeZone`   | Fuseau horaire IANA, comme `UTC` ou `Asia/Seoul`.                                                              |
| `Action`     | `block` refuse les requêtes. `warn` les autorise et se contente d’enregistrer des alertes.                     |
| `Thresholds` | Pourcentages de 1 à 100. Une alerte est enregistrée lorsque le coût régularisé atteint le pourcentage indiqué. |

### Fonctionnement de la vérification du budget

Avant d’envoyer une requête, la passerelle estime son coût et réserve le montant correspondant. Elle refuse la requête si la somme des coûts déjà engagés, des montants réservés et du coût estimé dépasse le budget. Après la réponse, elle remplace la réservation par le coût réel.

- L’estimation compte un jeton pour 4 octets en entrée et jusqu’à 256 jetons en sortie. Une réponse réelle peut coûter plus cher : le total peut donc dépasser le budget à hauteur du coût des requêtes actives. Les nouvelles requêtes sont ensuite refusées.
- Une requête dont l’issue est incertaine conserve sa réservation jusqu’à ce que vous [la régularisiez](/fr/guide/gateway/usage#settle).
- Les requêtes simulées ne coûtent rien, mais elles sont comptabilisées dans le nombre de requêtes.

Pour consulter les alertes, ouvrez **Santé**, puis **Alertes budgétaires**, ou utilisez `budget.alerts`. Les types d’alertes sont `threshold`, `overage` et `unknown_price`. Pour recevoir une notification, ajoutez une [règle d’alerte](/fr/guide/gateway/monitoring#alerts).

## Règles d’accès {#access}

`Access` restreint les routes qu’une requête peut emprunter. Si aucune route ne reste disponible, la requête reçoit le statut 422 avec le code `no_eligible_route`.

| Champ              | Signification                                                                                            |
| ------------------ | -------------------------------------------------------------------------------------------------------- |
| `Providers`        | Noms des fournisseurs autorisés.                                                                         |
| `Models`           | Identifiants des modèles autorisés chez le fournisseur, et non les noms des alias.                       |
| `Regions`          | Valeurs autorisées du champ `Region` d’une route.                                                        |
| `MaxRetentionDays` | Valeur maximale autorisée du champ `RetentionDays` d’une route. Une route sans cette valeur est refusée. |
| `LocalOnly`        | Autorise uniquement les fournisseurs marqués comme locaux et les fournisseurs simulés.                   |
| `CIDRs`            | Réseaux clients autorisés, par exemple `["10.0.0.0/8"]`.                                                 |

Une liste omise n’ajoute aucune restriction. Une liste vide n’autorise rien.

`CIDRs` compare l’adresse de la connexion directe. La passerelle ne lit pas `X-Forwarded-For`. Derrière un proxy inverse, toutes les requêtes ont l’adresse du proxy. Filtrez donc les réseaux clients au niveau du proxy.

```bash
printf '%s\n' '{
  "Access": {"Providers": ["openai"], "MaxRetentionDays": 30},
  "Limits": {"RPM": 600}
}' | delino-gateway rpc policy.set --input -
```

## Règles de contenu et d’utilisation des outils {#guard}

`Guard` examine les requêtes et les réponses.

```json
{
  "Guard": {
    "Rules": [
      { "ID": "email", "Pattern": "[A-Za-z0-9._-]+@[A-Za-z0-9.-]+", "Action": "mask" },
      { "ID": "project-name", "Pattern": "(?i)project aurora", "Action": "block" }
    ],
    "DenyNames": ["delete_file"]
  }
}
```

- `Pattern` est une expression régulière utilisant la syntaxe de Go, d’une longueur maximale de 4096 octets. Elle ne doit pas correspondre à une chaîne vide. Une politique peut comporter jusqu’à 128 règles.
- `mask` remplace chaque correspondance par `[REDACTED]`. `block` refuse la requête avec le statut 403.
- `AllowNames` et `DenyNames` comparent le nom de l’outil. `AllowTypes` et `DenyTypes` comparent son type, par exemple `function`. La comparaison est sensible à la casse. Une liste d’autorisation vide interdit tous les outils.
- Dans les versions ultérieures à la 0.7.4, les versions et les orthographes d’un outil intégré d’un fournisseur comptent comme un seul outil. Par exemple, `web_search` dans une liste correspond aussi à `web_search_20250305` d’Anthropic et à `web_search_preview` d’OpenAI.
- Les règles examinent le texte de chaque champ JSON. Une correspondance dans un champ tel que `model`, `name` ou un identifiant bloque la requête, même si la règle utilise `mask`.

Les restrictions suivantes s’appliquent à toute politique comportant des règles de contenu ou d’utilisation des outils :

- La passerelle refuse les téléversements multipart, la synthèse vocale, les téléchargements de fichiers et de vidéos ainsi que les connexions Realtime, car elle ne peut pas les examiner.
- La passerelle retient des parties d’un flux jusqu’à ce qu’elle puisse les vérifier. Les premiers éléments de texte peuvent donc arriver plus tard.
- Lorsqu’une règle bloque une réponse, le fournisseur a déjà effectué le travail. La requête passe à l’état `uncertain` et vous devez [régulariser son coût](/fr/guide/gateway/usage#settle).
- Avec des règles de contenu, dans les versions ultérieures à la 0.6.4, une requête de sortie audio reçoit le code d’état 403 et la passerelle bloque les réponses qui contiennent de l’audio, car elle ne peut pas l’inspecter. Une politique qui n’a que des règles d’outils conserve la sortie audio.
- Dans les versions ultérieures à la 0.6.4, si une règle `mask` correspond à des arguments d’outil JSON qui contiennent des clés en double ou plus de 128 niveaux d’imbrication, la passerelle bloque l’appel au lieu de masquer le texte.

La passerelle n’exécute jamais d’outil. Le programme qui exécute l’outil doit effectuer sa propre vérification des autorisations. Le journal des requêtes enregistre l’identifiant de la règle et le résultat, mais pas le texte correspondant.

## Attendre qu’une place se libère {#queue}

Par défaut, une requête qui dépasse la limite `Concurrency` reçoit immédiatement le statut 429. Avec une file d’attente, elle attend qu’une place se libère. La file d’attente s’applique uniquement à la limite de requêtes simultanées, et non aux limites de débit ni aux budgets.

Configurez la file d’attente dans la [configuration de l’espace de travail](/fr/guide/gateway/configuration) :

```yaml
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
  Priorities:
    interactive: 10
    batch: 0
```

- `Depth` est le nombre maximal de requêtes en attente dans l’espace de travail. La requête suivante reçoit le statut 429 avec le code `queue_full`.
- Au bout de `MaxWaitSeconds` secondes, une requête en attente reçoit le statut 429 avec le code `queue_expired`.
- Une requête sélectionne une classe de priorité à l’aide de l’en-tête `X-Delino-Gateway-Priority`. La politique de sa clé virtuelle doit autoriser cette classe dans `Priorities`, par exemple `{"Key":"<virtual-key-id>","Priorities":["interactive"]}`. Dans le cas contraire, la requête reçoit le statut 403.
- Les valeurs les plus élevées sont prioritaires. Sans cet en-tête, la priorité est de 0.

## Limites pour vos clients {#customers}

Si une application sert plusieurs clients, elle peut indiquer le client dans l’en-tête `X-Delino-Gateway-Customer`. Les données d’utilisation comportent alors l’identifiant du client et une politique client s’applique.

1. Autorisez la clé virtuelle de l’application à indiquer des clients. Ce champ fait partie de la politique de la clé :

   ```bash
   printf '%s\n' '{"Key":"<virtual-key-id>","TrustedCustomer":true}' |
     delino-gateway rpc policy.set --input -
   ```

2. Définissez les limites d’un client :

   ```bash
   printf '%s\n' '{"Customer":"acme","Limits":{"Budget":5000000}}' |
     delino-gateway rpc policy.set --input -
   ```

Une clé sans `TrustedCustomer` reçoit le statut 403 si elle envoie cet en-tête. La passerelle ne vérifie pas que le client existe. Un client sans politique n’a pas de limites propres.

## Étapes suivantes

- [Requêtes et surveillance](/fr/guide/gateway/monitoring) explique comment envoyer des alertes budgétaires.
- [Dépannage](/fr/guide/gateway/troubleshooting) explique les motifs de refus des requêtes.
