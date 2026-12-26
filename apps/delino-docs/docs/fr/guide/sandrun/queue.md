# File d’attente et exécuteurs

SandRun dispose d’une file d’attente par organisation. Les tâches GitHub, les sessions d’agent et les sessions de développement partagent cette file. Cette page explique l’ordre de traitement dans la file d’attente, les états des demandes et des exécuteurs, et les raisons pour lesquelles ils prennent fin.

## Où consulter les travaux

| Page de la console            | Contenu                                                                                                                                                   |
| ----------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Vue d’ensemble**            | Les demandes en attente dans l’ordre de la file, les exécuteurs par état et les ressources de chaque appareil. La page se met à jour automatiquement.     |
| **Demandes**                  | Toutes les demandes, avec des filtres par type, profil d’exécuteur et état. Sélectionnez **Afficher les demandes terminées** pour consulter l’historique. |
| **Exécuteurs**                | Tous les exécuteurs et leurs appareils respectifs. Sélectionnez **Afficher les exécuteurs terminés** pour consulter l’historique.                         |
| **Sessions de développement** | Les sessions de développement de tous les membres                                                                                                         |

SandRun conserve les demandes et les exécuteurs terminés pendant au moins 30 jours.

## Ordre de traitement dans la file d’attente

1. SandRun démarre d’abord la demande dont la priorité est la plus élevée. À priorité égale, la demande la plus ancienne passe en premier. La priorité est définie par le profil d’exécuteur.
2. Si le profil a un exécuteur préchauffé prêt, la demande le reçoit.
3. Sinon, SandRun demande un nouveau bac à sable à OwnSand. OwnSand sélectionne un appareil qui prend en charge le système invité et dispose de suffisamment de vCPU, de mémoire et d’espace disque libres.
4. Si aucun appareil ne dispose de suffisamment de ressources libres, la demande reste en attente. SandRun supprime un exécuteur préchauffé d’un autre profil, s’il en existe un, pour libérer des ressources.
5. SandRun passe ensuite à la demande suivante. Une demande peu gourmande en ressources peut donc démarrer avant une demande plus exigeante pour laquelle les ressources disponibles ne suffisent pas.

SandRun n’interrompt jamais un travail en cours pour traiter une autre demande. Il réessaie les demandes en attente chaque fois qu’un exécuteur se termine, et au moins toutes les 15 secondes.

Une demande exigeante en ressources peut attendre longtemps si des demandes moins gourmandes utilisent les ressources libres. Pour l’éviter, attribuez-lui une priorité plus élevée ou réservez-lui un appareil en définissant des limites dans OwnSand.

## États d’une demande

| État                      | Signification                                                                                                                                                                                            |
| ------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **En file d’attente**     | La demande attend un exécuteur. Une tâche GitHub reste dans cet état jusqu’à ce que GitHub l’attribue à un exécuteur.                                                                                    |
| **Démarrage en cours**    | Une session d’agent ou de développement dispose d’un bac à sable que SandRun prépare.                                                                                                                    |
| **En cours d’exécution**  | La tâche ou la session est en cours d’exécution.                                                                                                                                                         |
| **Mise en pause**         | SandRun met une session de développement en pause.                                                                                                                                                       |
| **En pause**              | Le propriétaire a mis la session de développement en pause. Elle n’est pas dans la file d’attente.                                                                                                       |
| **En attente de reprise** | Le propriétaire a repris la session de développement, qui attend dans la file l’appareil contenant son bac à sable.                                                                                      |
| **Reprise en cours**      | La session de développement reprend.                                                                                                                                                                     |
| **Terminée**              | Le travail est terminé. SandRun n’indique pas si une tâche GitHub a réussi.                                                                                                                              |
| **Annulée**               | La demande a pris fin avant son démarrage à la suite d’une action d’un utilisateur ou de la source du travail, ou de la suppression d’un paramètre.                                                      |
| **Expirée**               | La demande a dépassé son temps d’attente maximal en file. Une session de développement reprise n’expire pas. Lorsque son temps d’attente maximal en file est écoulé, elle repasse à l’état **En pause**. |
| **Échec**                 | L’exécuteur n’a pas pu démarrer ou a été perdu.                                                                                                                                                          |

## Motifs de fin d’une demande

| Motif de fin                           | Cause                                                                                                                                                    | Mesure à prendre                                                                                                          |
| -------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| **Terminée**                           | La tâche ou la session s’est terminée normalement.                                                                                                       | —                                                                                                                         |
| **Annulée par la source**              | GitHub ou le fournisseur a annulé le travail avant son démarrage.                                                                                        | —                                                                                                                         |
| **Annulée par l’utilisateur**          | Un propriétaire, un administrateur ou le propriétaire de la session de développement l’a annulée.                                                        | —                                                                                                                         |
| **Délai maximal d’attente atteint**    | Aucun appareil n’a disposé de suffisamment de ressources libres à temps.                                                                                 | Augmentez le temps d’attente maximal en file ou la priorité, ou ajoutez des ressources.                                   |
| **Aucun appareil éligible**            | Aucun appareil ne peut exécuter le profil, même lorsqu’il est inactif.                                                                                   | Comparez le système invité, l’image et les ressources du profil aux caractéristiques de vos appareils et à leurs limites. |
| **Échec du démarrage de l’exécuteur**  | Trois tentatives de démarrage d’un exécuteur ont échoué.                                                                                                 | Testez l’image. Consultez [Images d’exécuteur](/fr/guide/sandrun/images).                                                 |
| **Exécuteur perdu**                    | Le bac à sable s’est arrêté ou le programme de l’agent s’est arrêté sur une erreur. Cela inclut les sessions d’agent qui atteignent une limite de durée. | Consultez le **Motif de fin** de l’exécuteur. S’il s’agit d’une limite de durée, augmentez la durée de vie maximale.      |
| **Profil supprimé**                    | Quelqu’un a supprimé le profil d’exécuteur.                                                                                                              | Recréez le profil et relancez le travail.                                                                                 |
| **Intégration retirée**                | Quelqu’un a supprimé la liaison avec OwnSand ou l’installation GitHub, ou GitHub a suspendu l’application.                                               | Rétablissez la connexion et relancez le travail.                                                                          |
| **Session supprimée**                  | Quelqu’un a supprimé la session de développement ou son exécuteur.                                                                                       | —                                                                                                                         |
| **Durée de vie de la session écoulée** | La session de développement a atteint sa durée d’inactivité autorisée ou sa durée de vie maximale.                                                       | Augmentez les limites de durée du profil.                                                                                 |
| **Échec de la restauration**           | OwnSand n’a pas pu restaurer la session de développement en pause.                                                                                       | Créez une nouvelle session.                                                                                               |
| **Membre retiré**                      | Le propriétaire de la session de développement a quitté l’organisation.                                                                                  | —                                                                                                                         |

Lorsqu’un exécuteur ne démarre pas, SandRun supprime le bac à sable et replace la demande à sa position initiale dans la file d’attente. Après la troisième tentative infructueuse, la demande prend fin.

## États d’un exécuteur

| État                     | Signification                                                                                                                            |
| ------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------- |
| **Création en cours**    | OwnSand est en train de créer le bac à sable. SandRun attend au maximum 30 minutes.                                                      |
| **Préparation en cours** | SandRun est en train d’installer le programme de l’exécuteur ou de créer l’espace de travail d’une session de développement.             |
| **Préchauffé**           | L’exécuteur est prêt et n’a aucun travail à effectuer.                                                                                   |
| **En attente de tâches** | Le programme de l’exécuteur est connecté et attend sa tâche ou sa session.                                                               |
| **Occupé**               | L’exécuteur traite une demande.                                                                                                          |
| **Suppression en cours** | SandRun est en train de supprimer le bac à sable. Si l’appareil est hors ligne, SandRun reprend la suppression dès qu’il est disponible. |
| **Supprimé**             | Le bac à sable a été supprimé.                                                                                                           |
| **Échec**                | Le démarrage a échoué ou le bac à sable s’est arrêté sans que SandRun l’ait demandé.                                                     |

Motifs de fin d’un exécuteur :

| Motif de fin                      | Cause                                                                                                                                                                                                                                                         |
| --------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Travail terminé**               | La tâche ou la session est terminée.                                                                                                                                                                                                                          |
| **Excédentaire**                  | Le pool comptait plus d’exécuteurs en attente que de tâches en attente, par exemple après l’annulation d’un workflow.                                                                                                                                         |
| **Exécuteur préchauffé récupéré** | SandRun avait besoin des ressources d’un exécuteur préchauffé.                                                                                                                                                                                                |
| **Supprimé par l’utilisateur**    | Un propriétaire ou un administrateur a supprimé l’exécuteur, ou un utilisateur a supprimé la session de développement.                                                                                                                                        |
| **Échec du démarrage**            | Le bac à sable ou le programme de l’exécuteur n’a pas pu démarrer.                                                                                                                                                                                            |
| **Bac à sable arrêté**            | OwnSand a arrêté le bac à sable. Le texte entre parenthèses indique le motif dans OwnSand : `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (le bac à sable ne se trouve plus sur l’appareil), `CREATE_FAILED` ou `RESTORE_FAILED`. |
| **Nettoyage**                     | SandRun a supprimé l’exécuteur parce que son profil, son intégration, sa liaison ou sa demande n’existe plus.                                                                                                                                                 |

## Annuler une demande

Les propriétaires et les administrateurs peuvent annuler une demande à l’état **En file d’attente**. Ouvrez **Demandes**, sélectionnez **Annuler** sur la ligne de la demande, puis confirmez avec **Annuler la demande**.

- **Tâche GitHub :** la tâche reste dans la file d’attente de GitHub jusqu’à ce que GitHub y mette fin au bout de 24 heures. Annulez également le workflow dans GitHub.
- **Session d’agent :** SandRun rend la session au fournisseur et ne reprend pas la même demande.
- **Session de développement :** la session prend fin. Son propriétaire peut également la supprimer avec `sandrun session delete`.

Vous ne pouvez pas annuler une demande qui a déjà démarré. À la place, annulez la tâche dans GitHub, arrêtez la session auprès du fournisseur, supprimez la session de développement ou supprimez l’exécuteur.

## Supprimer un exécuteur

Les propriétaires et les administrateurs peuvent supprimer un exécuteur sur la page **Exécuteurs**. Le travail en cours sur cet exécuteur s’arrête immédiatement et tous ses fichiers sont perdus. Utilisez cette option lorsqu’une tâche ne répond plus. Si vous supprimez un exécuteur préchauffé, SandRun en crée un nouveau.

## Parc d’appareils

La section **Parc d’appareils** de la page **Vue d’ensemble** affiche les quantités de vCPU, de mémoire et d’espace disque utilisées et autorisées pour chaque appareil, ainsi que le nombre d’exécuteurs SandRun par état. Les ressources utilisées incluent celles de tous les bacs à sable de l’organisation OwnSand. Si la limite de vCPU dépasse le nombre de vCPU, l’appareil utilise la surallocation. Vous pouvez modifier les limites dans la [console OwnSand](https://ownsand.delino.io).

## Étapes suivantes

- [Profils d’exécuteur](/fr/guide/sandrun/profiles)
- [Dépannage](/fr/guide/sandrun/troubleshooting)
