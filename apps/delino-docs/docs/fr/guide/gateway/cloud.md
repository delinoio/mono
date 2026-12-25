# Gateway Cloud

Gateway Cloud est une version hébergée en préversion de Delino Gateway. Elle propose deux modes :

- **Inférence hébergée :** Delino exploite la passerelle. Vos applications envoient des requêtes à `https://gateway.api.delino.io` et vous fournissez vos propres clés de fournisseur.
- **Hybride :** votre propre installation traite les requêtes. Vous publiez sa politique dans Gateway Cloud, qui reçoit l’état de l’installation et ses données d’utilisation globales.

Vous payez directement les fournisseurs de modèles. Gateway Cloud ne facture aucuns frais supplémentaires pendant la préversion et ne nécessite aucun compte de facturation.

## Avant de commencer

- [Installez l’archive ou l’image](/fr/guide/gateway/installation) de `delino-gateway` en version 0.2.0 ou ultérieure. Gateway Cloud ne dispose pas de console web. Vous utilisez les commandes `delino-gateway cloud`.
- Vous avez besoin d’un compte Delino. Vous pouvez le gérer sur [Delino Accounts](https://accounts.delino.io).
- Demandez le point de terminaison de connexion et l’ID de l’application pour la préversion à l’administrateur qui vous a accordé l’accès. La commande ne définit aucune valeur par défaut pour ces paramètres.
- Installez `jq`. Les exemples sont conçus pour Bash.

## Se connecter {#sign-in}

1. Définissez les deux valeurs :

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. Lancez la connexion. La commande affiche une adresse web et un code. Ouvrez l’adresse, connectez-vous et saisissez le code.

   ```bash
   export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
   ```

La commande écrit le jeton uniquement sur la sortie standard. L’exemple ne l’affiche donc pas. Le jeton a une courte durée de validité. Lorsqu’une commande renvoie `unauthenticated`, reconnectez-vous. Lorsque vous avez terminé, exécutez `unset DELINO_GATEWAY_CLOUD_TOKEN`.

## Utiliser l’inférence hébergée {#hosted}

1. Récupérez l’ID de votre espace de travail. Le premier appel crée une organisation privée, une équipe et un espace de travail pour votre compte.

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

3. Générez une clé virtuelle et envoyez une requête :

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

Pour utiliser un fournisseur réel, suivez les instructions de la page [Fournisseurs et clés](/fr/guide/gateway/providers) en utilisant `cloud rpc` et `--workspace`. Définissez des [limites](/fr/guide/gateway/policies) avant de générer des clés. Pour vos applications, utilisez l’URL de base `https://gateway.api.delino.io/v1` pour les SDK OpenAI et `https://gateway.api.delino.io` pour les SDK Anthropic et Google.

L’interface en ligne de commande n’utilise pas `DELINO_GATEWAY_WORKSPACE`, `DELINO_GATEWAY_TOKEN` ni `DELINO_GATEWAY_URL` pour les commandes `cloud`. Indiquez toujours l’espace de travail avec `--workspace`.

### Différences par rapport à votre propre installation {#differences}

- Un fournisseur réel doit exiger une clé et son URL de base doit être une origine HTTPS approuvée par Delino. Pour toute autre origine, `provider.set` échoue avec l’erreur `permission_denied`. Par défaut, l’origine approuvée est `https://api.openai.com`.
- Fournissez la clé du fournisseur dans `Secret`. Les références à des gestionnaires de secrets ne sont pas disponibles.
- Vous pouvez créer des équipes, des espaces de travail et des [jetons de service](#service-tokens), mais vous ne pouvez pas inviter de personnes ni attribuer de rôles.
- Les fonctionnalités suivantes ne sont pas disponibles : sauvegarde et restauration, exécution d’agents, rotation planifiée des clés, webhooks, état public, relevés des fournisseurs et connexion OIDC.
- Vous pouvez modifier l’intégralité de la [configuration de l’espace de travail](/fr/guide/gateway/configuration) avec `config.preview`, `config.apply`, `config.history` et `config.rollback`. Chaque fournisseur de la configuration doit être un fournisseur simulé ou utiliser une origine approuvée et exiger une clé. `config.import` supprime les autres points de terminaison et émet un avertissement.
- `Health.ProbeInterval` doit être défini sur 0 ou sur une durée d’au moins une minute. Sans sondes, un [modèle défaillant](/fr/guide/gateway/routing#health) ne revient pas à l’état opérationnel.
- Une règle de surveillance ne peut pas avoir de `Destination`. Consultez les [alertes enregistrées](/fr/guide/gateway/monitoring#recorded-alerts) avec `monitor.get` et l’état de santé des fournisseurs avec `status.get`.

Les détails des requêtes sont conservés pendant 30 jours. Les enregistrements d’utilisation et les entrées du journal d’audit sont conservés pendant 365 jours.

### Donner à un programme son propre accès {#service-tokens}

Le jeton obtenu avec `cloud login` a une courte durée de validité. Pour un agent d’IA ou un autre programme, créez un jeton de service pour un seul espace de travail. Sélectionnez uniquement les autorisations dont le programme a besoin. Dans cet exemple, le jeton est valide pendant 30 jours :

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

Sur macOS, utilisez `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ` pour la première ligne.

Le fichier `service.json` contient le jeton. Transférez la valeur de `Token` dans le gestionnaire de secrets du programme sous le nom `DELINO_GATEWAY_CLOUD_TOKEN`, puis supprimez le fichier.

- `Scope` est l’ID d’une équipe ou d’un espace de travail. `ExpiresAt` est facultatif et ne peut pas dépasser 365 jours à compter de la date actuelle.
- `Permissions` peut contenir `view`, `use`, `manage` et `manage_keys`.
- Le jeton fonctionne uniquement avec `cloud rpc`. Il ne permet pas d’exécuter d’inférences, de modifier des installations en mode hybride ni de créer des équipes, des espaces de travail ou d’autres jetons de service.
- `identity.list` affiche les comptes de service actifs dans `Services`. Pour en révoquer un, utilisez `service.revoke` avec son `ID`. Les clés virtuelles que le compte a générées pour lui-même cessent de fonctionner au même moment.

## Gérer votre installation en mode hybride {#hybrid}

En mode hybride, votre installation continue de traiter toutes les requêtes et conserve les clés des fournisseurs. C’est elle qui établit la connexion à Gateway Cloud. Vous n’avez donc besoin d’aucun accès entrant.

### Connecter une installation

1. Configurez les fournisseurs, leurs clés et les routes dans votre installation. Conservez la [session de gestion locale](/fr/guide/gateway/cli#session) dans `DELINO_GATEWAY_TOKEN` et `DELINO_GATEWAY_WORKSPACE`, et le jeton du cloud dans `DELINO_GATEWAY_CLOUD_TOKEN`.
2. Enregistrez l’installation. Le nom sert à l’identifier auprès des utilisateurs.

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. Publiez la configuration actuelle comme première version. Le document est un objet JSON comportant une entrée par espace de travail. La version attendue pour la première publication est 0.

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   Si plusieurs espaces de travail sont configurés dans l’installation, placez-les tous dans le même objet. Avant de publier, assurez-vous que les noms, les URL et les réponses simulées ne contiennent ni secrets ni données de clients.

4. Transférez deux valeurs de `registration` dans le gestionnaire de secrets de l’installation : `.credentials.token` sous le nom `HYBRID_TOKEN` et `.credentials.signingKey` sous le nom `HYBRID_SIGNING_KEY`. Gateway Cloud ne les affichera plus. Exécutez ensuite `unset registration`.
5. Définissez `HYBRID` pour chaque processus de l’installation, puis redémarrez l’installation. `Validity` est exprimé en nanosecondes : cette valeur correspond à cinq minutes.

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. Vérifiez la connexion. `Serving` doit valoir `true`.

   ```bash
   delino-gateway rpc hybrid.status
   ```

   La console affiche les mêmes données dans **Accès**, sous l’onglet **Hybride**. Seul le propriétaire de l’installation peut les consulter.

### Modifier la politique

1. Consultez la version et la politique actuelles :

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. Modifiez la politique complète et publiez-la avec le numéro de version actuel :

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

L’installation vérifie la nouvelle version en quelques secondes et l’applique. Si une autre personne a publié une version entre-temps, la commande échoue avec l’erreur `failed_precondition` : consultez à nouveau la politique.

Tant que le mode hybride est actif, l’installation refuse toute modification locale des fournisseurs, des alias, des politiques et de la configuration, ainsi que toute restauration. Les clés des fournisseurs, les clés virtuelles et les rôles restent locaux et vous pouvez les modifier.

Gateway Cloud ne peut ni ajouter ni modifier un fournisseur. Les fournisseurs de la politique publiée doivent être les mêmes que ceux de l’installation. Pour modifier un fournisseur :

1. Supprimez les trois paramètres `HYBRID` de l’installation, puis redémarrez-la.
2. Modifiez le fournisseur localement.
3. Publiez la nouvelle configuration.
4. Rétablissez les paramètres, puis redémarrez à nouveau l’installation.

### Perte de connexion

Chaque synchronisation réussie prolonge la validité de la politique de cinq minutes ou de la durée indiquée par `Validity` si celle-ci est plus courte. En cas de perte de connexion, l’installation continue d’utiliser la dernière politique jusqu’à l’expiration de ce délai. Elle refuse ensuite toutes les requêtes avec le code d’état 403 et `GET /readyz` renvoie 503. Elle reprend son fonctionnement dès qu’une synchronisation réussit.

### Consulter l’état et les données d’utilisation

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

Le résultat contient le dernier état signalé, son horodatage dans `reportedUnix` et les données d’utilisation par heure, sur un maximum de 168 heures. L’état peut être ancien : vérifiez donc son horodatage. Pour obtenir des données d’utilisation plus anciennes, ajoutez après l’ID de l’installation l’heure la plus ancienne du résultat, exprimée en secondes Unix.

Si la transmission d’un rapport échoue plusieurs fois, l’installation le met en attente. Corrigez le problème, puis utilisez **Réessayer la transmission par ID** dans l’onglet **Hybride**, ou `hybrid.replay` avec l’`ID` figurant dans `HeldIDs`.

### Données reçues par Gateway Cloud {#hybrid-data}

- La configuration publiée.
- L’état : version de la politique, dernière synchronisation, expiration, état de fonctionnement, échec de synchronisation et nombre de rapports en attente.
- Les données d’utilisation de l’ensemble de l’installation pour chaque heure : requêtes, jetons d’entrée, jetons de sortie et coût.

Gateway Cloud ne reçoit ni les invites, ni les réponses, ni les clés des fournisseurs, ni les clés virtuelles, ni les données d’utilisation par clé ou par client.

### Renouveler les identifiants de connexion ou révoquer la connexion

- `delino-gateway cloud rotate "$installation" --json` remplace le jeton et la clé de signature. Les anciennes valeurs cessent immédiatement de fonctionner. Configurez donc les nouvelles valeurs sur chaque processus avant l’expiration de la politique actuelle.
- `delino-gateway cloud revoke "$installation"` met définitivement fin à l’enregistrement. L’installation peut continuer d’utiliser la dernière politique pendant cinq minutes au maximum. Pour utiliser l’installation sans Gateway Cloud, supprimez les paramètres `HYBRID` et redémarrez-la. Elle conserve la dernière politique comme configuration locale.

## Étapes suivantes

- [Sécurité et données](/fr/guide/gateway/security) compare le stockage des données dans tous les modes.
- [Référence des commandes](/fr/guide/gateway/cli) répertorie les commandes du cloud.
