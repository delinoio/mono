# File d’attente et exécuteurs

SandRun dispose d’une file d’attente par organisation. Les tâches GitHub et les sessions de développement partagent toutes la même file d’attente. Cette page explique l’ordre de traitement des demandes, les états des demandes et des exécuteurs, ainsi que les raisons pour lesquelles ils prennent fin.

## Où consulter les activités

Pour les sessions qu’un autre produit démarre pour votre compte, consultez les [sessions SandCrew](/fr/guide/sandcrew/sessions) ou les [exécutions SandFlow](/fr/guide/sandflow/runs). Ces sessions utilisent la même capacité des appareils, mais n’apparaissent ni dans la file d’attente de SandRun ni dans la liste des sessions de développement.

| Page de la console            | Contenu                                                                                                                                                   |
| ----------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Vue d’ensemble**            | Les demandes en attente dans l’ordre de la file, les exécuteurs par état et les ressources de chaque appareil. La page se met à jour automatiquement.     |
| **Demandes**                  | Toutes les demandes, avec des filtres par type, profil d’exécuteur et état. Sélectionnez **Afficher les demandes terminées** pour consulter l’historique. |
| **Exécuteurs**                | Tous les exécuteurs et leurs appareils respectifs. Sélectionnez **Afficher les exécuteurs arrêtés** pour consulter l’historique.                          |
| **Sessions de développement** | Les sessions de développement de tous les membres                                                                                                         |

SandRun conserve les demandes terminées et les exécuteurs arrêtés pendant au moins 30 jours.

## Ordre de traitement de la file d’attente

1. SandRun démarre en premier la demande dont la priorité est la plus élevée. À priorité égale, la demande la plus ancienne passe en premier. La priorité est définie dans le profil d’exécuteur.
2. Si le profil dispose d’un exécuteur préchauffé prêt à l’emploi, SandRun l’attribue à la demande.
3. Sinon, SandRun demande à OwnSand un nouveau bac à sable. OwnSand sélectionne un appareil qui prend en charge le système invité et dispose de suffisamment de vCPU, de mémoire et d’espace disque libres.
4. Si aucun appareil ne dispose de suffisamment de ressources libres, la demande reste en attente. SandRun supprime un exécuteur préchauffé d’un autre profil, s’il en existe un, pour libérer de la capacité.
5. SandRun passe ensuite à la demande suivante. Une demande peu gourmande en ressources peut donc démarrer avant une demande plus exigeante pour laquelle les ressources disponibles ne suffisent pas.

SandRun n’interrompt jamais une activité en cours pour traiter une autre demande. Il réessaie de traiter les demandes en attente chaque fois qu’un exécuteur s’arrête et au moins toutes les 15 secondes.

Une demande gourmande en ressources peut rester longtemps en attente si des demandes moins exigeantes utilisent la capacité disponible. Pour éviter cela, attribuez-lui une priorité plus élevée ou utilisez les limites d’OwnSand pour lui réserver un appareil.

## États d’une demande

| État                       | Signification                                                                                                                                                                                                         |
| -------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **En file d’attente**      | La demande attend un exécuteur. Une tâche GitHub reste dans cet état jusqu’à ce que GitHub l’attribue à un exécuteur.                                                                                                 |
| **Démarrage en cours**     | Une session de développement dispose d’un bac à sable que SandRun est en train de préparer.                                                                                                                           |
| **En cours d’exécution**   | La tâche ou la session est en cours d’exécution.                                                                                                                                                                      |
| **Mise en pause en cours** | SandRun met une session de développement en pause.                                                                                                                                                                    |
| **En pause**               | Le propriétaire a mis la session de développement en pause. Elle ne figure pas dans la file d’attente.                                                                                                                |
| **En attente de reprise**  | Le propriétaire a demandé la reprise de la session de développement. Elle attend dans la file que l’appareil qui héberge son bac à sable soit disponible.                                                             |
| **Reprise en cours**       | La session de développement reprend.                                                                                                                                                                                  |
| **Terminée**               | La tâche ou la session a pris fin. SandRun n’indique pas si une tâche GitHub a réussi.                                                                                                                                |
| **Annulée**                | La demande a pris fin avant son démarrage à la suite de l’intervention d’un utilisateur, d’une annulation à la source ou de la suppression d’un paramètre.                                                            |
| **Expirée**                | La demande a dépassé sa durée maximale d’attente dans la file. Une session de développement en attente de reprise n’expire pas. Lorsque la durée maximale d’attente est atteinte, elle repasse à l’état **En pause**. |
| **Échec**                  | L’exécuteur n’a pas pu démarrer ou a été perdu.                                                                                                                                                                       |

## Motifs de fin d’une demande

| Motif de fin                          | Cause                                                                                                     | Mesure à prendre                                                                                                           |
| ------------------------------------- | --------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| **Terminée normalement**              | La tâche ou la session s’est terminée normalement.                                                        | —                                                                                                                          |
| **Annulée à la source**               | GitHub a annulé la tâche avant son démarrage.                                                             | —                                                                                                                          |
| **Annulée par un utilisateur**        | Un propriétaire, un administrateur ou le propriétaire de la session de développement a annulé la demande. | —                                                                                                                          |
| **Durée maximale d’attente atteinte** | Aucun appareil n’a disposé de suffisamment de capacité libre dans le délai imparti.                       | Augmentez la durée maximale d’attente ou la priorité, ou ajoutez de la capacité.                                           |
| **Aucun appareil admissible**         | Aucun appareil ne peut exécuter le profil, même lorsqu’il est inactif.                                    | Comparez le système invité, l’image et les ressources du profil aux caractéristiques et aux limites de vos appareils.      |
| **Échec du démarrage de l’exécuteur** | Trois tentatives de démarrage d’un exécuteur ont échoué.                                                  | Testez l’image. Consultez la page [Images des exécuteurs](/fr/guide/sandrun/images).                                       |
| **Exécuteur perdu**                   | Le bac à sable s’est arrêté de manière inattendue.                                                        | Vérifiez le **Motif d’arrêt** de l’exécuteur. S’il s’agit d’une limite de temps, augmentez la durée de vie (TTL) maximale. |
| **Profil supprimé**                   | Quelqu’un a supprimé le profil d’exécuteur.                                                               | Recréez le profil et relancez la tâche ou la session.                                                                      |
| **Intégration supprimée**             | L’installation GitHub a été supprimée ou suspendue.                                                       | Reconnectez-la et relancez la tâche.                                                                                       |
| **Session supprimée**                 | Quelqu’un a supprimé la session de développement ou son exécuteur.                                        | —                                                                                                                          |
| **TTL de la session expiré**          | La session de développement a atteint sa limite d’inactivité ou sa durée de vie (TTL) maximale.           | Augmentez les limites de temps du profil.                                                                                  |
| **Échec de la restauration**          | OwnSand n’a pas pu restaurer la session de développement en pause.                                        | Créez une session.                                                                                                         |
| **Membre supprimé**                   | Le propriétaire de la session de développement a quitté l’organisation.                                   | —                                                                                                                          |

Lorsqu’un exécuteur ne parvient pas à démarrer, SandRun supprime le bac à sable et remet la demande dans la file d’attente à sa position initiale. Après le troisième échec, la demande prend fin.

## États d’un exécuteur

| État                      | Signification                                                                                                                      |
| ------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| **Création en cours**     | OwnSand crée le bac à sable. SandRun attend au maximum 30 minutes.                                                                 |
| **Préparation en cours**  | SandRun installe le programme de l’exécuteur ou crée l’espace de travail d’une session de développement.                           |
| **Préchauffé**            | L’exécuteur est prêt et n’a aucune activité en cours.                                                                              |
| **En attente de travail** | Le programme de l’exécuteur est connecté et attend sa tâche ou sa session.                                                         |
| **Occupé**                | L’exécuteur traite une demande.                                                                                                    |
| **Suppression en cours**  | SandRun supprime le bac à sable. Si l’appareil est hors ligne, SandRun reprend la suppression dès qu’il est de nouveau disponible. |
| **Supprimé**              | Le bac à sable a été supprimé.                                                                                                     |
| **Échec**                 | Le démarrage a échoué ou le bac à sable s’est arrêté sans que SandRun en ait fait la demande.                                      |

Motifs d’arrêt d’un exécuteur :

| Motif d’arrêt                                    | Cause                                                                                                                                                                                                                                                        |
| ------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **Travail terminé**                              | La tâche ou la session a pris fin.                                                                                                                                                                                                                           |
| **Excédent**                                     | Le groupe comptait plus d’exécuteurs en attente que de tâches en attente, par exemple après l’annulation d’un workflow.                                                                                                                                      |
| **Capacité de l’exécuteur préchauffé récupérée** | SandRun avait besoin de la capacité d’un exécuteur préchauffé.                                                                                                                                                                                               |
| **Supprimé par un utilisateur**                  | Un propriétaire ou un administrateur a supprimé l’exécuteur, ou un utilisateur a supprimé la session de développement.                                                                                                                                       |
| **Échec du démarrage**                           | Le bac à sable ou le programme de l’exécuteur n’a pas pu démarrer.                                                                                                                                                                                           |
| **Bac à sable arrêté**                           | OwnSand a arrêté le bac à sable. Le texte entre parenthèses indique le motif fourni par OwnSand : `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (l’appareil n’héberge plus le bac à sable), `CREATE_FAILED` ou `RESTORE_FAILED`. |
| **Nettoyage**                                    | SandRun a supprimé l’exécuteur parce que son profil, son intégration ou sa demande n’existe plus.                                                                                                                                                            |

## Annuler une demande

Les propriétaires et les administrateurs peuvent annuler une demande à l’état **En file d’attente**. Ouvrez la page **Demandes**, sélectionnez **Annuler** sur la ligne de la demande, puis confirmez en sélectionnant **Annuler la demande**.

- **Tâche GitHub :** la tâche reste dans la file d’attente de GitHub jusqu’à ce que GitHub y mette fin au bout de 24 heures. Annulez également le workflow dans GitHub.
- **Session de développement :** la session prend fin. Son propriétaire peut également la supprimer avec `delino sandrun session delete`.

Vous ne pouvez pas annuler une demande qui a déjà démarré. Annulez plutôt la tâche dans GitHub, supprimez la session de développement ou supprimez l’exécuteur.

## Supprimer un exécuteur

Les propriétaires et les administrateurs peuvent supprimer un exécuteur sur la page **Exécuteurs**. Toute activité sur cet exécuteur s’arrête immédiatement et tous ses fichiers sont perdus. Utilisez cette option lorsqu’une tâche ne répond plus. Si vous supprimez un exécuteur préchauffé, SandRun en crée un nouveau.

## Parc d’appareils

La section **Parc d’appareils** de la page **Vue d’ensemble** indique, pour chaque appareil, le nombre de vCPU, la quantité de mémoire et l’espace disque utilisés et autorisés, ainsi que le nombre d’exécuteurs SandRun par état. Les ressources utilisées incluent celles de tous les bacs à sable de l’organisation OwnSand. Si la limite de vCPU est supérieure au nombre de vCPU de l’appareil, celui-ci utilise la surallocation. Modifiez les limites dans la [console OwnSand](https://console.delino.io/products/ownsand).

## Étapes suivantes

- [Profils d’exécuteur](/fr/guide/sandrun/profiles)
- [Dépannage](/fr/guide/sandrun/troubleshooting)
