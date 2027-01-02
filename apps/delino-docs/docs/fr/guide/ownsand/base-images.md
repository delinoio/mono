# Images de base

Une image de base est le disque à partir duquel démarre un nouveau bac à sable. Chaque appareil dispose au maximum d’une image de base Linux, d’une image de base macOS et d’une image de base Windows. Delino fournit une image Linux signée que `ownsand-agent image install` télécharge. Vous créez vous-même les images macOS et Windows. Les images restent sur l’appareil et OwnSand ne copie pas les images de base d’un appareil à un autre.

## Images disponibles

| Image   | Appareils             | Source                                                                                                            | Taille minimale du disque du bac à sable |
| ------- | --------------------- | ----------------------------------------------------------------------------------------------------------------- | ---------------------------------------- |
| Linux   | Linux, macOS, Windows | `ownsand-agent image install`, un script de compilation dans le dépôt du code source ou votre propre image disque | Taille de l’image                        |
| macOS   | macOS                 | [`ownsand-agent image build`](/fr/guide/ownsand/macos-devices#macos-base-image)                                   | 64 Gio par défaut                        |
| Windows | Windows (x64)         | [`ownsand-agent image build`](/fr/guide/ownsand/windows-devices#windows-base-image)                               | 32 Gio par défaut                        |

Lorsque vous créez un bac à sable, OwnSand copie l’image sur un disque de la taille demandée. Le système de fichiers du bac à sable s’agrandit pour atteindre cette taille. Le disque d’un bac à sable ne peut pas être plus petit que l’image.

## L’image Linux {#linux-image}

L’image Linux comprend deux fichiers :

- `vmlinux` est un noyau Linux non compressé adapté au processeur de l’appareil.
- `rootfs.ext4` est une image disque contenant un seul système de fichiers ext4, sans table de partitions. Son `/sbin/init` est l’utilitaire invité d’OwnSand.

L’agent lit ces fichiers dans les répertoires suivants. Pour utiliser d’autres chemins, définissez les variables `OWNSAND_AGENT_LINUX_KERNEL` et `OWNSAND_AGENT_LINUX_ROOTFS`.

| Appareil | Répertoire                                                 |
| -------- | ---------------------------------------------------------- |
| Linux    | `/var/lib/ownsand-agent/images/linux/`                     |
| macOS    | `/Library/Application Support/ownsand-agent/images/linux/` |
| Windows  | `C:\ProgramData\ownsand-agent\images\linux\`               |

### Télécharger l’image {#download-the-linux-image}

Sur l’appareil, exécutez cette commande. Sous Windows, exécutez `.\ownsand-agent.exe image install` dans PowerShell en tant qu’administrateur.

```sh
sudo ownsand-agent image install
```

L’agent télécharge l’image adaptée au processeur de l’appareil, la vérifie, puis affiche `Linux base image ready`. Si l’appareil possède déjà une image Linux, `ownsand-agent image install` la conserve et ne la met pas à niveau sur place. Pour actualiser une ancienne image (par exemple, pour obtenir la prise en charge du gel du système de fichiers invité pour les instantanés de disque seul sous Firecracker), remplacez ou supprimez d’abord les anciens fichiers.

Cette image est un système Debian avec Bash, `apt-get`, Git, `curl` et des certificats TLS. Un bac à sable créé à partir d’elle a besoin d’au moins 1 Gio de disque.

### Créer l’image minimale

Le script `build-image.sh` crée les deux fichiers à l’aide de Docker. Il fonctionne sous Linux, sous macOS et dans WSL.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh <amd64|arm64> <output-directory> [size-in-MiB]
```

- La taille du système de fichiers racine est de 256 Mio par défaut. Le troisième argument permet de la modifier.
- Utilisez l’architecture de l’appareil. Vous pouvez aussi compiler pour l’autre architecture, mais Docker a alors besoin de l’émulation et la compilation est plus lente.
- Le code source du noyau reste dans `~/.cache/ownsand-kernel`. Il est réutilisé lors des compilations suivantes. Pour utiliser un autre répertoire, définissez `OWNSAND_KERNEL_CACHE`.

L’image minimale contient uniquement BusyBox. Elle ne contient ni Bash, ni gestionnaire de paquets, ni bibliothèques partagées, ni certificats TLS. Les programmes qui nécessitent des bibliothèques partagées ne peuvent pas y démarrer. Pour la plupart des tâches, utilisez une [image Linux plus volumineuse](/fr/guide/ownsand/larger-linux-image).

### Caractéristiques des bacs à sable Linux

Les points suivants s’appliquent à toutes les images Linux :

- Les commandes s’exécutent en tant que `root`. L’utilitaire invité est le processus init, donc `systemd` et ses services ne s’exécutent pas. Lancez vous-même les services dont vous avez besoin avec une commande.
- Le nom d’hôte est `sandbox`.
- Les répertoires `/tmp`, `/run` et `/dev/shm` résident en mémoire. Les fichiers qu’ils contiennent utilisent la mémoire du bac à sable et ne figurent pas dans les instantanés du disque.
- La version du noyau est la 6.18. Les images ne contiennent aucun module de noyau chargeable. Docker et les autres moteurs de conteneurs ne fonctionnent donc pas dans un bac à sable.

## Remplacer une image {#replace-an-image}

Une nouvelle image ne s’applique qu’aux nouveaux bacs à sable. Les bacs à sable, les instantanés et les modèles existants conservent leurs propres disques.

Pour remplacer l’image Linux sur un appareil Linux, copiez le nouveau fichier dans le même répertoire que l’ancien, puis renommez-le. Ainsi, un bac à sable qui démarre au même moment ne risque pas de lire un fichier incomplet.

```sh
sudo install -m 0600 "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

Pour remplacer une image macOS ou Windows, exécutez à nouveau `ownsand-agent image build`. L’agent conserve l’ancienne image jusqu’à ce que la nouvelle ait démarré une première fois et soit complète. Si la création échoue, l’ancienne image reste en service.

Lorsque vous ajoutez la première image d’un type donné, l’agent signale sa présence à OwnSand sans qu’un redémarrage soit nécessaire. Tant qu’OwnSand n’a pas reçu cette information, toute tentative de création échoue avec le message `the device has not built the base image`.

## Utiliser la même image sur plusieurs appareils

OwnSand sélectionne un appareil disposant de l’image de base demandée, mais ne compare pas le contenu des images. Si les appareils disposent d’images Linux différentes, un bac à sable peut démarrer avec l’une ou l’autre.

- Copiez les mêmes fichiers `vmlinux` et `rootfs.ext4` sur tous les appareils de même architecture.
- Vous pouvez aussi créer un [modèle](/fr/guide/ownsand/snapshots-and-templates) à partir d’un bac à sable que vous avez préparé, puis exporter son instantané. Les autres appareils dotés du même système d’exploitation et de la même architecture le téléchargent alors lorsqu’ils en ont besoin.

## Étapes suivantes

- [Images Linux plus volumineuses](/fr/guide/ownsand/larger-linux-image) : créez une image à partir d’une distribution Linux.
- [Instantanés et modèles](/fr/guide/ownsand/snapshots-and-templates) : installez des outils dans un bac à sable et conservez le résultat.
