# Installation

Installez un seul exécutable qui contient le serveur, la console web et l’outil en ligne de commande. Vous pouvez utiliser une archive Linux, une image de conteneur ou le code source.

Si vous disposez de Docker, mais pas d’un serveur PostgreSQL, utilisez plutôt [Docker Compose](/fr/guide/gateway/docker-compose). Il crée la base de données et la clé d’installation pour vous.

## Avant de commencer

Vous avez besoin des éléments suivants :

- Un hôte Linux équipé d’un processeur `amd64` ou `arm64`, ou un système capable d’exécuter des conteneurs Linux.
- Une base de données PostgreSQL réservée à la passerelle et un rôle de base de données autorisé à y créer des tables.
- `openssl` pour créer la clé d’installation.

Vous n’avez pas besoin de compte Delino.

## Installation à partir de l’archive Linux {#archive}

1. Ouvrez la page des [versions de Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) et sélectionnez une version.
2. Téléchargez `delino-gateway-v<version>-linux-<arch>.tar.gz` pour `amd64` ou `arm64`, ainsi que le fichier `SHA256SUMS` de la même version.
3. Vérifiez le téléchargement :

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

4. Extrayez l’archive et installez l’exécutable :

   ```sh
   tar -xzf delino-gateway-v<version>-linux-<arch>.tar.gz
   sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
   ```

5. Vérifiez l’installation. La commande affiche la version, par exemple `Version: v0.2.1`.

   ```sh
   delino-gateway version
   ```

L’archive contient également les fichiers `LICENSE`, `NOTICE` et `THIRD_PARTY_NOTICES`. Conservez-les si vous distribuez l’exécutable à d’autres personnes.

## Utilisation de l’image de conteneur

L’image contient le même exécutable. Docker sélectionne l’architecture.

```sh
docker pull ghcr.io/delinoio/mono/delino-gateway:v<version>
docker run --rm ghcr.io/delinoio/mono/delino-gateway:v<version> version
```

- Le point d’entrée est `delino-gateway` et la commande par défaut est `serve`.
- Le conteneur écoute sur le port 8080 de toutes les interfaces, car l’image définit `ADDR` sur `:8080`.
- Le processus s’exécute sous l’identifiant utilisateur 65532. Il n’a besoin d’aucun volume accessible en écriture.

Indiquez toujours une version. Pour en changer, suivez la [procédure de mise à niveau](/fr/guide/gateway/backup-upgrade#upgrade).

## Compilation à partir du code source {#build}

Utilisez cette procédure pour un système pour lequel aucune version n’est publiée, comme macOS. Vous avez besoin de Git, de Go 1.26.1 ou version ultérieure, de Node.js 24 et de pnpm 10.26.2.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
pnpm install --frozen-lockfile
pnpm exec turbo run build --filter=@apps/delino-gateway
go install -tags=gateway_console ./oss/gateway/cmd/delino-gateway
```

Ajoutez le répertoire des exécutables Go à votre `PATH`. La commande `go env GOPATH` affiche son répertoire parent ; les exécutables se trouvent dans `bin`.

Sans `-tags=gateway_console`, l’exécutable contient uniquement l’API et l’outil en ligne de commande. Sa page web renvoie le code d’état 503 et le texte `This Gateway build includes the API and CLI only.` Un exécutable compilé à partir du code source indique la version `dev`.

## Création de la clé d’installation {#master-key}

La passerelle chiffre son état enregistré à l’aide d’une seule clé, la clé d’installation. Créez-la une seule fois pour chaque installation :

```sh
openssl rand -base64 32
```

Enregistrez la valeur dans un gestionnaire de secrets et transmettez-la à chaque processus de la passerelle au moyen de la variable `MASTER_KEY`.

**Avertissement :** Si vous perdez la clé d’installation, personne ne pourra lire l’état enregistré. La passerelle ne peut pas remplacer la clé d’une installation existante.

## Création du compte propriétaire {#bootstrap}

1. Fournissez l’URL de la base de données et la clé d’installation sous forme de variables d’environnement depuis votre gestionnaire de secrets. Pour les saisir manuellement dans Bash :

   ```bash
   read -rs -p 'Database URL: ' DATABASE_URL
   read -rs -p 'Installation key: ' MASTER_KEY
   export DATABASE_URL MASTER_KEY
   ```

   L’URL de la base de données est au format `postgres://<user>:<password>@<host>:5432/<database>?sslmode=verify-full`. Pour une base de données sur le même hôte sans TLS, utilisez `sslmode=disable`.

2. Créez le compte propriétaire. Le mot de passe doit comporter entre 12 et 1024 octets.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

   Si vous utilisez l’image de conteneur, transmettez le mot de passe à cette même image à l’aide d’un tube :

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker run --rm -i -e DATABASE_URL -e MASTER_KEY \
       ghcr.io/delinoio/mono/delino-gateway:v<version> bootstrap owner@example.org --json >/dev/null
   unset password
   ```

La commande crée les tables, le compte propriétaire, ainsi qu’une organisation, une équipe et un espace de travail portant tous le nom `Default`. Elle affiche également une session personnelle qui sert d’identifiant d’authentification. Les exemples ignorent cette sortie.

Vous ne pouvez exécuter `bootstrap` qu’une seule fois par base de données. À la deuxième exécution, la commande échoue avec le message `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login`.

## Démarrage du serveur

```sh
delino-gateway serve
```

Avec l’image de conteneur :

```sh
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL -e MASTER_KEY \
  ghcr.io/delinoio/mono/delino-gateway:v<version>
```

Le serveur écrit `gateway started` sur la sortie d’erreur standard. Ouvrez ensuite `http://127.0.0.1:8080`. La page **Connexion à Delino Gateway** s’ouvre.

Depuis un conteneur, `localhost` désigne le conteneur lui-même. Utilisez une adresse de base de données accessible depuis le conteneur.

Par défaut, le serveur accepte uniquement les connexions provenant du même hôte. Avant d’autoriser les connexions provenant d’autres hôtes, consultez la section [Déploiement](/fr/guide/gateway/deployment).

## Étapes suivantes

- Le [guide de démarrage rapide](/fr/guide/gateway/quickstart) vous explique comment envoyer votre première requête.
- La [référence des paramètres](/fr/guide/gateway/settings) répertorie toutes les variables d’environnement.
