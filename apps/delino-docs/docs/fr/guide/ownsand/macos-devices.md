# Appareils macOS

Un Mac exécute des bacs à sable Linux et macOS à l’aide du framework Virtualization d’Apple.

## Prérequis

| Élément       | Prérequis                                                                                           |
| ------------- | --------------------------------------------------------------------------------------------------- |
| Mac           | Puce Apple. Il n’existe pas d’agent pour les Mac Intel                                              |
| Système hôte  | macOS 15 ou version ultérieure                                                                      |
| Autorisations | Un compte administrateur. Le service s’exécute en tant que root                                     |
| Disque        | De l’espace pour les images de base et les disques de tous les bacs à sable                         |
| Réseau        | Connexions sortantes vers les hôtes du [tableau du pare-feu](/fr/guide/ownsand/networking#firewall) |

Vous n’avez pas besoin de Firecracker ni d’un autre hyperviseur.

## Installer l’agent

1. Suivez l’[étape 1](/fr/guide/ownsand/quickstart#create-an-organization) et l’[étape 2](/fr/guide/ownsand/quickstart#link-billing) du guide de démarrage rapide pour sélectionner votre organisation et associer un compte de facturation.
2. Téléchargez `ownsand-agent-darwin-arm64` et `SHA256SUMS` depuis la [dernière version de l’agent pour appareils](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Vérifiez le fichier et installez-le :

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   La première commande affiche `ownsand-agent-darwin-arm64: OK`. Le fichier porte une signature Developer ID et a été notarié. Ne le signez pas à nouveau : la signature contient l’autorisation de démarrer des machines virtuelles.

4. Dans la console, ouvrez **Jetons d’inscription** et sélectionnez **Créer un jeton**. Lancez ensuite l’inscription du Mac, collez le jeton et appuyez sur Entrée :

   ```sh
   sudo ownsand-agent enroll
   ```

5. Installez au moins une des images de base décrites dans les sections suivantes.
6. Installez et démarrez le service :

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. Vérifiez l’état de l’appareil avec `sudo ownsand-agent status`. L’état de la connexion est `connected`.
8. Dans la console, ouvrez **Appareils**, sélectionnez le Mac et définissez ses limites.

## Ajouter l’image de base Linux

Pour utiliser l’[image fournie par Delino](/fr/guide/ownsand/base-images#download-the-linux-image), exécutez `sudo ownsand-agent image install` et ignorez les deux étapes ci-dessous. Pour créer plutôt une image minimale :

1. Sur ce Mac ou sur un autre ordinateur, créez une image `arm64`. Cette opération nécessite Git, Go 1.26 ou version ultérieure et Docker.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. Copiez l’image dans le répertoire d’état :

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

Pour utiliser une distribution Linux complète, créez une [image Linux plus volumineuse](/fr/guide/ownsand/larger-linux-image).

## Ajouter l’image de base macOS {#macos-base-image}

L’agent installe macOS dans une nouvelle image disque. Il télécharge auprès d’Apple la dernière version de macOS prise en charge par ce Mac, sauf si vous fournissez une image de restauration. Il incombe à votre organisation de respecter les conditions de licence de macOS.

1. Compilez l’utilitaire invité à partir du code source correspondant à la version de votre agent. L’agent l’installe dans l’image. Cette étape nécessite Git et Go 1.26 ou version ultérieure.

   ```sh
   git clone --depth 1 --branch "ownsand-agent@$(ownsand-agent version)" https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   go build -o ../ownsand-guest ./cmds/ownsand-guest
   cd ..
   ```

2. Créez l’image :

   ```sh
   sudo ownsand-agent image build --guest-binary ./ownsand-guest
   ```

La commande affiche la progression de la création de l’image sous forme de lignes JSON. À la fin, elle affiche `Built the macOS base image`. L’agent en cours d’exécution signale la nouvelle image à OwnSand. Vous n’avez pas besoin de le redémarrer.

| Option           | Valeur par défaut                                                     | Description                                                 |
| ---------------- | --------------------------------------------------------------------- | ----------------------------------------------------------- |
| `--os`           | `macos` sur un Mac                                                    | Système d’exploitation invité                               |
| `--ipsw`         | Téléchargement de la dernière version prise en charge auprès d’Apple  | Fichier image de restauration                               |
| `--guest-binary` | `ownsand-guest` dans le même répertoire que l’agent, puis dans `PATH` | Utilitaire invité pour macOS `arm64`                        |
| `--disk-gib`     | `64`                                                                  | Taille du disque de l’image                                 |
| `--cpus`         | `4`                                                                   | vCPU de la machine virtuelle utilisée pour créer l’image    |
| `--memory-mib`   | `8192`, sans dépasser la moitié de la mémoire de l’hôte               | Mémoire de la machine virtuelle utilisée pour créer l’image |

Le disque d’un bac à sable macOS ne peut pas être plus petit que celui de l’image. Avec la valeur par défaut, créez des bacs à sable macOS disposant d’au moins 64 Gio d’espace disque. L’image de restauration peut également exiger un nombre minimal de vCPU et une quantité minimale de mémoire.

Un bac à sable macOS exécute les commandes en tant que root et ne dispose d’aucun compte utilisateur permettant d’ouvrir une session. La création de l’image désactive la mise en veille, l’indexation Spotlight et la recherche automatique de mises à jour de macOS. Vous ne pouvez pas mettre à jour macOS dans le système invité. Pour obtenir une nouvelle version, recréez l’image.

## Service {#service}

| Tâche                       | Commande                                                                               |
| --------------------------- | -------------------------------------------------------------------------------------- |
| Démarrer                    | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist` |
| Arrêter                     | `sudo launchctl bootout system/io.delino.ownsand-agent`                                |
| Redémarrer                  | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                           |
| Consulter le journal        | `sudo tail -f /Library/Logs/ownsand-agent.log`                                         |
| Consulter l’état de l’agent | `sudo ownsand-agent status`                                                            |

Le service démarre au démarrage du Mac, avant l’ouverture d’une session utilisateur. Configurez le Mac pour qu’il ne se mette pas en veille. Un Mac en veille est hors ligne.

**Avertissement :** L’arrêt ou le redémarrage du service met fin à tous les bacs à sable du Mac. Avant toute intervention planifiée, [videz l’appareil](/fr/guide/ownsand/manage-devices#drain).

## Limites

- Un même Mac ne peut héberger que deux bacs à sable macOS à la fois. Les bacs à sable en pause sont comptabilisés, mais pas les bacs à sable Linux.
- L’agent connecte les bacs à sable au réseau avec son propre programme réseau. Il ne crée ni interface ni règle de pare-feu sur le Mac.
- Un instantané macOS ne peut s’exécuter que sur un Mac qui prend en charge le modèle matériel de l’instantané.

## Étapes suivantes

- [Gérer les appareils](/fr/guide/ownsand/manage-devices) : limites, mises à jour et retrait.
- [Instantanés et modèles](/fr/guide/ownsand/snapshots-and-templates) : conserver un disque macOS préparé.
