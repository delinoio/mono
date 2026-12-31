# Images Linux plus volumineuses

La petite image Linux de base ne contient ni gestionnaire de paquets ni bibliothèques partagées. Cette page vous explique comment créer un système de fichiers racine à partir d’une distribution Linux, avec les paquets de votre choix, et l’installer sur un appareil. [SandRun](/fr/guide/sandrun) a besoin d’une image de ce type.

Vous créez uniquement le fichier `rootfs.ext4`. Le noyau reste le fichier `vmlinux` déjà présent sur l’appareil.

## Éléments requis pour l’image

- Un seul système de fichiers ext4 dans un fichier, sans table de partitions.
- L’utilitaire invité d’OwnSand sous le nom `/sbin/init`. OwnSand l’utilise pour exécuter des commandes et copier des fichiers. Il s’agit d’un exécutable Linux statique, qui fonctionne donc avec toutes les distributions.
- La même architecture que l’appareil : `amd64` ou `arm64`.
- Un fichier ordinaire `/etc/resolv.conf`, et non un lien symbolique. L’utilitaire invité y inscrit le serveur de noms à chaque démarrage.
- Une entrée pour `localhost` dans `/etc/hosts`.

L’exemple de cette page remplit toutes ces conditions et ne nécessite pas de droits root sur votre ordinateur.

## Avant de commencer

Vous avez besoin de Git, de Docker et de Go 1.26.1 ou version ultérieure. Si l’appareil ne dispose pas encore d’une image Linux, commencez par [en télécharger ou en créer une](/fr/guide/ownsand/base-images#linux-image). Vous aurez besoin de son fichier `vmlinux`.

Les commandes utilisent `amd64`. Pour un appareil `arm64`, remplacez `amd64` par `arm64` dans chaque commande.

## 1. Compiler l’utilitaire invité {#build-the-guest-helper}

Utilisez le code source de la version de l’agent qui s’exécute sur l’appareil. La commande `ownsand-agent version` affiche cette version.

```sh
git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
mkdir ownsand-rootfs
cd ownsand-source
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ../ownsand-rootfs/ownsand-guest ./cmds/ownsand-guest
cp cmds/ownsand-guest/LICENSE ../ownsand-rootfs/LICENSE
cd ../ownsand-rootfs
```

`CGO_ENABLED=0` permet de produire un exécutable statique. L’utilitaire invité est distribué sous la licence Functional Source License, et son fichier de licence doit rester dans l’image.

## 2. Écrire le Dockerfile {#write-the-dockerfile}

Enregistrez ce fichier sous le nom `Dockerfile` dans le répertoire `ownsand-rootfs`. Adaptez la liste des paquets à vos besoins.

```dockerfile
FROM debian:trixie AS rootfs
RUN apt-get update \
  && apt-get install -y --no-install-recommends \
    bash build-essential ca-certificates curl git jq openssh-client \
    python3 tar unzip wget xz-utils zstd \
  && rm -rf /var/lib/apt/lists/*
COPY ownsand-guest /usr/sbin/ownsand-guest
COPY LICENSE /usr/share/licenses/ownsand-guest/LICENSE
RUN ln -sf ownsand-guest /usr/sbin/init && mkdir -p /var/lib/ownsand-guest

FROM debian:trixie AS image
ARG IMAGE_SIZE=4G
RUN apt-get update && apt-get install -y --no-install-recommends e2fsprogs
COPY --from=rootfs / /rootfs
RUN printf '127.0.0.1 localhost sandbox\n::1 localhost\n' > /rootfs/etc/hosts \
  && rm -f /rootfs/etc/resolv.conf && : > /rootfs/etc/resolv.conf \
  && truncate -s "$IMAGE_SIZE" /rootfs.ext4 \
  && mkfs.ext4 -q -F -L ownsand-root -d /rootfs /rootfs.ext4

FROM scratch
COPY --from=image /rootfs.ext4 /
```

La première étape définit le contenu de l’image. La deuxième le place dans un système de fichiers ext4. La dernière ne contient que le résultat.

Pour utiliser une autre distribution, modifiez la première étape. Sous Debian, Ubuntu et Fedora, `/sbin` est un lien vers `/usr/sbin`, donc `/usr/sbin/init` est également accessible sous le nom `/sbin/init`. Dans une distribution où `/sbin` est un répertoire distinct, créez plutôt le lien `/sbin/init`.

## 3. Créer l’image {#build-the-image}

```sh
docker build --platform linux/amd64 --output type=local,dest=out .
```

Le fichier obtenu est `out/rootfs.ext4`. Si `mkfs.ext4` affiche le message `Could not allocate block`, l’espace disponible est insuffisant pour le contenu. Définissez une taille plus grande :

```sh
docker build --platform linux/amd64 --build-arg IMAGE_SIZE=8G --output type=local,dest=out .
```

`IMAGE_SIZE` correspond également à la taille minimale du disque d’un bac à sable créé à partir de cette image. Choisissez donc une petite valeur. Le système de fichiers de chaque bac à sable s’étend jusqu’à atteindre la taille de disque demandée.

## 4. Installer l’image sur l’appareil {#install-the-image}

Copiez `out/rootfs.ext4` sur l’appareil, puis installez-le. Les chemins pour macOS et Windows sont indiqués dans [Images de base](/fr/guide/ownsand/base-images#linux-image).

Sur un appareil Linux :

```sh
sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
sudo install -m 0600 rootfs.ext4 /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

Vous n’avez pas besoin de redémarrer l’agent. Les nouveaux bacs à sable utilisent la nouvelle image.

## 5. Tester l’image {#test-the-image}

Créez un bac à sable dont le disque est au moins aussi grand que l’image. La valeur de `--disk` est exprimée en Gio.

```sh
delino ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 2h
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'head -2 /etc/os-release; df -h /; git --version'
```

La sortie indique le nom de la distribution, un système de fichiers racine d’environ 10 Gio et la version de Git. Pour vérifier le fonctionnement du réseau et du gestionnaire de paquets :

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y --no-install-recommends file'
```

Si le bac à sable se retrouve dans l’état `failed`, consultez la page [Dépannage](/fr/guide/ownsand/troubleshooting#create-failed).

## Différences par rapport à un système installé

- `systemd` ne s’exécute pas. Les commandes telles que `systemctl` échouent et les paquets ne démarrent pas leurs services. Démarrez chaque service avec sa propre commande.
- `HOME` vaut `/root`. Un assistant invité de la version 0.4.3 de l’agent ou d’une version antérieure lui donne la valeur `/`. Avec un tel assistant, utilisez `--env HOME=/root` si un programme a besoin du répertoire personnel de root.
- Les commandes s’exécutent en tant que `root`. Pour exécuter un programme sous un autre compte utilisateur, créez ce compte dans le Dockerfile et utilisez une commande telle que `runuser`.
- Le noyau reste le même qu’auparavant et ne comporte aucun module. Docker, les systèmes de fichiers FUSE et les logiciels VPN qui nécessitent un module du noyau ne fonctionnent pas.
- `/tmp` réside en mémoire et peut occuper au maximum la moitié de la mémoire du bac à sable. Pour les fichiers temporaires volumineux, faites pointer `TMPDIR` vers un répertoire sur le disque, tel que `/var/tmp`.

## Ajouter des outils ultérieurement

Il existe deux façons d’ajouter des outils :

- **Modifiez le Dockerfile** et installez la nouvelle image. Utilisez cette méthode pour les outils dont tous les bacs à sable ont besoin. Vous pouvez répéter la procédure de création de l’image.
- **Créez un modèle.** Créez un bac à sable, installez les outils avec `delino ownsand sandbox exec`, prenez un instantané et créez un [modèle](/fr/guide/ownsand/snapshots-and-templates). Vous n’avez pas besoin d’accéder à l’appareil pour cela.

## Étapes suivantes

- [Instantanés et modèles](/fr/guide/ownsand/snapshots-and-templates) : démarrez des bacs à sable avec vos outils déjà installés.
- [SandRun](/fr/guide/sandrun) : utilisez l’image ou un modèle pour les tâches GitHub Actions et les sessions de développement.
