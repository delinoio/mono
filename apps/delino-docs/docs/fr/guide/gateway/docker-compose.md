# Docker Compose

`delino-gateway init` crée une installation complète pour un seul hôte : PostgreSQL, la passerelle et une clé d’installation aléatoire. Utilisez cette commande si vous ne disposez pas d’un serveur PostgreSQL.

## Avant de commencer

- Installez Docker avec Compose 2 ou une version ultérieure, ainsi que Bash.
- [Installez l’exécutable](/fr/guide/gateway/installation#archive) ou utilisez l’image de conteneur comme indiqué dans la section suivante. Vous avez besoin de la version 0.3.0 ou d’une version ultérieure.

## Créer l’installation {#create}

1. Générez les fichiers. La commande crée le répertoire `delino-gateway` :

   ```bash
   delino-gateway init delino-gateway
   cd delino-gateway
   ```

   Si vous ne disposez pas de l’exécutable, par exemple sous macOS, exécutez la même commande à partir de l’image de conteneur :

   ```bash
   docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
     ghcr.io/delinoio/mono/delino-gateway:v<version> init delino-gateway
   cd delino-gateway
   ```

2. Démarrez les services et attendez que la passerelle soit prête :

   ```bash
   docker compose up -d --wait
   curl --fail --silent --retry 30 --retry-delay 1 --retry-all-errors http://127.0.0.1:8080/readyz
   ```

3. Créez le compte propriétaire une seule fois. Le mot de passe doit comporter entre 12 et 1024 octets.

   ```bash
   IFS= read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker compose run --rm -T gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

4. Ouvrez `http://127.0.0.1:8080` et connectez-vous.

Un agent d’IA peut effectuer les deux premières étapes. Il ne doit pas lire le fichier `.env`, et une personne doit saisir le mot de passe.

## Fichiers {#files}

| Fichier        | Contenu                                                                                                                       |
| -------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `compose.yaml` | PostgreSQL et l’image de la passerelle dans la même version que la commande. La passerelle écoute sur `127.0.0.1`.            |
| `.env`         | La clé d’installation aléatoire et le mot de passe de la base de données. Seul votre compte utilisateur peut lire ce fichier. |
| `.gitignore`   | Exclut `.env` de Git.                                                                                                         |

**Avertissement :** Conservez une copie de `.env` dans un gestionnaire de secrets, à l’écart des sauvegardes de la base de données. Si vous perdez ce fichier, plus personne ne pourra lire les données stockées.

`init` ne remplace jamais de fichier. Si l’installation existe déjà, la commande répertorie ses fichiers. Si un seul des deux fichiers `compose.yaml` et `.env` existe, elle s’arrête et vous demande de restaurer l’autre. Elle s’arrête également si le répertoire contient un autre projet Compose ou un fichier `.gitignore` qui n’exclut pas `.env`.

## Options {#options}

| Option          | Valeur par défaut                | Description                                                                                                     |
| --------------- | -------------------------------- | --------------------------------------------------------------------------------------------------------------- |
| `--image <ref>` | Image publiée de la même version | Image de la passerelle. Cette option est obligatoire si vous avez compilé l’exécutable à partir du code source. |
| `--port <port>` | `8080`                           | Port sur `127.0.0.1`.                                                                                           |
| `--dry-run`     | Désactivée                       | Affiche les noms des fichiers, l’image et l’adresse sans rien écrire.                                           |
| `--json`        | Désactivée                       | Affiche le résultat au format JSON. Le résultat ne contient aucun secret.                                       |

## Gérer l’installation {#operate}

Exécutez ces commandes dans le répertoire qui contient `compose.yaml`.

- **Paramètres :** Ajoutez d’autres [paramètres](/fr/guide/gateway/settings), tels que `REQUEST_TTL`, à la section `environment` du service `gateway`. Après le premier démarrage, ne modifiez ni `MASTER_KEY`, ni le mot de passe de la base de données, ni l’attribut `name` du projet.
- **Sauvegarde :** Sauvegardez la base de données et conservez le fichier séparément de `.env`. Les deux fichiers sont nécessaires pour la restauration.

  ```bash
  docker compose exec -T postgres pg_dump -U delino_gateway -Fc delino_gateway > gateway.dump
  ```

- **Mise à niveau :** Consultez la section [Mise à niveau](/fr/guide/gateway/backup-upgrade#upgrade) et effectuez une sauvegarde. Modifiez ensuite le tag de l’image du service `gateway` et exécutez `docker compose up -d --wait`. Ne changez pas de version majeure de PostgreSQL.
- **Accès à distance :** Le port de la passerelle n’accepte que les connexions provenant de l’hôte. Placez un [point de terminaison TLS](/fr/guide/gateway/deployment#tls) devant la passerelle. PostgreSQL n’expose aucun port public.
- **Suppression :** `docker compose down` conserve les données. `docker compose down --volumes` supprime définitivement la base de données.

## Étapes suivantes

- Le [Démarrage rapide](/fr/guide/gateway/quickstart) vous explique comment configurer un modèle simulé et envoyer la première requête. Commencez par la section consacrée à la console ou à l’interface en ligne de commande.
- La page [Fournisseurs et clés](/fr/guide/gateway/providers) vous explique comment connecter un fournisseur réel.
- [Pools de vos propres comptes](/fr/guide/gateway/account-pools) explique comment connecter vos abonnements d’IA.
- [Exploiter avec un agent d’IA](/fr/guide/gateway/ai-agents) explique comment laisser un agent gérer l’installation.
