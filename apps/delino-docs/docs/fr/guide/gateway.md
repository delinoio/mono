# Delino Gateway

Delino Gateway est une passerelle d’IA auto-hébergée. Vos applications appellent un point de terminaison unique avec une clé d’espace de travail et un alias de modèle. Vous pouvez changer le modèle, le fournisseur ou les identifiants associés à un alias sans modifier vos applications.

**Delino Gateway est une préversion de développement.** Commencez avec un fournisseur simulé et lisez le [guide de l’opérateur](https://github.com/delinoio/mono/blob/main/oss/gateway/OPERATIONS.md) avant d’activer un fournisseur payant.

## Installer la passerelle

1. Ouvrez les [versions de Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true).
2. Téléchargez `delino-gateway-v<version>-linux-<arch>.tar.gz` pour `amd64` ou `arm64`.
3. Comparez le fichier avec l’entrée correspondante de `SHA256SUMS`.
4. Extrayez l’archive et placez `delino-gateway` dans votre `PATH`.

L’exécutable comprend le serveur, l’outil en ligne de commande et la console web.

## Démarrer la passerelle

Vous avez besoin d’une base de données PostgreSQL dédiée et d’un rôle de base de données autorisé à créer des tables.

1. Définissez `DATABASE_URL` avec l’URL de connexion de la base de données.
2. Créez une clé d’installation avec `openssl rand -base64 32` et définissez-la comme `MASTER_KEY`. Conservez la clé dans un gestionnaire de secrets. Si vous la perdez, vous ne pourrez plus lire les données stockées.
3. Créez le propriétaire et démarrez le serveur. Le mot de passe doit comporter de 12 à 1024 octets.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   delino-gateway serve
   ```

4. Ouvrez `http://127.0.0.1:8080` et connectez-vous à la console web.

Avant d’autoriser l’accès à distance, placez un point de terminaison TLS devant la passerelle.

## Envoyer une requête de test

Cet exemple utilise un fournisseur simulé : il ne nécessite aucun compte chez un fournisseur et n’entraîne aucun coût. Il nécessite `curl` et `jq`.

1. Dans un second terminal, connectez-vous et conservez la session dans des variables d’environnement :

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. Ajoutez le fournisseur simulé, l’alias `coding` et une clé d’espace de travail :

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

3. Appelez l’alias via le point de terminaison compatible avec OpenAI :

   ```bash
   curl http://127.0.0.1:8080/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

La console affiche la requête, le modèle sélectionné et les tentatives auprès du fournisseur.

## Connecter un fournisseur

La passerelle accepte les formats de requête natifs d’OpenAI, d’Anthropic et de Gemini. Pour utiliser un fournisseur réel, enregistrez son point de terminaison et son identifiant, définissez les limites de dépenses, puis remplacez la route simulée de l’alias. La [configuration des fournisseurs](https://github.com/delinoio/mono/blob/main/oss/gateway/README.md#connect-an-authorized-provider) donne les commandes. Un appel à un fournisseur réel peut entraîner des frais de la part de ce fournisseur.

## Utiliser Gateway Cloud

Delino Gateway Cloud est une préversion hébergée qui propose deux modes :

- **Inférence hébergée :** Delino exécute la passerelle, et vous fournissez vos propres identifiants de fournisseur.
- **Hybride :** Votre installation exécute les requêtes, et vous gérez sa politique depuis Gateway Cloud.

Vous payez directement le fournisseur de modèles. Gateway Cloud n’ajoute aucun frais pendant la préversion. Consultez le [guide de Gateway Cloud](https://github.com/delinoio/mono/blob/main/oss/gateway/CLOUD.md) pour la configuration.
