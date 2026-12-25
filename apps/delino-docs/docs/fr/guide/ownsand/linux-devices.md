# Appareils Linux

Un appareil Linux exécute chaque bac à sable dans une microVM Firecracker sur KVM. Cette page présente les prérequis et explique les modifications que l’agent apporte à la machine. Le [guide de démarrage rapide](/fr/guide/ownsand/quickstart#install-the-agent) décrit les étapes d’installation.

## Prérequis

| Élément                  | Prérequis                                                                                                        |
| ------------------------ | ---------------------------------------------------------------------------------------------------------------- |
| Processeur               | `amd64` ou `arm64` avec virtualisation matérielle                                                                |
| KVM                      | Accès en lecture et en écriture à `/dev/kvm`                                                                     |
| Firecracker              | `v1.17.0`, dans le `PATH` du service                                                                             |
| Outils réseau            | `ip` et `nft`, pour les bacs à sable disposant d’un accès réseau sortant                                         |
| Autorisations            | Le service s’exécute en tant que root. Il doit accéder à KVM, aux périphériques réseau et aux règles du pare-feu |
| Gestionnaire de services | `systemd`, pour la définition de service fournie                                                                 |
| Disque                   | Espace suffisant pour stocker simultanément l’image de base et la totalité du disque de chaque bac à sable       |

L’agent démarre également avec une autre version de Firecracker, mais il indique dans son état qu’il a été testé avec la version `v1.17.0`.

Le disque de chaque bac à sable est une copie de l’image de base. Un système de fichiers qui prend en charge la copie sur écriture des fichiers, comme XFS avec reflinks ou Btrfs, permet d’effectuer cette copie rapidement. Sur les autres systèmes de fichiers, l’agent copie les données.

## Préparer l’installation

Avant de suivre le guide de démarrage rapide, vérifiez les points suivants :

1. L’appareil peut établir des connexions avec les hôtes indiqués dans le [tableau des règles de pare-feu](/fr/guide/ownsand/networking#firewall). Aucun port entrant ne doit être ouvert.
2. Aucune interface réseau de l’appareil n’utilise d’adresse dans la plage `172.30.0.0/16`. L’agent réserve cette plage aux liaisons avec ses bacs à sable. Si une adresse est déjà utilisée, les bacs à sable disposant d’un accès sortant ne peuvent pas démarrer. Les bacs à sable sans réseau ne sont pas concernés.
3. L’horloge de l’appareil est à l’heure. OwnSand refuse les commandes lorsque l’écart entre l’horloge de l’appareil et celle de l’appelant atteint quelques minutes.

## Service {#service}

La commande `sudo ownsand-agent service install` écrit le fichier `/etc/systemd/system/ownsand-agent.service`. Elle utilise le chemin de l’exécutable que vous avez lancé. Installez donc d’abord l’agent à son emplacement définitif. Pour consulter la définition sans apporter de modification, exécutez `ownsand-agent service print`.

| Tâche                       | Commande                                    |
| --------------------------- | ------------------------------------------- |
| Démarrer et activer         | `sudo systemctl enable --now ownsand-agent` |
| Arrêter                     | `sudo systemctl stop ownsand-agent`         |
| Redémarrer                  | `sudo systemctl restart ownsand-agent`      |
| Consulter le journal        | `sudo journalctl -u ownsand-agent`          |
| Consulter l’état de l’agent | `sudo ownsand-agent status`                 |

`systemd` redémarre l’agent 5 secondes après son arrêt. Il ne le redémarre pas si l’appareil n’est pas enregistré.

**Avertissement :** L’arrêt ou le redémarrage du service met fin à tous les bacs à sable de l’appareil. Avant toute intervention planifiée, [videz l’appareil](/fr/guide/ownsand/manage-devices#drain).

## Utiliser d’autres chemins

L’agent lit ses paramètres dans les variables d’environnement. Définissez-les pour la commande `service install`, qui les copie dans la définition du service. Dans cet exemple, toutes les données de l’agent sont stockées sur un autre disque :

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
- [Gérer les appareils](/fr/guide/ownsand/manage-devices) : limites, mises à jour et suppression.
