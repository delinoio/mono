# Images de base

Une image de base est le disque à partir duquel démarre un nouvel environnement isolé. Chaque appareil dispose au maximum d’une image de base Linux, d’une image de base macOS et d’une image de base Windows. Vous les créez vous-même et elles restent sur l’appareil. Delino ne fournit pas d’images et OwnSand ne copie pas les images de base d’un appareil à un autre.

## Images disponibles

| Image   | Appareils             | Comment l’obtenir                                                                   | Taille minimale du disque de l’environnement isolé |
| ------- | --------------------- | ----------------------------------------------------------------------------------- | -------------------------------------------------- |
| Linux   | Linux, macOS, Windows | Un script de compilation dans le dépôt du code source ou votre propre image disque  | Taille de l’image                                  |
| macOS   | macOS                 | [`ownsand-agent image build`](/fr/guide/ownsand/macos-devices#macos-base-image)     | 64 Gio par défaut                                  |
| Windows | Windows (x64)         | [`ownsand-agent image build`](/fr/guide/ownsand/windows-devices#windows-base-image) | 32 Gio par défaut                                  |

Lorsque vous créez un environnement isolé, OwnSand copie l’image en donnant au disque la taille demandée. Le système de fichiers de l’environnement isolé s’agrandit pour atteindre cette taille. Le disque d’un environnement isolé ne peut pas être plus petit que l’image.

## L’image Linux {#linux-image}

L’image Linux comprend deux fichiers :

- `vmlinux` est un noyau Linux non compressé adapté au processeur de l’appareil.
- `rootfs.ext4` est une image disque contenant un seul système de fichiers ext4, sans table de partitions. Son fichier `/sbin/init` est l’utilitaire invité d’OwnSand.

L’agent lit ces fichiers dans les répertoires suivants. Les variables `OWNSAND_AGENT_LINUX_KERNEL` et `OWNSAND_AGENT_LINUX_ROOTFS` permettent de définir d’autres chemins.

| Appareil | Répertoire                                                 |
| -------- | ---------------------------------------------------------- |
| Linux    | `/var/lib/ownsand-agent/images/linux/`                     |
| macOS    | `/Library/Application Support/ownsand-agent/images/linux/` |
| Windows  | `C:\ProgramData\ownsand-agent\images\linux\`               |

### Créer l’image minimale

Le script `build-image.sh` crée les deux fichiers à l’aide de Docker. Il fonctionne sous Linux, sous macOS et dans WSL.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh <amd64|arm64> <output-directory> [size-in-MiB]
```

- La taille du système de fichiers racine est de 256 Mio par défaut. Le troisième argument permet de la modifier.
- Utilisez l’architecture de l’appareil. La compilation pour l’autre architecture est possible, mais Docker doit alors recourir à l’émulation, ce qui ralentit la compilation.
- Le code source du noyau reste dans `~/.cache/ownsand-kernel`. Il est réutilisé lors des compilations suivantes. `OWNSAND_KERNEL_CACHE` permet de choisir un autre répertoire.

L’image minimale contient uniquement BusyBox. Elle ne contient ni Bash, ni gestionnaire de paquets, ni bibliothèques partagées, ni certificats TLS. Les programmes qui nécessitent des bibliothèques partagées ne peuvent pas y démarrer. Pour la plupart des tâches, utilisez une [image Linux plus complète](/fr/guide/ownsand/larger-linux-image).

### Caractéristiques des environnements isolés Linux

Les caractéristiques suivantes s’appliquent aussi bien à l’image minimale qu’aux images plus complètes :

- Les commandes s’exécutent en tant que `root`. L’utilitaire invité fait office de processus d’initialisation. Par conséquent, `systemd` et ses services ne s’exécutent pas. Lancez les services dont vous avez besoin à l’aide de votre propre commande.
- Le nom d’hôte est `sandbox`.
- Les répertoires `/tmp`, `/run` et `/dev/shm` résident en mémoire. Les fichiers qu’ils contiennent utilisent la mémoire de l’environnement isolé et ne figurent pas dans les instantanés du disque.
- La version du noyau est la 6.18. Les images ne contiennent aucun module de noyau chargeable. Docker et les autres moteurs de conteneurs ne fonctionnent donc pas dans un environnement isolé.

## Remplacer une image {#replace-an-image}

Une nouvelle image ne s’applique qu’aux nouveaux environnements isolés. Les environnements isolés, les instantanés et les modèles existants conservent leurs propres disques.

Pour remplacer l’image Linux sur un appareil Linux, copiez le nouveau fichier dans le même répertoire que l’ancien, puis renommez-le. Ainsi, un environnement isolé qui démarre au même moment ne risque pas de lire un fichier incomplet.

```sh
cd /
sudo install -m 0600 "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

Pour remplacer une image macOS ou Windows, exécutez à nouveau `ownsand-agent image build`. L’agent conserve l’ancienne image jusqu’à ce que la nouvelle ait démarré une première fois et soit complète. Si la création échoue, l’ancienne image reste en service.

Lorsque vous ajoutez la première image d’un type donné, l’agent signale sa présence à OwnSand sans qu’un redémarrage soit nécessaire. Tant qu’OwnSand n’a pas reçu cette information, toute tentative de création échoue avec le message `the device has not built the base image`.

## Utiliser la même image sur plusieurs appareils

OwnSand sélectionne un appareil disposant de l’image de base demandée, mais ne compare pas le contenu des images. Si les appareils disposent d’images Linux différentes, un environnement isolé peut démarrer avec l’une ou l’autre.

- Copiez les mêmes fichiers `vmlinux` et `rootfs.ext4` sur tous les appareils de même architecture.
- Vous pouvez aussi créer un [modèle](/fr/guide/ownsand/snapshots-and-templates) à partir d’un environnement isolé que vous avez préparé, puis exporter son instantané. Les autres appareils dotés du même système d’exploitation et de la même architecture le téléchargent alors lorsqu’ils en ont besoin.

## Étapes suivantes

- [Images Linux plus complètes](/fr/guide/ownsand/larger-linux-image) : créez une image à partir d’une distribution Linux.
- [Instantanés et modèles](/fr/guide/ownsand/snapshots-and-templates) : installez des outils dans un environnement isolé et conservez le résultat.
