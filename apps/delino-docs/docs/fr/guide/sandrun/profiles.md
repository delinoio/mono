# Profils de runner

Un profil de runner décrit un type de runner. SandRun l’utilise pour créer des bacs à sable pour les tâches et les sessions. Il vous faut un profil pour chaque combinaison de type de travail, d’image et de ressources.

Les propriétaires et les administrateurs peuvent créer, modifier et supprimer des profils. Tous les membres peuvent les consulter.

## Créer un profil

1. Ouvrez **Profils de runner** dans la console SandRun et sélectionnez **Créer un profil de runner**.
2. Remplissez les champs décrits dans le tableau.
3. Sélectionnez **Créer le profil**.

| Champ                                  | Valeur par défaut                              | Règles et effet                                                                                                                                                                                                                             |
| -------------------------------------- | ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Nom**                                | —                                              | De 1 à 40 caractères : lettres minuscules, chiffres et traits d’union non consécutifs. Le nom est unique dans l’organisation. Un profil de tâche GitHub reçoit l’étiquette `sandrun-<name>`.                                                |
| **Type de charge de travail**          | **Tâche GitHub**                               | **Tâche GitHub**, **Session d’agent** ou **Session de développement**. Vous ne pourrez plus le modifier par la suite.                                                                                                                       |
| **Intégration d’agent**                | —                                              | Uniquement pour les sessions d’agent : le compte du fournisseur auquel ce profil est destiné. Vous ne pourrez plus le modifier par la suite.                                                                                                |
| **Système d’exploitation invité**      | **Linux**                                      | **Linux** ou **macOS**. Vous ne pouvez pas enregistrer de profil pour Windows.                                                                                                                                                              |
| **Chemin de l’espace de travail**      | —                                              | Uniquement pour les sessions de développement : le chemin absolu du répertoire du système invité qui reçoit vos fichiers, par exemple `/root/work`. Les commandes s’exécutent à partir de ce répertoire. SandRun le crée s’il n’existe pas. |
| **Source**                             | Image de base OwnSand                          | **Image de base OwnSand du système d’exploitation invité** ou **Modèle OwnSand**. Voir [Images de runner](/fr/guide/sandrun/images).                                                                                                        |
| **ID du modèle**                       | —                                              | L’ID d’un modèle OwnSand utilisant le même système invité.                                                                                                                                                                                  |
| **vCPU**                               | `2`                                            | De 1 à 1024                                                                                                                                                                                                                                 |
| **Mémoire (Mio)**                      | `4096`                                         | De 1 à 16777216                                                                                                                                                                                                                             |
| **Disque (Gio)**                       | `32`                                           | De 1 à 1048576, et au moins la taille du disque de l’image ou du modèle                                                                                                                                                                     |
| **TTL d’inactivité (minutes)**         | `30`                                           | Supérieur à zéro, sans dépasser le TTL maximal                                                                                                                                                                                              |
| **TTL maximal (heures)**               | `6`                                            | Supérieur à zéro, jusqu’à 168 heures (7 jours)                                                                                                                                                                                              |
| **Attente maximale en file (minutes)** | `60`                                           | Supérieure à zéro, jusqu’à 1440 minutes (24 heures)                                                                                                                                                                                         |
| **Priorité**                           | Valeur par défaut du type de charge de travail | **Haute**, **Normale** ou **Basse**. La priorité par défaut est **Haute** pour les tâches GitHub et **Normale** pour les sessions d’agent et de développement.                                                                              |
| **Nombre de runners préchauffés**      | `0`                                            | De 0 à 10 runners en attente de travail                                                                                                                                                                                                     |

Le mode réseau est toujours **Trafic sortant uniquement**. Un runner peut se connecter à Internet, mais pas à l’appareil ni à son réseau local.

Les ressources doivent également respecter les limites d’au moins un appareil. Si aucun appareil ne peut exécuter le profil, les demandes correspondantes se terminent avec le statut **Aucun appareil éligible**.

## Limites de temps

- Le **TTL maximal** correspond à la durée de vie maximale d’un bac à sable. Il commence à la création du bac à sable et inclut le temps de préparation ainsi que le temps d’attente d’un runner préchauffé. À son expiration, OwnSand supprime le bac à sable et le travail en cours s’arrête. Choisissez une durée supérieure à celle de votre tâche ou session la plus longue.
- Le **TTL d’inactivité** entraîne la suppression d’un bac à sable dans lequel rien ne s’exécute. Une tâche, un agent ou une commande en cours d’exécution maintient le bac à sable actif. Pour une session de développement, chaque commande et chaque transfert de fichier réinitialise le délai.
- L’**attente maximale en file** correspond à la durée maximale pendant laquelle une demande attend un runner. Passé ce délai, la demande se termine avec le statut **Expirée**.

## Priorité

SandRun traite d’abord les demandes en attente dont la priorité est la plus élevée. Les demandes de même priorité démarrent dans leur ordre d’arrivée. Une demande conserve la priorité du profil au moment de son arrivée. SandRun n’interrompt jamais un travail en cours pour une demande de priorité supérieure. Voir [File d’attente et runners](/fr/guide/sandrun/queue).

## Runners préchauffés

Un runner préchauffé est un bac à sable prêt avant l’arrivée du travail. Il évite à la première demande d’attendre le temps nécessaire à la création du bac à sable et à l’installation des programmes.

- SandRun ne démarre de runners préchauffés que lorsqu’aucune demande n’est en attente de ressources disponibles.
- Lorsqu’une autre demande a besoin de ces ressources, SandRun supprime un runner préchauffé du profil dont la priorité est la plus basse.
- Pendant qu’il attend, un runner préchauffé réserve ses vCPU, sa mémoire et son espace disque sur l’appareil.
- Pour un profil de tâche GitHub, SandRun maintient le nombre de runners préchauffés défini pour chaque organisation GitHub connectée. Avec deux organisations et un nombre de runners préchauffés fixé à 2, il peut y avoir jusqu’à 4 runners préchauffés.
- Lorsqu’un runner préchauffé atteint une limite de temps, OwnSand le supprime et SandRun en crée un nouveau. Une tâche prise en charge par un runner préchauffé peu avant l’expiration de son TTL maximal ne bénéficie d’aucun délai supplémentaire. Choisissez un TTL maximal long pour les profils avec des runners préchauffés.
- Si une intégration d’agent possède plusieurs profils, seul le plus ancien reçoit les demandes. Ne configurez pas de runners préchauffés pour les autres profils.

Si un runner préchauffé ne peut pas démarrer, SandRun attend avant de réessayer. Si OwnSand rejette le bac à sable trois fois de suite, par exemple parce que le modèle n’existe pas, SandRun cesse les tentatives. Enregistrez à nouveau le profil après l’avoir corrigé.

## Exemples

| Utilisation                                   | Type de charge de travail | Source               | Ressources                | TTL d’inactivité | TTL maximal | Attente en file | Priorité | Nombre de runners préchauffés |
| --------------------------------------------- | ------------------------- | -------------------- | ------------------------- | ---------------- | ----------- | --------------- | -------- | ----------------------------- |
| Vérifications des pull requests               | Tâche GitHub              | Modèle `linux-ci`    | 4 vCPU, 8192 Mio, 40 Gio  | 30 min           | 12 h        | 60 min          | Haute    | 1                             |
| Compilations nocturnes pouvant attendre       | Tâche GitHub              | Modèle `linux-ci`    | 8 vCPU, 16384 Mio, 80 Gio | 30 min           | 12 h        | 1440 min        | Basse    | 0                             |
| Sessions Cursor                               | Session d’agent           | Modèle `linux-agent` | 4 vCPU, 8192 Mio, 40 Gio  | 60 min           | 24 h        | 60 min          | Normale  | 1                             |
| Compilations macOS depuis un ordinateur Linux | Session de développement  | Modèle `macos-dev`   | 4 vCPU, 8192 Mio, 80 Gio  | 60 min           | 8 h         | 30 min          | Normale  | 0                             |

## Modifier un profil

Sélectionnez **Modifier** sur la page **Profils de runner**. Les modifications s’appliquent aux runners qui démarrent après la modification. Les travaux en cours conservent leurs paramètres et les demandes en attente conservent leur priorité.

Si vous modifiez le nom d’un profil de tâche GitHub, son étiquette change également. Modifiez `runs-on` dans vos workflows en même temps. SandRun supprime les runners en attente qui portent l’ancienne étiquette. Tant qu’un ancien runner n’a pas terminé sa tâche, vous ne pouvez pas réutiliser l’ancien nom pour un autre profil.

## Supprimer un profil

Sélectionnez **Supprimer** et confirmez. SandRun met fin aux demandes en attente du profil avec le statut **Annulée** et le motif **Profil supprimé**, puis supprime ses runners préchauffés et ses runners en attente. Les runners occupés terminent leur travail.
