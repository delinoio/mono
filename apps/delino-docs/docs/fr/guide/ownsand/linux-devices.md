# Appareils Linux

Un appareil Linux exécute chaque bac à sable dans une microVM Firecracker sur KVM. Cette page présente les prérequis et explique les modifications que l’agent apporte à la machine. Le [guide de démarrage rapide](/fr/guide/ownsand/quickstart#install-the-agent) décrit les étapes d’installation.

## Prérequis

| Élément                  | Prérequis                                                                                                           |
| ------------------------ | ------------------------------------------------------------------------------------------------------------------- |
| Processeur               | `amd64` ou `arm64` avec virtualisation matérielle                                                                   |
| KVM                      | Accès en lecture et en écriture à `/dev/kvm`                                                                        |
| Firecracker              | `v1.17.0`, dans le `PATH` du service. Un exécutable statique, comme celui fourni avec la version publiée            |
| Outils réseau            | `ip` et `nft`, pour les bacs à sable disposant d’un accès réseau sortant                                            |
| Autorisations            | Le service s’exécute en tant que root. Un utilisateur disposant uniquement de capacités Linux ne suffit pas         |
| Identifiants utilisateur | Les identifiants d’utilisateur et de groupe de `2000000000` à `2000016383` sont libres et réservés aux bacs à sable |
| Répertoire d’état        | Un système de fichiers qui autorise l’exécution de programmes, les liens physiques et les fichiers de périphérique  |
| Gestionnaire de services | `systemd`, pour la définition de service fournie                                                                    |
| Disque                   | De l’espace pour l’image de base et pour les disques de tous les bacs à sable à leur pleine capacité simultanément  |

L’agent démarre également avec d’autres versions de Firecracker, mais son état indique alors qu’il a été testé avec la version `v1.17.0`.

Le disque de chaque bac à sable est une copie de l’image de base. Un système de fichiers qui prend en charge la copie sur écriture des fichiers, comme XFS avec reflinks ou Btrfs, accélère cette copie. Sur les autres systèmes de fichiers, l’agent copie les données. Sur ces systèmes, la restauration d’un instantané avec [l’état de la mémoire](/fr/guide/ownsand/snapshots-and-templates#contents) nécessite également de l’espace libre pour une copie de la mémoire.

## Préparer l’installation

Avant de suivre le guide de démarrage rapide, vérifiez les points suivants :

1. L’appareil peut établir des connexions avec les hôtes indiqués dans le [tableau du pare-feu](/fr/guide/ownsand/networking#firewall). Aucun port entrant ne doit être ouvert pour l’agent.
2. Aucune interface réseau de l’appareil n’utilise d’adresse dans la plage `172.30.0.0/16`. L’agent réserve cette plage aux liaisons avec ses bacs à sable. Si une adresse est déjà utilisée, les bacs à sable disposant d’un accès sortant ne démarrent pas. Les bacs à sable sans réseau ne sont pas concernés.
3. L’horloge de l’appareil est à l’heure. OwnSand rejette les commandes lorsque l’horloge de l’appareil et celle de l’appelant présentent un décalage de plusieurs minutes.

## Environnement de confinement de Firecracker {#jail}

L’agent exécute le processus Firecracker de chaque bac à sable dans un environnement de confinement distinct :

- Le processus s’exécute sous un utilisateur et un groupe distincts dont les identifiants sont choisis parmi les identifiants réservés, et non en tant que root.
- Un `chroot` limite son accès à un répertoire privé contenant les fichiers de son bac à sable.
- Pour un bac à sable en mode réseau `none`, le processus n’a pas non plus accès au réseau.

L’agent configure lui-même l’environnement de confinement. Vous n’avez donc pas besoin du programme `jailer` de Firecracker. Si l’agent ne parvient pas à configurer cet environnement, le bac à sable ne démarre pas.

L’agent utilise des environnements de confinement à partir de la version 0.4.0. Si vous avez modifié le service pour qu’il s’exécute sous un autre utilisateur doté de capacités Linux, rétablissez son exécution en tant que root avant la mise à jour.

## Service {#service}

La commande `sudo ownsand-agent service install` écrit le fichier `/etc/systemd/system/ownsand-agent.service`. Elle utilise le chemin de l’exécutable que vous avez lancé. Installez donc d’abord l’agent à son emplacement définitif. Pour afficher la définition du service sans rien modifier, exécutez `ownsand-agent service print`.

| Tâche                       | Commande                                    |
| --------------------------- | ------------------------------------------- |
| Démarrer et activer         | `sudo systemctl enable --now ownsand-agent` |
| Arrêter                     | `sudo systemctl stop ownsand-agent`         |
| Redémarrer                  | `sudo systemctl restart ownsand-agent`      |
| Consulter le journal        | `sudo journalctl -u ownsand-agent`          |
| Consulter l’état de l’agent | `sudo ownsand-agent status`                 |

`systemd` redémarre l’agent 5 secondes après son arrêt, sauf si l’appareil n’est pas inscrit.

**Avertissement :** par défaut, l’arrêt ou le redémarrage du service met fin à tous les bacs à sable de l’appareil, y compris les [bacs à sable en pause](/fr/guide/ownsand/sandboxes#pause). Avant toute intervention planifiée, [videz l’appareil](/fr/guide/ownsand/manage-devices#drain).

## Utiliser d’autres chemins

L’agent lit ses paramètres dans les variables d’environnement. Définissez-les lorsque vous exécutez `service install`, qui les copie dans la définition du service. Cet exemple stocke toutes les données de l’agent sur un autre disque. Ne montez pas ce disque avec les options `noexec` ou `nodev`.

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Utilisez la même valeur pour toutes les commandes de l’agent que vous exécuterez par la suite, comme `status`. La [documentation de référence de l’agent](/fr/guide/ownsand/agent#environment-variables) répertorie toutes les variables, notamment `OWNSAND_AGENT_FIRECRACKER_BINARY` pour un fichier Firecracker qui ne se trouve pas dans le `PATH`.

## Modifications du réseau de l’appareil

Pour les bacs à sable disposant d’un accès sortant, l’agent :

- crée une interface réseau pour chaque bac à sable. Son nom commence par `osb-`.
- active le transfert IPv4, s’il est désactivé, pendant que des bacs à sable avec accès sortant s’exécutent, puis rétablit le réglage précédent. Tant que l’agent le maintient activé, il bloque tout nouveau routage entre les autres interfaces réseau de l’appareil. Si l’appareil doit router du trafic, par exemple pour un VPN ou un environnement d’exécution de conteneurs, définissez `net.ipv4.ip_forward=1` de façon permanente avant de créer des bacs à sable.
- gère une seule table `nftables` nommée `inet ownsand`. Cette table donne aux bacs à sable accès à Internet et bloque l’accès à l’appareil et aux réseaux privés. L’agent ne modifie pas les autres tables.
- transmet les requêtes DNS des bacs à sable au premier serveur de noms indiqué dans le fichier `/etc/resolv.conf` de l’appareil.

L’agent vérifie toutes les 30 secondes que sa table existe et la recrée si un autre programme l’a supprimée. Si vos propres règles de pare-feu bloquent le trafic transféré, autorisez le trafic provenant des interfaces `osb-*`.

## Étapes suivantes

- [Images de base](/fr/guide/ownsand/base-images) : les fichiers à partir desquels démarrent les bacs à sable Linux.
- [Gérer les appareils](/fr/guide/ownsand/manage-devices) : limites, mises à jour et suppression.
