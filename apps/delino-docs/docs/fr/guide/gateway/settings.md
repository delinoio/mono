# Référence des paramètres

Au démarrage, le serveur lit ses paramètres dans les variables d’environnement. Utilisez les mêmes valeurs pour tous les processus d’une installation et redémarrez les processus après toute modification. Les variables de l’outil en ligne de commande figurent dans la [référence des commandes](/fr/guide/gateway/cli).

Les paramètres d’un espace de travail, tels que les alias et les budgets, ne sont pas des variables d’environnement. Consultez la section [Configuration de l’espace de travail](/fr/guide/gateway/configuration).

## Serveur

| Variable                                       | Par défaut                    | Description                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| ---------------------------------------------- | ----------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`                                 | Obligatoire                   | URL de connexion à PostgreSQL. Pour un serveur distant, ajoutez `sslmode=verify-full`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| `MASTER_KEY`                                   | Obligatoire                   | [Clé d’installation](/fr/guide/gateway/installation#master-key) : 32 octets aléatoires encodés en Base64.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `ADDR`                                         | `127.0.0.1:8080`              | Adresse d’écoute. L’image du conteneur définit cette valeur sur `:8080`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `TRUSTED_PROXY`                                | `false`                       | Utilise la dernière adresse IP du dernier en-tête `X-Forwarded-For` pour limiter les tentatives liées aux mots de passe. Définissez ce paramètre sur `true` uniquement derrière un [proxy de confiance](/fr/guide/gateway/deployment#tls).                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `PUBLIC_ORIGIN`                                | Aucun                         | Origine facultative que les clients utilisent pour joindre la passerelle, par exemple `https://gateway.example.org`. Les liens `polling_url`, `urls` et `unsigned_urls` dans les réponses de [vidéo](/fr/guide/gateway/inference-api#operations) gérée commencent par cette origine. Par défaut, la variable n’est pas définie et les liens sont des chemins relatifs à la racine, tels que `/api/v1/videos/<id>`. Utilisez HTTPS. HTTP est autorisé uniquement pour `localhost` ou une adresse de bouclage. L’origine ne doit contenir ni informations d’utilisateur, ni chemin, ni requête, ni fragment. Si la valeur est invalide, le serveur refuse de démarrer. Nécessite une version ultérieure à la 0.7.2. |
| `REQUEST_TTL`                                  | `720h`                        | Durée de conservation des détails des requêtes et des traces d’exécution.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `USAGE_TTL`                                    | `8760h`                       | Durée de conservation des enregistrements d’utilisation, des relevés et des alertes budgétaires.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `AUDIT_TTL`                                    | `8760h`                       | Durée de conservation du journal d’audit.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `IDEMPOTENCY_TTL`                              | `24h`                         | Durée de conservation d’une [`Idempotency-Key`](/fr/guide/gateway/inference-api#idempotency) après la fin de la requête.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`                | Désactivé                     | [Connexion avec OpenID Connect](/fr/guide/gateway/access#oidc). Définissez les deux variables. L’émetteur doit utiliser HTTPS et être disponible au démarrage.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `SECRET_STORES`                                | Aucun                         | Tableau JSON de [coffres de secrets](#secret-stores).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `WEBHOOKS`                                     | Aucune                        | Tableau JSON de [destinations des webhooks](#webhooks).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `STOP_ATTEMPTS`                                | `1`                           | Nombre de tentatives d’envoi de la notification d’arrêt d’une [exécution d’agent](/fr/guide/gateway/agent-runs#stop), de 1 à 20.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `OPENAI_BILLING`                               | Aucun                         | Tableau JSON pour l’[importation des coûts OpenAI](/fr/guide/gateway/usage#openai-billing).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `MODELS_DEV_URL`                               | `https://models.dev/api.json` | Source du [catalogue de modèles](/fr/guide/gateway/providers#models) quotidien. Indiquez l’URL HTTPS d’un miroir, ou `off` pour arrêter le téléchargement.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `HYBRID`, `HYBRID_TOKEN`, `HYBRID_SIGNING_KEY` | Désactivé                     | Connexion à [Gateway Cloud](/fr/guide/gateway/cloud#hybrid). Définissez les trois variables.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |

Les durées de conservation sont exprimées au format Go avec les unités `h`, `m` et `s`, par exemple `720h`. Les jours ne sont pas une unité prise en charge. La passerelle conserve les requêtes actives et celles qui ne sont pas régularisées au-delà de ces durées.

`bootstrap` utilise uniquement `DATABASE_URL` et `MASTER_KEY`.

## Télémétrie {#telemetry}

| Variable                             | Description                                                           |
| ------------------------------------ | --------------------------------------------------------------------- |
| `OTEL_EXPORTER_OTLP_ENDPOINT`        | URL de base d’un collecteur OTLP/HTTP.                                |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | URL complète pour les traces. Elle est prioritaire sur l’URL de base. |

La passerelle exporte uniquement les traces, et seulement si l’une de ces variables est définie. L’URL ne peut contenir ni nom d’utilisateur, ni chaîne de requête, ni fragment. Pour les métriques, configurez la collecte depuis [`/metrics`](/fr/guide/gateway/monitoring#metrics).

## Coffres de secrets {#secret-stores}

`SECRET_STORES` enregistre les secrets que la passerelle peut lire ou écrire. L’API de gestion accepte uniquement le nom d’une entrée, jamais une adresse ni un chemin.

```json
[
  {
    "Workspace": "<workspace-id>",
    "Ref": "team-inference",
    "Purpose": "provider",
    "Origin": "https://api.openai.com",
    "Backend": "vault",
    "Endpoint": "https://vault.example.org",
    "Mount": "kv",
    "Secret": "team/inference",
    "Field": "value",
    "TokenEnv": "VAULT_TOKEN_INFERENCE"
  }
]
```

| Champ       | Description                                                                                                                                                                                                      |
| ----------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Workspace` | Identifiant de l’espace de travail qui peut utiliser l’entrée.                                                                                                                                                   |
| `Ref`       | Nom de l’entrée. Il est unique dans l’espace de travail.                                                                                                                                                         |
| `Purpose`   | `provider` : la passerelle lit une [clé de fournisseur](/fr/guide/gateway/providers#secret-reference). `delivery` : la passerelle écrit une [clé virtuelle renouvelée](/fr/guide/gateway/virtual-keys#schedule). |
| `Origin`    | Obligatoire pour `provider` : l’origine du fournisseur qui peut recevoir la clé, par exemple `https://api.openai.com`. Consultez [Origines approuvées](#secret-origin).                                          |
| `Backend`   | `vault`, `infisical`, `aws`, `google` ou `azure`.                                                                                                                                                                |
| `Secret`    | Nom ou chemin du secret dans le coffre.                                                                                                                                                                          |
| `TokenEnv`  | Nom de la variable d’environnement qui contient le jeton du coffre. Ce champ est facultatif uniquement pour `aws`, où le jeton est celui de la session.                                                          |

| Backend     | Champs supplémentaires                                                                                                    |
| ----------- | ------------------------------------------------------------------------------------------------------------------------- |
| `vault`     | `Endpoint` (origine HTTPS), `Mount` d’un moteur KV version 2 et `Field`. Une écriture remplace tout le contenu du chemin. |
| `infisical` | `Endpoint` (origine HTTPS), `Project`, `Environment` et, éventuellement, `Path`, qui commence par `/`.                    |
| `aws`       | `Region` et les noms de variables `AccessKeyEnv` et `SecretKeyEnv`.                                                       |
| `google`    | `Project`.                                                                                                                |
| `azure`     | `Vault`, le nom du coffre Key Vault.                                                                                      |

- La passerelle utilise le jeton tel quel et ne le renouvelle pas. Si le jeton a une durée de vie courte, un autre processus doit en fournir un nouveau et redémarrer la passerelle.
- Utilisez une identité disposant uniquement de droits de lecture pour `provider` et une autre disposant uniquement de droits d’écriture pour `delivery`.
- Une seule entrée incorrecte rend toutes les entrées inutilisables. Le serveur démarre tout de même, mais chaque utilisation d’une référence échoue.

### Origines approuvées {#secret-origin}

Une entrée `provider` désigne la seule origine de fournisseur qui peut recevoir sa clé. Définissez `Origin` avec le schéma, l’hôte et le port éventuel de l’URL de base du fournisseur, sans chemin. Pour l’URL de base `https://api.openai.com/v1`, l’origine est `https://api.openai.com`. N’indiquez le port que si l’URL de base le précise. Le protocole HTTP non chiffré n’est valide que pour `localhost` ou une adresse de bouclage.

Vous ne pouvez utiliser la référence que pour un fournisseur de cette origine. La passerelle vérifie l’origine lorsque vous enregistrez la clé, puis de nouveau avant de lire le coffre. Une entrée `delivery` n’utilise pas `Origin`.

Si vous effectuez la mise à niveau depuis une version sans `Origin`, ajoutez ce champ à chaque entrée `provider` et redémarrez la passerelle. Jusque-là, la passerelle ne lit pas le secret. Vous n’avez pas besoin d’enregistrer à nouveau la clé.

## Destinations des webhooks {#webhooks}

`WEBHOOKS` enregistre les destinations des [alertes](/fr/guide/gateway/monitoring#alerts) et des notifications d’arrêt des [exécutions d’agents](/fr/guide/gateway/agent-runs).

```json
[
  {
    "Workspace": "<workspace-id>",
    "Name": "ops",
    "URL": "https://hooks.example.org/gateway",
    "Secret": "<at-least-32-characters>"
  }
]
```

- `URL` doit utiliser HTTPS. Le champ `Name` est unique dans l’espace de travail.
- `Secret` sert à signer les événements. Il contient au moins 32 octets. Générez-le avec `openssl rand -hex 32`.
- Cette variable contient des secrets. Fournissez-la donc à partir d’un gestionnaire de secrets.

Une valeur incorrecte n’empêche pas le serveur de démarrer. L’erreur s’affiche lorsque vous enregistrez une règle d’alerte qui utilise la destination.

## Paramètres incorrects

Si un paramètre est incorrect, `serve` s’arrête avec le message `gateway failed. Check the installation settings, database and listener`. Le message ne précise pas le paramètre en cause. La section [Dépannage](/fr/guide/gateway/troubleshooting#start) explique comment l’identifier.
