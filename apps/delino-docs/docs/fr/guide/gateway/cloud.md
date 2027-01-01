# Gateway Cloud

Gateway Cloud est une version préliminaire hébergée de Delino Gateway. Deux modes sont disponibles :

- **Inférence hébergée :** Delino exploite la passerelle. Vos applications envoient leurs requêtes à `https://gateway.api.delino.io` et vous fournissez vos propres clés de fournisseur.
- **Hybrid :** votre propre installation traite les requêtes. Vous publiez sa politique dans Gateway Cloud, qui reçoit son état et ses données d’utilisation globales.

Vous payez directement les fournisseurs de modèles. Pour l’inférence hébergée, Gateway Cloud facture en plus 0,1 crédit par requête de modèle réussie. [Associez donc un compte de facturation](/fr/guide/accounts-billing#set-up-billing) avant d’envoyer des requêtes à un fournisseur. Les requêtes simulées et Hybrid ne sont pas facturés.

Vous avez besoin d’un [compte Delino](/fr/guide/accounts-billing/account).

## Utiliser la console web {#console}

1. Connectez-vous à [Delino Console](https://console.delino.io). Votre organisation personnelle est créée automatiquement. Ouvrez [Gateway Cloud](https://console.delino.io/products/gateway), qui affiche la **Vue d’ensemble** de votre organisation personnelle. Pour travailler en équipe, sélectionnez d’abord son organisation dans Delino Console, puis ouvrez Gateway Cloud depuis cette organisation. L’ouverture de Gateway Cloud ne crée aucun espace de travail : un administrateur Gateway crée d’abord une équipe sous **Accès**, ce qui crée également son espace de travail `Default`.
2. Ajoutez un fournisseur, une clé de fournisseur et un alias. Les pages sont les mêmes que dans la console de votre propre installation, à l’exception des [fonctionnalités indisponibles dans Gateway Cloud](#differences).
3. Créez une clé virtuelle. La page **Vue d’ensemble** affiche l’URL de base à utiliser avec les SDK.
4. Pour utiliser plusieurs de vos propres abonnements, ouvrez **Comptes**. **Modèles** affiche les changements de tarif importants qui attendent votre décision.

La page **Installations** permet d’enregistrer et de gérer les installations de [Hybrid](#hybrid).

La console n’a pas encore de page **Santé** ni **Configuration**, et elle ne permet pas de créer des jetons de service. Pour les alertes, le journal d’audit, la [configuration de l’espace de travail](/fr/guide/gateway/configuration) et les [jetons de service](#service-tokens), utilisez l’outil en ligne de commande.

Les sections suivantes décrivent les mêmes tâches en ligne de commande.

## Préparer la ligne de commande {#before-you-start}

- [Installez l’archive ou l’image](/fr/guide/gateway/installation) de `delino-gateway` en version 0.7.0 ou ultérieure.
- Demandez à l’administrateur qui vous a donné accès à la préversion le point de terminaison de connexion et l’ID d’application. La commande ne définit aucune valeur par défaut pour ces paramètres.
- Installez `jq`. Les exemples sont écrits pour Bash.

## Se connecter en ligne de commande {#sign-in}

1. Définissez les paramètres de connexion et l’ID de l’organisation pour Gateway Cloud.

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_CLOUD_ORGANIZATION_ID=<organization-id>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. Lancez la procédure de connexion. La commande affiche une adresse web et un code. Ouvrez l’adresse, connectez-vous et saisissez le code.

   ```bash
   delino-gateway cloud login --save
   delino-gateway cloud whoami
   ```

La commande [enregistre vos informations de connexion](/fr/guide/gateway/cli#saved-login) ainsi que votre premier espace de travail pour les prochaines commandes `cloud`. Elle renouvelle automatiquement le jeton d’accès. Pour révoquer et supprimer les informations de connexion, exécutez `delino-gateway cloud logout`.

Les versions ultérieures à la 0.7.4 ne peuvent pas renouveler une connexion qu’une version antérieure a enregistrée dans le trousseau du système d’exploitation. Après la mise à niveau, exécutez à nouveau `delino-gateway cloud login --save`.

Pour conserver plutôt le jeton uniquement dans le terminal actuel, utilisez cette commande :

```bash
export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
```

Ce jeton a une courte durée de validité. Lorsqu’une commande renvoie `unauthenticated`, reconnectez-vous. Une fois que vous avez terminé, exécutez `unset DELINO_GATEWAY_CLOUD_TOKEN`.

## Utiliser l’inférence hébergée {#hosted}

1. Récupérez l’ID de l’espace de travail créé dans Gateway Cloud.

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. Ajoutez un fournisseur simulé et un alias :

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
   ```

3. Créez une clé virtuelle et envoyez une requête :

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

Pour utiliser un fournisseur réel, suivez les instructions de la page [Fournisseurs et clés](/fr/guide/gateway/providers) en utilisant `cloud rpc` et `--workspace`. Définissez des [limites](/fr/guide/gateway/policies) avant de créer des clés. Pour vos applications, utilisez l’URL de base `https://gateway.api.delino.io/v1` avec les SDK OpenAI et `https://gateway.api.delino.io` avec les SDK Anthropic et Google.

Ces commandes fonctionnent également avec Gateway Cloud :

- `delino-gateway account connect <service> --name <name> --pool <pool> --cloud` connecte [vos propres abonnements](/fr/guide/gateway/account-pools).
- `delino-gateway setup <client> --model <alias> --issue-key --cloud` configure [Claude Code, Codex ou OpenCode](/fr/guide/gateway/applications#coding-agents).
- `delino mcp install <client> --cloud` permet à un [agent d’IA](/fr/guide/gateway/ai-agents) d’exploiter votre espace de travail.

L’interface en ligne de commande n’utilise ni `DELINO_GATEWAY_WORKSPACE`, ni `DELINO_GATEWAY_TOKEN`, ni `DELINO_GATEWAY_URL` pour les commandes `cloud`. Indiquez l’espace de travail avec `--workspace` ou utilisez celui de la connexion enregistrée.

### Différences par rapport à votre propre installation {#differences}

- Un fournisseur réel doit exiger une clé et son URL de base doit avoir une origine HTTPS approuvée par Delino. Pour toute autre origine, `provider.set` échoue avec l’erreur `permission_denied`. Par défaut, les origines de tous les préréglages dotés d’une URL de base publique sont approuvées. Un fournisseur situé sur votre propre réseau n’est pas utilisable.
- Indiquez la clé de fournisseur dans `Secret`. Les références à des coffres de secrets ne sont pas disponibles.
- Vous pouvez créer des équipes, des espaces de travail et des [jetons de service](#service-tokens). Le propriétaire administre tous les produits. Dans **Paramètres** → **Autorisations**, il accorde aux autres membres, y compris aux administrateurs de l’organisation, un accès par produit.
- Les fonctionnalités suivantes ne sont pas disponibles : sauvegarde et restauration, exécutions d’agents, rotation planifiée des clés, webhooks, page d’état publique, relevés des fournisseurs et connexion OIDC.
- Vous pouvez modifier l’intégralité de la [configuration de l’espace de travail](/fr/guide/gateway/configuration) avec `config.preview`, `config.apply`, `config.history` et `config.rollback`. Chaque fournisseur de cette configuration doit être un fournisseur simulé ou utiliser une origine approuvée et exiger une clé. `config.import` supprime les autres points de terminaison et signale un avertissement.
- La valeur de `Health.ProbeInterval` doit être égale à 0 ou correspondre à une durée d’au moins une minute. Sans sondes, un [modèle défaillant](/fr/guide/gateway/routing#health) ne se rétablit qu’à l’occasion d’une requête ultérieure.
- Une [règle d’accès](/fr/guide/gateway/policies#access) `CIDRs` compare l’adresse IP de votre client.
- Une règle de surveillance ne peut pas comporter de champ `Destination`. Consultez les [alertes enregistrées](/fr/guide/gateway/monitoring#recorded-alerts) avec `monitor.get` et l’état de santé des fournisseurs avec `status.get`.

Les détails des requêtes sont conservés pendant 30 jours. Les relevés d’utilisation et les entrées du journal d’audit sont conservés pendant 365 jours.

### Donner à un programme son propre accès {#service-tokens}

Le jeton de `cloud login` a une courte durée de validité. Pour un agent d’IA ou un autre programme, créez un jeton de service pour un seul espace de travail. N’indiquez que les autorisations dont le programme a besoin. Dans cet exemple, le jeton est valable 30 jours :

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

Sous macOS, utilisez `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ` pour la première ligne.

Le fichier `service.json` contient le jeton. Transférez la valeur de `Token` dans le gestionnaire de secrets du programme sous le nom `DELINO_GATEWAY_CLOUD_TOKEN`, puis supprimez le fichier.

- Si le programme dispose de son propre compte utilisateur sur un ordinateur, il peut à la place [enregistrer le jeton](/fr/guide/gateway/cli#saved-login) avec `delino-gateway cloud login --token --save`.
- `Scope` est l’ID d’une équipe ou d’un espace de travail. Le champ `ExpiresAt` est facultatif et permet de fixer une date d’expiration dans un délai maximal de 365 jours.
- `Permissions` peut contenir `view`, `use`, `manage` et `manage_keys`. Un programme qui connecte des comptes ou modifie des pools a besoin de `manage_keys`. Pour vérifier un nouveau compte et afficher son état, il a aussi besoin de `view`. Pour créer une clé virtuelle, il a besoin de `manage` et `use`.
- Le jeton fonctionne avec `cloud rpc`, ainsi qu’avec les commandes `account`, `setup` et `delino mcp` avec l’option `--cloud`. Il ne permet pas d’exécuter des inférences, de modifier les installations de Hybrid ni de créer des équipes, des espaces de travail ou d’autres jetons de service.
- `identity.list` affiche les comptes de service actifs dans `Services`. Pour en révoquer un, utilisez `service.revoke` avec son `ID`. Les clés virtuelles que le compte a créées pour lui-même cessent de fonctionner au même moment.

## Gérer votre installation avec Hybrid {#hybrid}

Avec Hybrid, votre installation continue de traiter toutes les requêtes et conserve les clés de fournisseur. C’est elle qui établit la connexion à Gateway Cloud. Vous n’avez donc pas besoin d’autoriser les connexions entrantes.

### Connecter une installation

1. Configurez les fournisseurs, les clés de fournisseur et les routes dans votre installation. Conservez les informations de la [session de gestion locale](/fr/guide/gateway/cli#session) dans `DELINO_GATEWAY_TOKEN` et `DELINO_GATEWAY_WORKSPACE`, et le jeton cloud dans `DELINO_GATEWAY_CLOUD_TOKEN`.
2. Enregistrez l’installation. Le nom permet aux personnes de l’identifier et peut compter jusqu’à 128 octets. Chacune de vos installations doit avoir son propre nom jusqu’à sa révocation. Gateway Cloud limite aussi le nombre d’installations par compte, y compris les installations révoquées.

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. Publiez la configuration actuelle comme première version. Le document est un objet JSON comportant une entrée par espace de travail. Lors de la première publication, la version attendue est 0.

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   Si plusieurs espaces de travail sont configurés dans l’installation, regroupez-les tous dans le même objet. Avant de publier, vérifiez que les noms, les URL et les réponses simulées ne contiennent ni secrets ni données de clients.

4. Transférez deux valeurs de `registration` dans le gestionnaire de secrets de l’installation : `.credentials.token` sous le nom `HYBRID_TOKEN` et `.credentials.signingKey` sous le nom `HYBRID_SIGNING_KEY`. Gateway Cloud ne les affichera plus. Exécutez ensuite `unset registration`.
5. Définissez `HYBRID` pour chaque processus de l’installation, puis redémarrez l’installation. `Validity` est exprimé en nanosecondes : la valeur ci-dessous correspond à cinq minutes.

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. Vérifiez la connexion. La valeur de `Serving` doit être `true`.

   ```bash
   delino-gateway rpc hybrid.status
   ```

   La console affiche les mêmes données dans l’onglet **Hybrid** de la page **Accès**. Seul le propriétaire de l’installation peut les consulter.

### Modifier la politique

1. Consultez la version et la politique actuelles :

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. Modifiez la politique complète et publiez-la en indiquant le numéro de version actuel :

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

L’installation vérifie la nouvelle version en quelques secondes et l’applique. Si une autre personne a publié une version entre-temps, la commande échoue avec l’erreur `failed_precondition`. Consultez à nouveau la politique.

Tant que Hybrid est actif, l’installation refuse les modifications locales des fournisseurs, des alias, des politiques et de la configuration, ainsi que les restaurations. Les clés de fournisseur, les clés virtuelles et les rôles restent locaux et vous pouvez les modifier.

Gateway Cloud ne peut ni ajouter ni modifier un fournisseur. Les fournisseurs de la politique publiée doivent être les mêmes que ceux de l’installation. Pour modifier un fournisseur :

1. Supprimez les trois paramètres `HYBRID` de l’installation, puis redémarrez-la.
2. Modifiez le fournisseur localement.
3. Publiez la nouvelle configuration.
4. Rétablissez les paramètres, puis redémarrez à nouveau l’installation.

### Perte de connexion

Chaque synchronisation réussie prolonge la validité de la politique de cinq minutes ou de la durée indiquée par `Validity` si celle-ci est plus courte. En cas de perte de connexion, l’installation continue d’utiliser la dernière politique jusqu’à l’expiration de ce délai. Elle refuse ensuite toutes les requêtes avec le code d’état 403 et `GET /readyz` renvoie le code 503. Elle accepte de nouveau les requêtes dès qu’une synchronisation réussit.

### Consulter l’état et l’utilisation

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

Le résultat contient le dernier état signalé, son horodatage dans `reportedUnix` et les données d’utilisation par heure, sur un maximum de 168 heures. L’état peut être ancien, vérifiez donc son horodatage. Pour consulter les données d’utilisation antérieures, ajoutez après l’ID de l’installation l’horodatage Unix en secondes de l’heure la plus ancienne renvoyée.

Si l’envoi d’un rapport échoue plusieurs fois, l’installation le met en attente. Corrigez le problème, puis utilisez **Réessayer une livraison par ID** dans l’onglet **Hybrid** ou `hybrid.replay` avec l’`ID` figurant dans `HeldIDs`.

### Données reçues par Gateway Cloud {#hybrid-data}

- La configuration publiée.
- L’état : version de la politique, dernière synchronisation, expiration, état du traitement des requêtes, échec de synchronisation et nombre de rapports en attente.
- Les données d’utilisation horaires de l’ensemble de l’installation : requêtes, jetons d’entrée, jetons de sortie et coût. Dans les versions ultérieures à la 0.7.4, l’installation envoie l’utilisation d’une heure au moins cinq minutes après la fin de cette heure.

Gateway Cloud ne reçoit ni les prompts, ni les réponses, ni les clés de fournisseur, ni les clés virtuelles, ni les données d’utilisation par clé ou par client.

### Renouveler les identifiants de connexion ou révoquer la connexion

- `delino-gateway cloud rotate "$installation" --json` remplace le jeton et la clé de signature. Les anciennes valeurs cessent immédiatement de fonctionner. Configurez donc les nouvelles valeurs pour chaque processus avant l’expiration de la politique actuelle.
- `delino-gateway cloud revoke "$installation"` met définitivement fin à l’enregistrement. L’installation peut continuer d’utiliser la dernière politique pendant cinq minutes au maximum. Pour utiliser l’installation sans Gateway Cloud, supprimez les paramètres `HYBRID` et redémarrez-la. Elle conserve la dernière politique comme configuration locale.

## Étapes suivantes

- [Sécurité et données](/fr/guide/gateway/security) compare les données stockées dans chaque mode.
- [Référence des commandes](/fr/guide/gateway/cli) répertorie les commandes cloud.
