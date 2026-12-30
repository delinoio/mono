# Requêtes et surveillance

La passerelle enregistre la manière dont elle a traité chaque requête, l’état de santé de chaque modèle et toutes les opérations de gestion. Elle peut envoyer des alertes à vos systèmes. Elle ne stocke jamais le texte d’une requête dans ces enregistrements.

## Examiner une requête

Dans la console, ouvrez **Requêtes**. La liste propose les filtres **Tous**, **Échec**, **Non clôturées** et **En cache**. Sélectionnez une requête pour voir les tentatives associées. Pour ouvrir une requête à partir du journal d’une application, sélectionnez **Rechercher par ID** et saisissez son `X-Request-ID`.

Avec la CLI :

```bash
printf '%s\n' '{"ID":"<request-id>"}' |
  delino-gateway rpc request.get --input - --json
```

| Champ                        | Signification                                                                                                |
| ---------------------------- | ------------------------------------------------------------------------------------------------------------ |
| `Alias`, `Provider`, `Model` | Le nom demandé et la route sélectionnée.                                                                     |
| `Status`                     | Voir le tableau suivant.                                                                                     |
| `Attempts`                   | Chaque tentative avec la clé du fournisseur, l’état, le code, la durée et le fournisseur suivant.            |
| `Attempts[].Reason`          | La raison du choix de la route : `eligible`, `session` ou le nom d’une règle de routage.                     |
| `Events`                     | Les règles de contenu et d’utilisation des outils qui ont masqué ou bloqué un élément.                       |
| `Estimated`, `MicroUSD`      | Le coût estimé et le coût régularisé, en micro-USD.                                                          |
| `FirstMS`, `DurationMS`      | Le délai avant la première sortie et la durée totale.                                                        |
| `Hit`, `Shadow`, `Mock`      | Indique si la réponse provient du cache, si la requête est une copie miroir ou si le fournisseur est simulé. |

| État                   | Signification                                                                   |
| ---------------------- | ------------------------------------------------------------------------------- |
| `queued`, `running`    | La requête attend que des ressources se libèrent ou est en cours de traitement. |
| `completed`            | Le fournisseur a répondu.                                                       |
| `failed`               | Toutes les tentatives autorisées ont échoué.                                    |
| `denied`               | La passerelle a refusé la requête. Aucun fournisseur ne l’a reçue.              |
| `cancelled`, `expired` | La requête a quitté la file d’attente sans aucune tentative.                    |
| `uncertain`            | L’issue est inconnue. [Régularisez la requête](/fr/guide/gateway/usage#settle). |
| `reconciled`           | Quelqu’un a régularisé une requête dont l’issue était incertaine.               |

Une requête refusée n’indique pas le motif du refus pour chaque route. [Simulez](/fr/guide/gateway/routing#simulate) la même requête pour le connaître. Une requête dont la clé virtuelle est inconnue ou le format incorrect n’apparaît pas dans la liste.

## Surveiller l’état de santé des modèles

Ouvrez **Santé**. L’onglet **Santé des services** affiche une ligne pour chaque paire fournisseur-modèle ayant reçu du trafic réel au cours des 30 derniers jours, avec la disponibilité quotidienne et les incidents. Avec la CLI, utilisez `status.get`.

| État de santé | Signification                                               |
| ------------- | ----------------------------------------------------------- |
| `healthy`     | La dernière requête a réussi.                               |
| `degraded`    | La dernière requête a échoué. Un incident est en cours.     |
| `stale`       | Aucune requête n’a été reçue au cours de la dernière heure. |

Seules les erreurs de serveur, les ruptures de connexion et les dépassements de délai sont comptabilisés ici comme des échecs. Les refus de requête et les problèmes de clé du fournisseur ne le sont pas.

La page **État** présente les résultats des requêtes réelles. La passerelle applique d’autres règles lorsqu’elle décide de cesser d’utiliser une route. Consultez [État de santé et rétablissement](/fr/guide/gateway/routing#health). La page **Fournisseurs** affiche cet état.

## Envoyer des alertes à un webhook {#alerts}

1. L’opérateur enregistre la destination dans le [paramètre `WEBHOOKS`](/fr/guide/gateway/settings#webhooks).
2. Dans **Santé**, sélectionnez **+ Configurer la surveillance** et saisissez les règles au format JSON. Avec la CLI :

   ```bash
   printf '%s\n' '{
     "Rules": [
       {"Name": "budget 80", "Kind": "budget", "Threshold": 80, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "provider down", "Kind": "incident", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "retirement", "Kind": "retirement", "Threshold": 30, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "cost spike", "Kind": "anomaly", "Dimension": "key", "Metric": "cost", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5}
     ],
     "Publish": []
   }' | delino-gateway rpc monitor.configure --input -
   ```

Cette opération remplace toutes les règles et toutes les entrées d’état publiques. Consultez-les d’abord avec `monitor.get`. Vous devez disposer de l’autorisation `manage`.

| Type         | `Threshold`                                                                                                                                        |
| ------------ | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| `budget`     | Pourcentage d’un budget, jusqu’à 100. S’applique à chaque budget et à chaque fenêtre budgétaire.                                                   |
| `incident`   | Nombre d’échecs consécutifs d’un modèle. La règle envoie un événement par incident.                                                                |
| `retirement` | Nombre de jours avant la date de retrait d’un modèle utilisé par un alias.                                                                         |
| `anomaly`    | Facteur supérieur à 1. Compare l’heure en cours à la même heure des quatre semaines précédentes.                                                   |
| `pool`       | Pourcentage des comptes d’un pool qui ne peuvent pas répondre. Avec `"Metric": "depletion"` : nombre d’heures avant l’épuisement du quota du pool. |
| `credential` | Nombre de jours avant l’expiration d’une clé de fournisseur. La règle envoie aussi un événement lorsqu’un compte a besoin d’une nouvelle clé.      |
| `renewal`    | Nombre de jours avant la fin du cycle de facturation. La règle envoie un événement par cycle.                                                      |

Pour `anomaly`, définissez également `Dimension` (`workspace`, `key`, `provider` ou `model`) et `Metric` (`requests`, `tokens`, `cost` ou `error_rate`). En l’absence de données des semaines précédentes, la règle n’envoie rien.

Les types `pool`, `credential` et `renewal` surveillent [vos propres comptes](/fr/guide/gateway/account-pools#alerts). Ils nécessitent une version ultérieure à la 0.4.0.

### Recevoir un webhook {#receive}

La passerelle envoie une requête HTTPS `POST` avec un corps au format JSON :

```json
{
  "ID": "01a2ab43-7825-7079-844b-a0188f3db9b6",
  "Workspace": "<workspace-id>",
  "Scope": "openai/<upstream-model>",
  "Rule": {
    "Name": "provider down",
    "Kind": "incident",
    "Dimension": "",
    "Metric": "",
    "Threshold": 3,
    "Destination": "ops",
    "MaxAttempts": 5
  },
  "Start": "2027-01-15T03:04:05Z",
  "Baseline": 0,
  "Observed": 3
}
```

- `X-Delino-Gateway-Signature` contient `sha256=` suivi du HMAC-SHA256 du corps brut, calculé avec le secret du webhook et exprimé en hexadécimal. Vérifiez cette signature sur le corps brut avant de l’analyser ou de l’utiliser.
- Après vérification de la signature, dédupliquez les livraisons à l’aide du champ `ID` du corps signé. L’en-tête `X-Delino-Gateway-Event-ID` transmet la même valeur pour le routage et les journaux, mais la signature ne couvre pas cet en-tête. Ne l’utilisez pas comme clé de déduplication.
- Répondez avec un code d’état compris entre 200 et 299 dans un délai de 10 secondes. Les redirections ne sont pas suivies.

En cas d’échec de la livraison, la passerelle réessaie au bout de 1 seconde, puis de 2, puis de 4, et ainsi de suite. Une fois le nombre de tentatives défini par `MaxAttempts` atteint, elle met l’événement en attente. Pour le renvoyer avec le même ID, ouvrez **Règles d’alerte et Webhooks** dans **Santé** et sélectionnez **Réessayer par ID d’événement**, ou utilisez `monitor.replay` avec l’`ID`.

Dans les versions ultérieures à la 0.6.4, la passerelle conserve un événement mis en attente pendant 30 jours. Elle le supprime ensuite et vous ne pouvez plus le renvoyer. Le champ `Discarded` de `monitor.get` comptabilise ces événements.

### Enregistrer les alertes sans webhook {#recorded-alerts}

Omettez `Destination` et `MaxAttempts` pour conserver les alertes d’une règle dans la passerelle. La passerelle n’effectue alors aucun appel sortant pour cette règle. Cette fonctionnalité nécessite la version 0.3.0 ou une version ultérieure.

```bash
printf '%s\n' '{"Rules":[{"Name":"budget","Kind":"budget","Threshold":80}]}' |
  delino-gateway rpc monitor.configure --input -
```

Consultez les alertes dans le champ `Alerts` de `monitor.get`. La passerelle conserve les alertes pendant 30 jours, dans la limite des 1 000 alertes les plus récentes de chaque espace de travail. La console ne les affiche pas.

## Publier un état {#public-status}

`GET /status` affiche uniquement les entrées que vous publiez, sans authentification. Par défaut, la liste est vide. Dans la configuration de la surveillance, ajoutez une entrée pour chaque modèle :

```json
{
  "Provider": "openai",
  "Model": "<upstream-model>",
  "Label": "Chat",
  "Fields": ["health", "availability", "incidents", "updated"]
}
```

La réponse contient le libellé et les champs sélectionnés. N’utilisez pas de noms internes dans un libellé.

Dans les versions ultérieures à la 0.7.4, le pourcentage `availability` de chaque jour est arrondi à l’inférieur à deux décimales.

Dans les versions ultérieures à la 0.6.4, `monitor.configure` refuse un nouveau `Label` qu’un autre espace de travail publie déjà.

## Collecter les métriques et les traces {#metrics}

- `GET /metrics` renvoie des compteurs au format Prometheus. Ils partent du lancement de chaque processus de la passerelle : collectez donc les métriques de chaque processus.

  | Métrique                                        | Signification                  |
  | ----------------------------------------------- | ------------------------------ |
  | `delino_gateway_requests_total`                 | Requêtes terminées.            |
  | `delino_gateway_errors_total`                   | Requêtes terminées en échec.   |
  | `delino_gateway_request_duration_seconds_total` | Somme des durées des requêtes. |

  L’étiquette `traffic` vaut `live` ou `mock`. Il n’y a pas d’étiquettes pour les espaces de travail, les clés ou les modèles.

- Pour exporter un span de trace par requête, définissez un [point de terminaison OTLP](/fr/guide/gateway/settings#telemetry). Le span contient l’ID de la requête et le nom du service est `delino-gateway`.
- Le serveur écrit son journal sur la sortie d’erreur standard, à raison d’une ligne par requête et par opération de gestion. Les lignes contiennent les ID des requêtes et des codes, mais ni contenu ni identifiants d’accès.

`/metrics` ne nécessite aucune authentification. Ne l’exposez pas sur un réseau public.

## Étapes suivantes

- [Utilisation et coûts](/fr/guide/gateway/usage) explique les montants.
- [Dépannage](/fr/guide/gateway/troubleshooting) explique les codes d’erreur.
