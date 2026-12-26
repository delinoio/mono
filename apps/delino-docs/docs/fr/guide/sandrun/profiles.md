# Profils d’exécuteur

Un profil d’exécuteur décrit un type d’exécuteur. SandRun l’utilise pour créer des bacs à sable pour les tâches et les sessions. Vous avez besoin d’un profil pour chaque combinaison de type de charge de travail, d’image et de taille.

Les propriétaires et les administrateurs peuvent créer, modifier et supprimer des profils. Tous les membres peuvent les consulter.

## Créer un profil

1. Ouvrez **Profils d’exécuteur** dans la console SandRun et sélectionnez **Créer un profil d’exécuteur**.
2. Remplissez les champs décrits dans le tableau.
3. Sélectionnez **Créer le profil**.

| Champ                                             | Valeur par défaut                              | Règles et effets                                                                                                                                                                                                                   |
| ------------------------------------------------- | ---------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Nom**                                           | —                                              | De 1 à 40 caractères : lettres minuscules, chiffres et traits d’union non consécutifs. Le nom doit être unique dans l’organisation. Un profil de tâche GitHub reçoit l’étiquette `sandrun-<name>`.                                 |
| **Type de charge de travail**                     | **Tâche GitHub**                               | **Tâche GitHub**, **Session d’agent** ou **Session de développement**. Vous ne pouvez pas le modifier par la suite.                                                                                                                |
| **Intégration d’agent**                           | —                                              | Uniquement pour les sessions d’agent : le compte du fournisseur auquel ce profil est associé. Vous ne pouvez pas le modifier par la suite.                                                                                         |
| **Système invité**                                | **Linux**                                      | **Linux** ou **macOS**. Vous ne pouvez pas enregistrer de profil pour Windows.                                                                                                                                                     |
| **Chemin de l’espace de travail**                 | —                                              | Uniquement pour les sessions de développement : le chemin absolu du répertoire du système invité qui reçoit vos fichiers, par exemple `/root/work`. Les commandes démarrent dans ce répertoire. SandRun le crée s’il n’existe pas. |
| **Source**                                        | Image de base OwnSand                          | **Image de base OwnSand du système d’exploitation invité** ou **Modèle OwnSand**. Voir [Images d’exécuteur](/fr/guide/sandrun/images).                                                                                             |
| **Identifiant du modèle**                         | —                                              | L’identifiant d’un modèle OwnSand utilisant le même système d’exploitation invité.                                                                                                                                                 |
| **vCPU**                                          | `2`                                            | De 1 à 1 024                                                                                                                                                                                                                       |
| **Mémoire (Mio)**                                 | `4096`                                         | De 1 à 16 777 216                                                                                                                                                                                                                  |
| **Disque (Gio)**                                  | `32`                                           | De 1 à 1 048 576, avec une taille au moins égale à celle du disque de l’image ou du modèle                                                                                                                                         |
| **Délai d’expiration après inactivité (minutes)** | `30`                                           | Supérieur à zéro et au plus égal à la durée de vie maximale. Sans durée de vie maximale, 10080 minutes (7 jours) au maximum                                                                                                        |
| **Durée de vie maximale (heures)**                | `6`                                            | Supérieure à zéro, 168 heures (7 jours) au maximum. Pour des sessions de développement sans durée de vie maximale, laissez le champ vide                                                                                           |
| **Temps d’attente maximal en file (minutes)**     | `60`                                           | Supérieur à zéro, 1 440 minutes (24 heures) au maximum                                                                                                                                                                             |
| **Priorité**                                      | Valeur par défaut du type de charge de travail | **Élevée**, **Normale** ou **Faible**. La valeur par défaut est **Élevée** pour les tâches GitHub et **Normale** pour les sessions d’agent et de développement.                                                                    |
| **Nombre de bacs à sable préactivés**             | `0`                                            | De 0 à 10 exécuteurs en attente de travail                                                                                                                                                                                         |

Le mode réseau est toujours **Trafic sortant uniquement**. Un exécuteur peut se connecter à Internet, mais pas à l’appareil ni à son réseau local.

Les ressources doivent également respecter les limites d’au moins un appareil. Si aucun appareil ne peut exécuter le profil, les demandes associées se terminent avec le statut **Aucun appareil éligible**.

## Limites de temps

- Le **TTL maximal** est la durée pendant laquelle un bac à sable peut exister. Il commence à la création du bac à sable et comprend le temps de préparation ainsi que le temps d’attente d’un exécuteur préchauffé. À son terme, OwnSand supprime le bac à sable et le travail en cours s’arrête. Définissez une durée supérieure à celle de votre tâche ou session la plus longue. Seul un profil de session de développement peut ne pas avoir de TTL maximal. Ses sessions se poursuivent jusqu’à ce que quelqu’un les supprime, que leur TTL d’inactivité expire ou qu’elles échouent.
- Le **TTL d’inactivité** entraîne la suppression d’un bac à sable dans lequel rien ne s’exécute. Une tâche, un agent ou une commande en cours d’exécution maintient le bac à sable actif. Pour une session de développement, chaque commande et chaque transfert de fichiers réinitialise le délai. Le délai ne s’écoule pas lorsqu’une session de développement est en pause.
- Le **Temps d’attente maximal en file** correspond à la durée maximale pendant laquelle une demande attend un exécuteur. Passé ce délai, la demande se termine avec le statut **Expirée**. Pour Claude Code, l’attente est limitée à 15 minutes, même si le profil indique une valeur supérieure.

## Priorité

SandRun traite d’abord les demandes en attente dont la priorité est la plus élevée. Les demandes de même priorité sont traitées dans leur ordre d’arrivée. Une demande conserve la priorité du profil au moment de son arrivée. SandRun n’interrompt jamais un travail en cours pour traiter une demande de priorité supérieure. Voir [File d’attente et exécuteurs](/fr/guide/sandrun/queue).

## Exécuteurs préchauffés

Un exécuteur préchauffé est un bac à sable prêt avant l’arrivée du travail. Il évite à la première demande d’attendre la création d’un bac à sable et l’installation des programmes.

- SandRun ne démarre d’exécuteurs préchauffés que si aucune demande n’attend que des ressources se libèrent.
- Lorsqu’une autre demande a besoin de ces ressources, SandRun supprime un exécuteur préchauffé du profil dont la priorité est la plus basse.
- Un exécuteur préchauffé conserve ses vCPU, sa mémoire et son espace disque sur l’appareil pendant qu’il attend.
- Pour un profil de tâche GitHub, SandRun maintient le nombre de bacs à sable préactivés pour chaque organisation GitHub connectée. Avec deux organisations et un nombre fixé à 2, il y a jusqu’à 4 exécuteurs préchauffés.
- Lorsqu’un exécuteur préchauffé atteint une limite de temps, OwnSand le supprime et SandRun en crée un nouveau. Une tâche prise en charge par un exécuteur préchauffé peu avant la fin de sa durée de vie maximale ne bénéficie d’aucun délai supplémentaire. Définissez une longue durée de vie maximale pour les profils avec des exécuteurs préchauffés.
- Si une intégration d’agent possède plusieurs profils, seul le plus ancien reçoit des demandes. Ne définissez pas de nombre de bacs à sable préactivés pour les autres profils.

Si un exécuteur préchauffé ne peut pas démarrer, SandRun attend avant de réessayer. Si OwnSand refuse le bac à sable trois fois de suite, par exemple parce que le modèle n’existe pas, SandRun cesse les tentatives. Corrigez le profil, puis enregistrez-le à nouveau.

## Exemples

| Utilisation                                   | Type de charge de travail | Source               | Ressources                 | Durée d’inactivité autorisée | Durée de vie maximale | Attente en file | Priorité | Nombre de bacs à sable préactivés |
| --------------------------------------------- | ------------------------- | -------------------- | -------------------------- | ---------------------------- | --------------------- | --------------- | -------- | --------------------------------- |
| Vérifications des pull requests               | Tâche GitHub              | Modèle `linux-ci`    | 4 vCPU, 8 192 Mio, 40 Gio  | 30 min                       | 12 h                  | 60 min          | Élevée   | 1                                 |
| Compilations nocturnes pouvant attendre       | Tâche GitHub              | Modèle `linux-ci`    | 8 vCPU, 16 384 Mio, 80 Gio | 30 min                       | 12 h                  | 1 440 min       | Faible   | 0                                 |
| Sessions Claude Code                          | Session d’agent           | Modèle `linux-agent` | 4 vCPU, 8 192 Mio, 40 Gio  | 60 min                       | 24 h                  | 15 min          | Normale  | 1                                 |
| Compilations macOS depuis un ordinateur Linux | Session de développement  | Modèle `macos-dev`   | 4 vCPU, 8 192 Mio, 80 Gio  | 60 min                       | 8 h                   | 30 min          | Normale  | 0                                 |

## Modifier un profil

Sélectionnez **Modifier** sur la page **Profils d’exécuteur**. Les modifications ne s’appliquent qu’aux exécuteurs qui démarrent ensuite. Les travaux en cours conservent leurs paramètres et les demandes en attente conservent leur priorité.

Si vous modifiez le nom d’un profil de tâche GitHub, son étiquette change également. Modifiez `runs-on` dans vos workflows en même temps. SandRun supprime les exécuteurs en attente qui portent l’ancienne étiquette. Tant qu’un ancien exécuteur n’a pas terminé sa tâche, vous ne pouvez pas réutiliser l’ancien nom pour un autre profil.

## Supprimer un profil

Sélectionnez **Supprimer** et confirmez. SandRun met fin aux demandes en attente du profil avec le statut **Annulée** et le motif **Profil supprimé**, puis supprime les exécuteurs préchauffés et les exécuteurs en attente du profil. Les exécuteurs occupés terminent leur travail.
