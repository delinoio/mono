# Dépannage

Recherchez le message, le statut ou le code que vous voyez. Chaque entrée indique la cause et la solution.

Deux outils répondent à la plupart des questions concernant les requêtes refusées :

- L’en-tête `X-Delino-Gateway-Code` de la réponse indique le nom de l’erreur. L’[API d’inférence](/fr/guide/gateway/inference-api#errors) répertorie tous les codes.
- Une [simulation](/fr/guide/gateway/routing#simulate) indique pourquoi chaque route a été refusée.

## La passerelle ne démarre pas {#start}

`serve` affiche le même message pour tous les problèmes : `gateway failed. Check the installation settings, database and listener`. Vérifiez les causes suivantes dans cet ordre :

1. **Base de données :** connectez-vous avec `psql "$DATABASE_URL"` depuis le même hôte ou conteneur. Le rôle doit pouvoir créer une table. Dans un conteneur, `127.0.0.1` ne désigne pas l’hôte.
2. **Clé d’installation :** cette commande doit afficher `32` :

   ```sh
   printf '%s' "$MASTER_KEY" | openssl base64 -d -A | wc -c
   ```

   La clé doit également être celle qui a servi à créer le contenu de la base de données. Une autre clé produit le même message.

3. **Adresse d’écoute :** un autre processus utilise peut-être le port indiqué dans `ADDR`.
4. **Durées de conservation :** `REQUEST_TTL`, `USAGE_TTL`, `AUDIT_TTL` et `IDEMPOTENCY_TTL` doivent avoir des valeurs positives, exprimées en `h`, `m` ou `s`. `30d` n’est pas valide.
5. **Paramètres facultatifs :** supprimez `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `HYBRID`, `PUBLIC_ORIGIN`, `OPENAI_BILLING`, `STOP_ATTEMPTS`, `TRUSTED_PROXY`, `MODELS_DEV_URL` et les points de terminaison OTLP, puis rétablissez-les un par un. L’émetteur OIDC doit répondre au démarrage de la passerelle.

| Message                                                                                                  | Cause et solution                                                                                                                                |
| -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| `incompatible installation state. Use a new database for Delino Gateway`                                 | La base de données appartient à un autre produit, plus ancien. Utilisez une base de données vide.                                                |
| `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login` | Les paramètres sont incorrects, le mot de passe contient moins de 12 octets, l’adresse e-mail n’est pas valide ou un propriétaire existe déjà.   |
| `This Gateway build includes the API and CLI only.`                                                      | L’exécutable a été compilé sans la console. Utilisez une version publiée ou [compilez-le avec la console](/fr/guide/gateway/installation#build). |

`GET /readyz` renvoie le statut 503 si la passerelle ne peut pas lire sa base de données. Avec [Hybrid](/fr/guide/gateway/cloud#hybrid), il renvoie également le statut 503 en l’absence de politique valide.

## Erreurs de la CLI

| Message                                                                       | Cause et solution                                                                                                                                                                                                                                                                                                                                                                         |
| ----------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `gateway connection failed. Check the URL and action outcome before retrying` | L’adresse est incorrecte, le serveur ne fonctionne pas ou l’appel a pris plus de deux minutes. Avant de répéter une modification, vérifiez si elle a été enregistrée.                                                                                                                                                                                                                     |
| `use HTTPS or a local HTTP URL with a loopback IP address`                    | Utilisez `http://127.0.0.1:8080` au lieu de `http://localhost:8080`. Pour un autre hôte, utilisez HTTPS.                                                                                                                                                                                                                                                                                  |
| `pipe a password or set DELINO_GATEWAY_PASSWORD to avoid terminal echo`       | La commande ne demande pas de mot de passe. [Transmettez-le par un tube](/fr/guide/gateway/cli#session).                                                                                                                                                                                                                                                                                  |
| `sign in again or check the service account token`                            | La session a expiré au bout de 12 heures, `DELINO_GATEWAY_TOKEN` est vide ou le jeton a été révoqué.                                                                                                                                                                                                                                                                                      |
| `access denied. Check the workspace and role grants`                          | Votre [rôle](/fr/guide/gateway/access#roles) n’autorise pas l’action, ou `DELINO_GATEWAY_WORKSPACE` est absent ou incorrect. Lorsque Hybrid est actif, les modifications locales de la politique sont également refusées.                                                                                                                                                                 |
| `check the action name and input fields`                                      | L’action n’existe pas, un nom de champ ou une valeur est incorrect, ou le JSON fait référence à un objet qui n’existe pas. Les noms de champs commencent par une majuscule. Sur la même ligne, `message`, `field` et `hint` décrivent le problème. `field` est le chemin dans l’entrée, par exemple `/Routes/0/Provider`. `delino-gateway actions <action>` affiche les champs autorisés. |
| `refresh the current state before submitting changes`                         | L’objet existe déjà ou la configuration a changé depuis l’aperçu. Consultez l’état actuel, puis réessayez.                                                                                                                                                                                                                                                                                |
| `input must be one JSON object`                                               | L’entrée est vide, n’est pas au format JSON ou est une liste.                                                                                                                                                                                                                                                                                                                             |

Dans les versions ultérieures à la 0.4.0, une erreur `invalid_argument` indique le champ et le problème si vous pouvez corriger l’entrée. Voici les causes fréquentes :

- `provider.set` : l’URL de base utilise HTTP pour un hôte non local ou contient une chaîne de requête. Il se peut aussi que vous ayez modifié l’URL de base alors que le fournisseur possède une clé.
- `provider.delete` : une route ou une clé de fournisseur utilise encore le fournisseur.
- `alias.set` : le fournisseur n’existe pas, le fournisseur exige une clé et la route n’en a pas, la clé de fournisseur appartient à un autre fournisseur ou l’alias mélange des routes simulées et réelles. Deux routes ayant le même fournisseur, la même clé, le même modèle et la même version sont également refusées.
- `policy.set` : une fenêtre n’a pas de `TimeZone`, ou `Reset` ne respecte pas le format `HH:MM`. Il se peut aussi que `Priorities` contienne une classe que la file d’attente ne définit pas.
- `monitor.configure` : la destination ne figure pas dans `WEBHOOKS` pour cet espace de travail.
- `config.preview` : le document contient un champ dont le nom évoque un secret, tel que `api_key`, ou un champ inconnu.

## Une application reçoit une erreur

### 400 `invalid_request`

La passerelle connaît les champs de chaque API et refuse les autres. Supprimez les champs et les paramètres de requête qui ne font pas partie de l’API native. Une cause fréquente est une requête sans `model` dans un espace de travail sans alias par défaut. Dans la version 0.3.0 et les versions antérieures, les méthodes `client.beta` du [SDK Anthropic](/fr/guide/gateway/applications) en sont une autre.

### 401 `authentication`

- La clé virtuelle est incorrecte, a expiré ou a été révoquée. Les jetons émis commencent par `dgv_` ou `dge_`.
- L’application envoie deux identifiants d’accès différents, par exemple dans `Authorization` et `X-Api-Key`.
- Une clé éphémère associée à une exécution nécessite l’en-tête `X-Delino-Gateway-Run`. Une exécution arrêtée n’accepte aucune requête.
- Un jeton de gestion (`dgs_` ou `dgsa_`) ne fonctionne pas pour l’inférence.

### 401 ou 403 `upstream_failure`

Le fournisseur a refusé la clé de fournisseur ou la requête, et aucune autre route n’a pu traiter la requête. Vérifiez la clé auprès du fournisseur et [enregistrez le nouveau secret](/fr/guide/gateway/providers#rotate). `credential.list` indique si la clé est [bloquée](/fr/guide/gateway/routing#blocked-keys).

### `credential_exhausted`

Le compte auprès du fournisseur n’a plus de solde, de quota ou d’abonnement. Il ne s’agit pas d’un budget de la passerelle. Corrigez la situation du compte auprès du fournisseur, puis enregistrez à nouveau la clé de fournisseur sous le même nom. La passerelle l’utilisera alors immédiatement.

### 402 `budget_exhausted`

Un budget est épuisé ou un plafond cumulé sur toute la durée de vie a été atteint. Utilisez `policy.get` avec la clé et consultez les **Alertes budgétaires** dans **Santé**. Les requêtes à l’issue incertaine immobilisent une partie du budget, [régularisez-les](/fr/guide/gateway/usage#settle) donc. Augmentez la limite ou attendez la période suivante.

### 403 `permission_denied`

- Le propriétaire de la clé virtuelle n’a plus l’autorisation `use` dans l’espace de travail.
- Une règle relative au contenu ou aux outils a bloqué la requête. Les `Events` de la requête indiquent la règle.
- La politique de la clé ne définit pas de `TrustedCustomer` pour l’en-tête client ou n’autorise pas la classe de priorité.
- Avec Hybrid, la politique a expiré.

### 422 `no_eligible_route` {#denied}

L’alias n’existe pas ou aucune route ne peut traiter la requête. Simulez la requête et recherchez les motifs dans `Denied` :

| Motif                                                  | Solution                                                                                                                                                                                                                                                                |
| ------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Aucune entrée dans `Denied`                            | Le nom de l’alias est incorrect.                                                                                                                                                                                                                                        |
| `unsupported:/v1/...`                                  | Ajoutez le chemin à la liste `Operations` du fournisseur.                                                                                                                                                                                                               |
| `unsupported:streaming`, `unsupported:tools` et autres | Ajoutez la fonctionnalité à la liste `Features` de la route si le modèle la prend en charge.                                                                                                                                                                            |
| `context_limit`                                        | Définissez `Context` pour la route. Si ce paramètre est déjà défini, la taille cumulée de l’entrée et de la sortie maximale est trop importante.                                                                                                                        |
| `model_denied`, `provider_denied`                      | La politique ou la clé virtuelle n’autorise pas la route. `Models` doit contenir l’identifiant du modèle chez le fournisseur, et non l’alias.                                                                                                                           |
| `region_denied`, `retention_denied`, `local_only`      | Les règles d’accès ne correspondent pas à `Region`, à `RetentionDays` ou au fournisseur.                                                                                                                                                                                |
| `ip_denied`                                            | L’adresse du client ne figure pas dans `CIDRs`. Derrière un proxy, il s’agit de l’adresse du proxy.                                                                                                                                                                     |
| `credential_grant_denied`                              | La clé de fournisseur est réservée à d’autres utilisateurs, clés virtuelles ou modèles.                                                                                                                                                                                 |
| `credential_unavailable`                               | La clé de fournisseur est absente ou son coffre de secrets n’a pas répondu au cours des 30 dernières secondes.                                                                                                                                                          |
| `pool_owner_denied`, `account_owner_denied`            | La clé virtuelle et le [pool ou le compte](/fr/guide/gateway/account-pools#rules) appartiennent à des personnes différentes.                                                                                                                                            |
| `key_holder_denied`                                    | Une autre personne a émis, renouvelé ou dérivé la clé virtuelle, ou une ancienne version l’a émise. [Renouvelez la clé](/fr/guide/gateway/virtual-keys#rotate) vous-même.                                                                                               |
| `account_owner_unavailable`                            | Le propriétaire n’a pas l’autorisation `use` dans l’espace de travail ou a récupéré son mot de passe. Après une récupération, [confirmez de nouveau le compte](/fr/guide/gateway/account-pools#manage).                                                                 |
| `model_not_offered`                                    | Le fournisseur du compte ne répertorie pas le modèle. Consultez `model.list` ou ajoutez le nom aux `Models` du [pool](/fr/guide/gateway/account-pools#pool).                                                                                                            |
| `pool_without_accounts`                                | Le pool est vide. [Connectez un compte](/fr/guide/gateway/account-pools#connect).                                                                                                                                                                                       |
| `key_unavailable`                                      | La clé de fournisseur est [bloquée](/fr/guide/gateway/routing#blocked-keys). `Block` dans `credential.list` indique la cause et la fin du blocage.                                                                                                                      |
| `quota_exhausted`                                      | Le fournisseur a signalé que son quota était épuisé. Attendez l’heure de réinitialisation indiquée dans **Clés de fournisseur**.                                                                                                                                        |
| `provider_unhealthy`                                   | Le modèle a échoué plusieurs fois de suite. La passerelle le réessaie après un délai d’attente, et une [sonde de santé](/fr/guide/gateway/routing#health) réussie le rétablit plus tôt. Dans la version 0.7.1 et les versions antérieures, seule une sonde le rétablit. |
| `stale_model`                                          | La dernière synchronisation de la liste des modèles a échoué ou le modèle n’y figure plus. [Synchronisez](/fr/guide/gateway/providers#models) à nouveau la liste.                                                                                                       |
| `retired_model`                                        | La date de retrait est passée. Associez un autre modèle.                                                                                                                                                                                                                |

Si la simulation trouve une route, mais que `Denial` contient un texte tel que `budget exhausted` ou `rate limit reached`, c’est une limite qui refuse la requête.

### 429

`rate_limit` provient de la limite `RPM` ou `TPM` de la passerelle, ou du fournisseur. Si l’erreur provient du fournisseur, le journal des requêtes affiche une tentative avec le statut 429. La passerelle répond aussi avec ce code tant que toutes les routes attendent à cause d’une limite du fournisseur ou d’un [modèle défaillant](/fr/guide/gateway/routing#health). Attendez la durée indiquée par `Retry-After`. Pour `capacity`, augmentez `Concurrency` ou activez la [file d’attente](/fr/guide/gateway/policies#queue). Pour `queue_full` et `queue_expired`, augmentez le nombre de requêtes simultanées ou les limites de la file d’attente.

### 502 `uncertain` et 504 `timeout`

Le fournisseur a peut-être effectué le travail. Consultez les données d’utilisation chez le fournisseur avant de renvoyer la requête et [régularisez la requête](/fr/guide/gateway/usage#settle).

Si les réponses longues s’interrompent toujours au bout de 120 secondes, augmentez `TimeoutSeconds` dans l’[espace de travail](/fr/guide/gateway/configuration#settings) ainsi que dans chaque route de l’alias.

### 503 `price_unknown`

La route n’a pas de tarif d’entrée ou de sortie, ou la requête contient un fichier dont le coût ne peut pas être estimé. Définissez les tarifs dans la route ou dans le catalogue de modèles. Pour un modèle gratuit, consultez [Tarifs nuls](/fr/guide/gateway/providers#zero-prices).

### 503 `verification_failed`

La passerelle ne peut pas utiliser sa base de données ou elle est en cours d’arrêt. Vérifiez `GET /readyz`.

## La console

| Problème                                                     | Cause et solution                                                                                                                                                                                                                                                                               |
| ------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| La page de connexion s’ouvre à nouveau après un rechargement | La session a expiré ou le navigateur bloque les cookies ou le stockage propre à l’onglet. Chaque onglet du navigateur possède sa propre session. Après une invitation, une réinitialisation du mot de passe ou une connexion OIDC, un rechargement met toujours fin à la session dans l’onglet. |
| **Aucun espace de travail sélectionné.**                     | Vous n’avez aucun rôle incluant un espace de travail. Demandez un rôle à un administrateur.                                                                                                                                                                                                     |
| **Données obsolètes. Actualisez pour voir les changements.** | La page date de plus d’une minute. Sélectionnez **Actualiser**.                                                                                                                                                                                                                                 |
| Un bouton visible pour une autre personne est absent         | Votre rôle ne dispose pas de l’autorisation nécessaire.                                                                                                                                                                                                                                         |
| **Utilisation** est vide après un test                       | Les requêtes simulées ne sont pas comptabilisées dans les données d’utilisation. Consultez **Requêtes**.                                                                                                                                                                                        |
| **Ce fournisseur existe déjà. Choisissez un autre nom.**     | La console ne remplace pas les fournisseurs existants. Utilisez [`provider.set`](/fr/guide/gateway/providers) dans la CLI.                                                                                                                                                                      |

## Les alertes n’arrivent pas

1. Ouvrez **Santé**, puis **Règles d’alerte et Webhooks**. Une livraison suspendue a épuisé toutes ses tentatives. Corrigez le problème du côté du destinataire, puis relancez l’envoi de l’événement.
2. S’il n’y a aucune livraison, la condition ne s’est pas produite ou la règle a été activée après sa survenue. Une règle budgétaire envoie un événement par période budgétaire.
3. Assurez-vous que `WEBHOOKS` est identique sur tous les processus.
4. Le destinataire doit répondre avec un statut compris entre 200 et 299 dans un délai de 10 secondes.

## Vos propres comptes et agents d’IA {#accounts}

| Problème                                                            | Cause et solution                                                                                                                                                                                                               |
| ------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Result: unverified` après `account connect`                        | La clé est enregistrée, mais il n’est pas encore confirmé que le fournisseur l’accepte. Consultez `delino-gateway account status` plus tard, ou ajoutez `--test` pour envoyer une requête réelle, qui peut entraîner des frais. |
| `Result: rejected`, ou l’état `reconnect_needed`                    | Le fournisseur a refusé la clé ou la clé a expiré. Créez une nouvelle clé et utilisez `delino-gateway account reconnect <name>`.                                                                                                |
| La commande demande une déclaration et n’enregistre rien            | Lisez les conditions du fournisseur. Si la déclaration est exacte pour votre compte, ajoutez `--own-account`.                                                                                                                   |
| La page locale ne s’ouvre pas                                       | La page n’est accessible que sur l’ordinateur où la commande s’exécute, pendant 10 minutes. Sur un ordinateur distant, utilisez un terminal ou `--stdin`.                                                                       |
| L’un de vos comptes n’affiche aucune valeur ou aucune part utilisée | Le modèle n’a pas de tarif, ou le forfait n’a ni prix ni `LimitUSD`. [Décrivez le forfait](/fr/guide/gateway/account-pools#plan).                                                                                               |
| L’agent ne voit pas les outils de la passerelle                     | Redémarrez le client après `delino mcp install`. Vérifiez la connexion avec `delino-gateway whoami`. Le serveur utilise la connexion enregistrée et ne reçoit une variable d’environnement que si le client la transmet.        |
| `this action needs a server with --allow <level>`                   | Le [niveau](/fr/guide/gateway/ai-agents#levels) du serveur MCP est trop bas. Si vous acceptez la modification, exécutez de nouveau `delino mcp install` avec ce niveau.                                                         |

## Obtenir de l’aide

[Ouvrez un ticket sur GitHub](https://github.com/delinoio/mono/issues/new). Indiquez la version, les identifiants des requêtes, le résultat attendu, le résultat obtenu et un exemple minimal avec des données fictives. N’incluez pas de jetons, de prompts, de clés de fournisseur ni de configuration complète.
