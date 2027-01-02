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

Vous n’avez besoin ni de Firecracker ni d’un autre hyperviseur.

## Installer l’agent

Vous pouvez installer le paquet macOS signé (`ownsand-agent-darwin-arm64.pkg`) ou le binaire autonome (`ownsand-agent-darwin-arm64`) depuis la page de la dernière [version de l’agent pour appareils](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).

### Installer avec le paquet macOS

1. Suivez [l’étape 1](/fr/guide/ownsand/quickstart#create-an-organization) et [l’étape 2](/fr/guide/ownsand/quickstart#link-billing) du guide de démarrage rapide pour sélectionner votre organisation et associer un compte de facturation.
2. Téléchargez `ownsand-agent-darwin-arm64.pkg` et ouvrez-le sur le volume de démarrage en étant connecté à un compte administrateur. Le programme d’installation place l’agent dans `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` et configure le service `launchd` (`/Library/LaunchDaemons/io.delino.ownsand-agent.plist`). Il n’ajoute pas `ownsand-agent` au `PATH` et n’inscrit pas le Mac ; l’inscription, les bacs à sable, les images et les instantanés existants restent en place lorsque vous réinstallez ou réparez avec la même version ou une version plus récente.
3. Inscrivez le Mac avec `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent enroll`.
4. Installez au moins une image de base à l’aide des sections suivantes. Comme le paquet n’ajoute pas `ownsand-agent` au `PATH`, utilisez `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` à la place de `ownsand-agent` pour les commandes `image install`, `version`, `image build` et `status` ci-dessous.
5. Vérifiez l’état de l’appareil avec `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status`, puis ouvrez **Appareils** dans la console, sélectionnez le Mac et définissez ses limites.

Pour supprimer ultérieurement une installation effectuée par paquet, exécutez `/Library/PrivilegedHelperTools/io.delino.ownsand-uninstall` en tant qu’administrateur (`sudo /Library/PrivilegedHelperTools/io.delino.ownsand-uninstall`).

### Installer le binaire autonome

1. Suivez [l’étape 1](/fr/guide/ownsand/quickstart#create-an-organization) et [l’étape 2](/fr/guide/ownsand/quickstart#link-billing) du guide de démarrage rapide pour sélectionner votre organisation et associer un compte de facturation.
2. Téléchargez `ownsand-agent-darwin-arm64` et `SHA256SUMS` depuis la page de la dernière [version de l’agent pour appareils](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Vérifiez le fichier, puis installez-le :

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   La première commande affiche `ownsand-agent-darwin-arm64: OK`. Le fichier porte une signature Developer ID et a été notarié par Apple. Ne le signez pas à nouveau, car la signature contient l’autorisation de démarrer des machines virtuelles.

4. Exécutez cette commande et gardez le terminal ouvert. Ouvrez le lien sur votre téléphone ou votre ordinateur dans les 10 minutes. Connectez-vous, sélectionnez l’organisation, vérifiez le nom du Mac et saisissez le code affiché dans le terminal pour approuver l’inscription :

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

Pour utiliser [l’image fournie par Delino](/fr/guide/ownsand/base-images#download-the-linux-image), exécutez `sudo ownsand-agent image install` (ou `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent image install` pour le paquet macOS) et ignorez les deux étapes ci-dessous. Si vous préférez créer une image de petite taille :

1. Sur ce Mac ou sur un autre ordinateur, créez une image `arm64`. Cette opération nécessite Git, Go 1.26.1 ou version ultérieure et Docker.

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

L’agent installe macOS dans une nouvelle image disque. Si vous ne fournissez pas d’image de restauration, il télécharge auprès d’Apple la dernière version de macOS compatible avec ce Mac. Il incombe à votre organisation de respecter les conditions de licence de macOS.

Si vous avez installé le paquet macOS, utilisez `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` à la place de `ownsand-agent` pour les commandes `version` et `image build` ci-dessous.

1. Compilez l’utilitaire invité à partir du code source correspondant à votre version de l’agent. L’agent l’installe dans l’image. Cette étape nécessite Git et Go 1.26.1 ou version ultérieure.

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

| Option           | Valeur par défaut                                                        | Description                                                 |
| ---------------- | ------------------------------------------------------------------------ | ----------------------------------------------------------- |
| `--os`           | `macos` sur un Mac                                                       | Système d’exploitation invité                               |
| `--ipsw`         | Téléchargement de la dernière version compatible auprès d’Apple          | Fichier de l’image de restauration                          |
| `--guest-binary` | `ownsand-guest` dans le même répertoire que l’agent, puis dans le `PATH` | Utilitaire invité pour macOS sur `arm64`                    |
| `--disk-gib`     | `64`                                                                     | Taille du disque de l’image                                 |
| `--cpus`         | `4`                                                                      | vCPU de la machine virtuelle utilisée pour créer l’image    |
| `--memory-mib`   | `8192`, sans dépasser la moitié de la mémoire de l’hôte                  | Mémoire de la machine virtuelle utilisée pour créer l’image |

Un bac à sable macOS nécessite un disque au moins aussi grand que celui de l’image. Avec la valeur par défaut, créez des bacs à sable macOS disposant d’au moins 64 Gio d’espace disque. L’image de restauration peut également imposer un nombre minimal de vCPU et une quantité minimale de mémoire.

Un bac à sable macOS exécute les commandes en tant que root et ne dispose d’aucun compte utilisateur permettant de se connecter. La création de l’image désactive la mise en veille, l’indexation Spotlight et la recherche automatique de mises à jour de macOS. Vous ne pouvez pas mettre à jour macOS dans le système invité. Pour obtenir une nouvelle version, recréez l’image.

## Service {#service}

| Tâche                       | Commande                                                                                                                   |
| --------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| Démarrer                    | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist`                                     |
| Arrêter                     | `sudo launchctl bootout system/io.delino.ownsand-agent`                                                                    |
| Redémarrer                  | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                                                               |
| Consulter le journal        | `sudo tail -f /Library/Logs/ownsand-agent.log`                                                                             |
| Consulter l’état de l’agent | `sudo ownsand-agent status` (ou `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status` pour le paquet macOS) |

Le service démarre au démarrage du Mac, avant qu’un utilisateur ne se connecte. Configurez le Mac pour qu’il ne se mette pas en veille. Un Mac en veille est hors ligne.

**Avertissement :** par défaut, l’arrêt ou le redémarrage du service met fin à tous les bacs à sable du Mac, y compris les [bacs à sable en pause](/fr/guide/ownsand/sandboxes#pause). Avant toute intervention planifiée, [videz l’appareil](/fr/guide/ownsand/manage-devices#drain).

## Limites

- Un Mac peut héberger au maximum deux bacs à sable macOS à la fois. Les bacs à sable en pause sont pris en compte dans cette limite, mais pas les bacs à sable Linux.
- L’agent utilise son propre programme réseau pour connecter les bacs à sable au réseau. Il ne crée ni interfaces ni règles de pare-feu sur le Mac.
- Un instantané macOS ne peut s’exécuter que sur un Mac compatible avec le modèle matériel de l’instantané.

## Étapes suivantes

- [Gérer les appareils](/fr/guide/ownsand/manage-devices) : limites, mises à jour et suppression.
- [Instantanés et modèles](/fr/guide/ownsand/snapshots-and-templates) : conserver un disque macOS déjà préparé.
