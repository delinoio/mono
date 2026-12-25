# OwnSand

OwnSand transforme les appareils de votre équipe en un cloud privé de bacs à sable. Les utilisateurs et les programmes créent, utilisent et suppriment des bacs à sable isolés sur ces appareils.

## À qui s’adresse OwnSand ?

Utilisez OwnSand si vous avez besoin de machines isolées et éphémères et souhaitez les héberger sur votre propre matériel. Vous pouvez par exemple l’utiliser pour des environnements de test, des agents de programmation et des tâches qui exécutent du code auquel vous ne faites pas confiance. [SandRun](/fr/guide/sandrun) utilise OwnSand pour exécuter des tâches GitHub Actions et des sessions d’agents.

OwnSand ne fournit pas de machines. Vous devez ajouter au moins un appareil Linux, macOS ou Windows avant de pouvoir créer un bac à sable.

## Fonctionnement d’OwnSand

- Une **organisation** regroupe des appareils, des bacs à sable, des membres et des clés API. Rien n’est partagé entre les organisations.
- Un **appareil** est une machine qui exécute l’agent OwnSand. Il appartient à une seule organisation.
- Le **plan de contrôle** est le service hébergé par Delino. Il sélectionne un appareil pour chaque bac à sable et contrôle les accès. Il n’exécute pas les bacs à sable.
- Une **image de base** est le disque à partir duquel démarre un nouveau bac à sable. Vous la créez et elle reste sur l’appareil.
- Un **bac à sable** est une machine virtuelle hébergée sur un appareil. Il reste sur cet appareil jusqu’à la fin de son cycle de vie.
- Un **instantané** enregistre le disque d’un bac à sable. Un **modèle** donne un nom à un instantané pour que vous puissiez créer des bacs à sable à partir de celui-ci.

Vous pouvez utiliser OwnSand depuis la [console](https://ownsand.delino.io), l’outil en ligne de commande `ownsand` ou le SDK Go. La console ne permet ni d’exécuter des commandes dans un bac à sable ni d’afficher des fichiers. Pour cela, utilisez l’outil en ligne de commande ou le SDK.

## Durée de vie d’un bac à sable

Vous définissez les limites de durée d’un bac à sable lors de sa création. Le **délai d’inactivité (TTL)** met fin à un bac à sable que personne n’utilise. La **durée de vie maximale (TTL)** y met fin à une échéance fixe, au plus tard 7 jours après sa création. Dès que l’une de ces limites est atteinte, OwnSand supprime le bac à sable et son disque. La durée de vie maximale est facultative. Si vous ne la définissez pas, le bac à sable peut fonctionner jusqu’à ce que vous le supprimiez ou que son délai d’inactivité expire.

## Appareils pris en charge

| Appareil | Bacs à sable   | Configuration requise                                                          |
| -------- | -------------- | ------------------------------------------------------------------------------ |
| Linux    | Linux          | `amd64` ou `arm64` avec accès à `/dev/kvm`                                     |
| macOS    | Linux, macOS   | Puce Apple avec macOS 15 ou version ultérieure                                 |
| Windows  | Linux, Windows | Windows Server ou Windows 11 Pro, Entreprise ou Éducation, avec Hyper-V activé |

- Un bac à sable utilise la même architecture de processeur que son appareil hôte. OwnSand n’émule pas d’autre architecture.
- Un Mac peut exécuter au maximum deux bacs à sable macOS simultanément.
- Les bacs à sable Windows nécessitent un appareil x64. Ils n’ont pas accès au réseau dans cette version.

## Limites de cette version

- Delino ne fournit pas d’images de base. Vous les créez vous-même.
- Un bac à sable n’accepte aucune connexion entrante depuis le réseau. Vous ne pouvez interagir avec lui qu’au moyen de commandes et de fichiers.
- Les commandes ne reçoivent aucune donnée sur l’entrée standard. Les programmes interactifs ne fonctionnent donc pas.
- L’arrêt ou le redémarrage de l’agent de l’appareil met fin à tous les bacs à sable de l’appareil, y compris ceux en pause.
- Un bac à sable ne peut pas être déplacé vers un autre appareil.
- Le SDK TypeScript n’est pas publié.

## Configurer OwnSand

- [Démarrage rapide](/fr/guide/ownsand/quickstart) : partez d’un compte vide et exécutez votre première commande dans un bac à sable sur un appareil Linux.
- [Appareils Linux](/fr/guide/ownsand/linux-devices), [appareils macOS](/fr/guide/ownsand/macos-devices) et [appareils Windows](/fr/guide/ownsand/windows-devices) : configuration requise et installation.
- [Images de base](/fr/guide/ownsand/base-images) : contenu de chaque image, création et remplacement.
- [Images Linux plus volumineuses](/fr/guide/ownsand/larger-linux-image) : utilisez une distribution Linux dotée d’un gestionnaire de paquets.
- [Gérer les appareils](/fr/guide/ownsand/manage-devices) : limites, mise en mode de drainage, mises à jour et suppression.

## Utiliser les bacs à sable

- [Bacs à sable](/fr/guide/ownsand/sandboxes) : options de création, états, limites de durée, mise en pause et reprise.
- [Commandes et fichiers](/fr/guide/ownsand/commands-and-files) : exécutez des commandes et copiez des fichiers.
- [Instantanés et modèles](/fr/guide/ownsand/snapshots-and-templates) : enregistrez un bac à sable préparé et démarrez de nouveaux bacs à sable à partir de celui-ci.
- [Réseau](/fr/guide/ownsand/networking) : modes réseau, connexions et règles de pare-feu.

## Administration et référence

- [Organisations et accès](/fr/guide/ownsand/organizations) : membres, rôles et clés API.
- [Outil en ligne de commande](/fr/guide/ownsand/cli), [agent de l’appareil](/fr/guide/ownsand/agent) et [SDK Go](/fr/guide/ownsand/go-sdk).
- [Sécurité et données](/fr/guide/ownsand/security) : emplacement des données stockées et remplacement des identifiants d’accès.
- [Dépannage](/fr/guide/ownsand/troubleshooting) : messages, causes et solutions.

La page [Comptes et facturation](/fr/guide/accounts-billing) présente les tarifs d’OwnSand.
