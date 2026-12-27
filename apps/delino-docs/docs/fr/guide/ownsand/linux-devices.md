# Appareils Linux

Un appareil Linux exécute chaque bac à sable dans une microVM Firecracker sur KVM. Cette page présente les prérequis et explique les modifications que l’agent apporte à la machine. Le [guide de démarrage rapide](/fr/guide/ownsand/quickstart#install-the-agent) décrit les étapes d’installation.

## Prérequis

| Élément                  | Prérequis                                                                                                          |
| ------------------------ | ------------------------------------------------------------------------------------------------------------------ |
| Processeur               | `amd64` ou `arm64` avec virtualisation matérielle                                                                  |
| KVM                      | Accès en lecture et en écriture à `/dev/kvm`                                                                       |
| Firecracker              | `v1.17.0`, dans le `PATH` du service. Un exécutable statique, comme le fichier de la version publiée               |
| Outils réseau            | `ip` et `nft`, pour les bacs à sable disposant d’un accès réseau sortant                                           |
| Autorisations            | Le service s’exécute en tant que root. Un utilisateur qui ne dispose que de capacités Linux ne suffit pas          |
| ID d’utilisateur         | Les ID d’utilisateur et de groupe `2000000000` à `2000016383` sont libres, réservés aux bacs à sable               |
| Répertoire d’état        | Un système de fichiers qui autorise l’exécution de programmes, les liens physiques et les fichiers de périphérique |
| Gestionnaire de services | `systemd`, pour la définition de service fournie                                                                   |
| Disque                   | Espace suffisant pour stocker simultanément l’image de base et la totalité du disque de chaque bac à sable         |

L’agent démarre également avec une autre version de Firecracker, mais son état signale alors qu’il a été testé avec `v1.17.0`.

Le disque de chaque bac à sable est une copie de l’image de base. Un système de fichiers qui prend en charge la copie sur écriture des fichiers, comme XFS avec reflinks ou Btrfs, permet d’effectuer cette copie rapidement. Sur les autres systèmes de fichiers, l’agent copie les données. Sur ces systèmes, la restauration d’un instantané avec [état de la mémoire](/fr/guide/ownsand/snapshots-and-templates#contents) nécessite aussi de l’espace libre pour une copie de la mémoire.

## Préparer l’installation

Avant de suivre le guide de démarrage rapide, vérifiez les points suivants :

1. L’appareil peut établir des connexions avec les hôtes indiqués dans le [tableau des règles de pare-feu](/fr/guide/ownsand/networking#firewall). Aucun port entrant ne doit être ouvert.
2. Aucune interface réseau de l’appareil n’utilise d’adresse dans la plage `172.30.0.0/16`. L’agent réserve cette plage aux liaisons avec ses bacs à sable. Si une adresse est déjà utilisée, les bacs à sable disposant d’un accès sortant ne peuvent pas démarrer. Les bacs à sable sans réseau ne sont pas concernés.
3. L’horloge de l’appareil est à l’heure. OwnSand refuse les commandes lorsque l’écart entre l’horloge de l’appareil et celle de l’appelant atteint quelques minutes.

## Jail Firecracker {#jail}

L’agent exécute le processus Firecracker de chaque bac à sable dans sa propre jail :

- Le processus s’exécute sous un utilisateur et un groupe distincts, pris parmi les ID réservés, et non en tant que root.
- Un `chroot` le limite à un répertoire privé contenant les fichiers de son bac à sable.
- Pour un bac à sable en mode réseau `none`, le processus n’a pas non plus accès au réseau.

L’agent met lui-même la jail en place : vous n’avez donc pas besoin du programme `jailer` de Firecracker. S’il ne peut pas la mettre en place, le bac à sable ne démarre pas.

Les jails sont utilisées à partir de la version 0.4.0 de l’agent. Si vous avez modifié le service pour l’exécuter sous un autre utilisateur doté de capacités Linux, repassez à root avant la mise à jour.

## Service {#service}

La commande `sudo ownsand-agent service install` écrit le fichier `/etc/systemd/system/ownsand-agent.service`. Elle utilise le chemin de l’exécutable que vous avez lancé. Installez donc d’abord l’agent à son emplacement définitif. Pour consulter la définition sans apporter de modification, exécutez `ownsand-agent service print`.

| Tâche                       | Commande                                    |
| --------------------------- | ------------------------------------------- |
| Démarrer et activer         | `sudo systemctl enable --now ownsand-agent` |
| Arrêter                     | `sudo systemctl stop ownsand-agent`         |
| Redémarrer                  | `sudo systemctl restart ownsand-agent`      |
| Consulter le journal        | `sudo journalctl -u ownsand-agent`          |
| Consulter l’état de l’agent | `sudo ownsand-agent status`                 |

`systemd` redémarre l’agent 5 secondes après son arrêt, sauf si l’appareil n’est pas inscrit.

**Avertissement :** L’arrêt ou le redémarrage du service met fin à tous les bacs à sable de l’appareil. Avant toute intervention planifiée, [videz l’appareil](/fr/guide/ownsand/manage-devices#drain).

## Utiliser d’autres chemins

L’agent lit ses paramètres dans les variables d’environnement. Définissez-les lorsque vous exécutez `service install`, qui les copie dans la définition du service. Dans cet exemple, toutes les données de l’agent sont stockées sur un autre disque : Ne montez pas ce disque avec `noexec` ni `nodev`.

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Utilisez la même valeur pour chaque commande de l’agent exécutée par la suite, par exemple `status`. La [documentation de référence de l’agent](/fr/guide/ownsand/agent#environment-variables) répertorie toutes les variables, notamment `OWNSAND_AGENT_FIRECRACKER_BINARY` pour un exécutable Firecracker qui ne figure pas dans le `PATH`.

## Modifications du réseau de l’appareil

Pour les bacs à sable disposant d’un accès sortant, l’agent :

- crée un périphérique réseau par bac à sable. Son nom commence par `osb-`.
- active le transfert IPv4.
- gère sa propre table `nftables`, nommée `inet ownsand`. Cette table donne aux bacs à sable accès à Internet et bloque l’accès à l’appareil et aux réseaux privés. L’agent ne modifie pas les autres tables.
- transmet les requêtes DNS des bacs à sable au premier serveur de noms indiqué dans le fichier `/etc/resolv.conf` de l’appareil.

Toutes les 30 secondes, l’agent vérifie que sa table existe et la recrée si un autre programme l’a supprimée. Si vos propres règles de pare-feu bloquent le trafic transféré, autorisez le trafic provenant des périphériques `osb-*`.

## Étapes suivantes

- [Images de base](/fr/guide/ownsand/base-images) : les fichiers à partir desquels démarrent les bacs à sable Linux.
- [Gérer les appareils](/fr/guide/ownsand/manage-devices) : limites, mises à jour et retrait.
