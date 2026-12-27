# Démarrage rapide

Cette procédure permet de démarrer une passerelle sur votre ordinateur et d’envoyer une requête à un fournisseur simulé. Un fournisseur simulé renvoie une réponse fixe : vous n’avez pas besoin de compte chez un fournisseur et cela ne vous coûte rien.

## Avant de commencer

- [Installez](/fr/guide/gateway/installation) `delino-gateway`.
- Installez `curl` et `jq`.
- Préparez une base de données PostgreSQL vide. Pour un test, un conteneur suffit :

  ```sh
  docker run -d --name gateway-db -p 127.0.0.1:5432:5432 \
    -e POSTGRES_USER=gateway -e POSTGRES_HOST_AUTH_METHOD=trust postgres:18
  ```

  Cette base de données accepte les connexions sans mot de passe. Utilisez-la uniquement pour ce test.

Les commandes de cette page s’utilisent avec Bash.

## Démarrer la passerelle

1. Dans le premier terminal, définissez l’URL de la base de données et une nouvelle clé d’installation :

   ```bash
   export DATABASE_URL='postgres://gateway@127.0.0.1:5432/gateway?sslmode=disable'
   export MASTER_KEY="$(openssl rand -base64 32)"
   ```

   Gardez ce terminal ouvert. Si vous redémarrez la passerelle avec une autre clé, elle ne pourra pas lire la base de données.

2. Créez le compte propriétaire. Le mot de passe doit comporter entre 12 et 1024 octets.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

3. Démarrez le serveur :

   ```bash
   delino-gateway serve
   ```

   Le terminal affiche `gateway started address=127.0.0.1:8080`.

## Configurer un modèle simulé dans la console

1. Ouvrez `http://127.0.0.1:8080`. Connectez-vous avec `owner@example.org` et votre mot de passe. La page **Vue d’ensemble** s’ouvre.
2. Ouvrez **Fournisseurs**, puis sélectionnez **Ajouter un fournisseur fictif**. Saisissez le nom `demo`, puis sélectionnez **Ajouter un fournisseur fictif**.
3. Ouvrez **Alias**, puis sélectionnez **Associer un alias**. Saisissez les valeurs suivantes, puis sélectionnez **Associer un alias** :

   | Champ                            | Valeur    |
   | -------------------------------- | --------- |
   | **Nom de l’alias**               | `coding`  |
   | **Nom du fournisseur**           | `demo`    |
   | **Modèle en amont**              | `demo-v1` |
   | **Limite de contexte en jetons** | `8192`    |
   | **Ce modèle est gratuit**        | Coché     |

4. Ouvrez **Clés virtuelles**, puis sélectionnez **Émettre une clé virtuelle**. Saisissez le nom `local-demo`, puis sélectionnez **Émettre une clé virtuelle**.
5. La boîte de dialogue **Copiez votre jeton maintenant** affiche le jeton. Copiez-le, car la passerelle ne l’affichera plus.

La section suivante décrit les mêmes étapes avec l’outil en ligne de commande. Utilisez une seule des deux méthodes.

## Configurer un modèle simulé avec la CLI

1. Dans un deuxième terminal, connectez-vous. Les commandes conservent la session dans des variables d’environnement.

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. Ajoutez le fournisseur et l’alias. Chaque commande affiche l’objet enregistré.

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   ```

3. Émettez une clé virtuelle et conservez le jeton dans une variable :

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

   Si vous avez créé la clé dans la console, utilisez plutôt cette commande et collez le jeton :

   ```bash
   read -rs -p 'Virtual key: ' virtual_key
   ```

## Envoyer une requête

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

Le fournisseur simulé répond :

```json
{
  "id": "chatcmpl-mock",
  "object": "chat.completion",
  "model": "demo-v1",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Mock" },
      "finish_reason": "stop"
    }
  ]
}
```

Le modèle indiqué dans la réponse est `demo-v1`, alors que l’application a envoyé `coding`.

## Examiner la requête

Dans la console, ouvrez **Requêtes** et sélectionnez la requête. La page affiche l’alias, le modèle sélectionné, le statut et chaque tentative.

Avec la CLI, affichez la liste des requêtes :

```bash
delino-gateway rpc request.list
```

La requête apparaît également dans les métriques en tant que trafic simulé. La page **Utilisation** reste vide, car la passerelle n’enregistre ni l’utilisation ni le coût des requêtes simulées.

## Changer de modèle sans modifier l’application

Associez le même alias à un autre modèle et renvoyez la même requête :

```bash
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v2","Context":8192,"Free":true}]}' |
  delino-gateway rpc alias.set --input -
```

La réponse contient désormais `"model":"demo-v2"`.

## Nettoyage

1. Une session expire au bout de 12 heures. Pour y mettre fin plus tôt, sélectionnez **Se déconnecter** dans la console. Pour la session du deuxième terminal, utilisez `delino-gateway rpc session.list` et `session.revoke`.
2. Effacez les identifiants du terminal :

   ```bash
   unset DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE virtual_key
   ```

3. Dans le premier terminal, appuyez sur Ctrl+C pour arrêter le serveur.
4. Si vous avez utilisé la base de données de test, supprimez-la :

   ```sh
   docker rm -f gateway-db
   ```

## Étapes suivantes

- [Fournisseurs et clés](/fr/guide/gateway/providers) explique comment connecter un fournisseur réel.
- [Connecter une application](/fr/guide/gateway/applications) explique comment configurer le SDK.
- [Connecter un agent de programmation](/fr/guide/gateway/applications#coding-agents) explique comment configurer Claude Code, Codex ou OpenCode.
- [Politiques et budgets](/fr/guide/gateway/policies) explique comment définir des limites avant d’engager des dépenses.
