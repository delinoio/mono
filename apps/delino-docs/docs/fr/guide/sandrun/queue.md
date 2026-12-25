# File d’attente et runners

SandRun dispose d’une file d’attente par organisation. Les tâches GitHub, les sessions d’agent et les sessions de développement partagent cette file. Cette page explique l’ordre de traitement dans la file d’attente, les états des travaux et les raisons de leur fin.

## Où consulter les travaux

| Page de la console            | Contenu                                                                                                                                                 |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Vue d’ensemble**            | Les requêtes en attente dans l’ordre de la file, les runners par état et les ressources de chaque appareil. La page se met à jour automatiquement.      |
| **Requêtes**                  | Toutes les requêtes, avec des filtres par type, profil de runner et état. Sélectionnez **Afficher les requêtes terminées** pour consulter l’historique. |
| **Runners**                   | Tous les runners et leurs appareils respectifs. Sélectionnez **Afficher les runners terminés** pour consulter l’historique.                             |
| **Sessions de développement** | Les sessions de développement de tous les membres                                                                                                       |

SandRun conserve les requêtes et les runners terminés pendant au moins 30 jours.

## Ordre de traitement dans la file d’attente

1. SandRun démarre d’abord la requête dont la priorité est la plus élevée. À priorité égale, la requête la plus ancienne passe en premier. La priorité est définie par le profil de runner.
2. Si un runner préchauffé du profil est prêt, il est attribué à la requête.
3. Sinon, SandRun demande un nouveau bac à sable à OwnSand. OwnSand sélectionne un appareil qui prend en charge le système invité et dispose de suffisamment de vCPU, de mémoire et d’espace disque libres.
4. Si aucun appareil ne dispose de suffisamment de ressources libres, la requête reste en attente. SandRun supprime un runner préchauffé d’un autre profil, s’il en existe un, pour libérer des ressources.
5. SandRun passe à la requête suivante. Une requête peu gourmande en ressources peut démarrer avant une requête plus exigeante pour laquelle les ressources disponibles ne suffisent pas.

SandRun n’interrompt jamais un travail en cours pour traiter une autre requête. Il réessaie lorsqu’un runner se termine et au moins toutes les 15 secondes.

Une requête exigeante en ressources peut attendre longtemps si des requêtes moins gourmandes utilisent les ressources libres. Attribuez-lui une priorité plus élevée ou réservez-lui un appareil en définissant des limites dans OwnSand.

## États d’une requête

| État           | Signification                                                                                                                                       |
| -------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| **En attente** | La requête attend un runner. Une tâche GitHub reste dans cet état jusqu’à ce que GitHub l’attribue à un runner.                                     |
| **Démarrage**  | Une session d’agent ou de développement dispose d’un bac à sable que SandRun prépare.                                                               |
| **En cours**   | La tâche ou la session est en cours d’exécution.                                                                                                    |
| **Terminée**   | Le travail est terminé. SandRun n’indique pas si une tâche GitHub a réussi.                                                                         |
| **Annulée**    | La requête a pris fin avant son démarrage à la suite d’une action d’un utilisateur ou de la source du travail, ou de la suppression d’un paramètre. |
| **Expirée**    | La durée maximale d’attente dans la file a été dépassée.                                                                                            |
| **Échec**      | Le runner n’a pas pu démarrer ou a été perdu.                                                                                                       |

## Motifs de fin d’une requête

| Motif de fin                          | Cause                                                                                                                                                    | Mesure à prendre                                                                                                          |
| ------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| **Terminée normalement**              | La tâche ou la session s’est terminée normalement.                                                                                                       | —                                                                                                                         |
| **Annulée par la source**             | GitHub ou le fournisseur a annulé le travail avant son démarrage.                                                                                        | —                                                                                                                         |
| **Annulée par un utilisateur**        | Un propriétaire, un administrateur ou le propriétaire de la session de développement l’a annulée.                                                        | —                                                                                                                         |
| **Durée maximale d’attente atteinte** | Aucun appareil n’a disposé de suffisamment de ressources libres à temps.                                                                                 | Augmentez la durée maximale d’attente ou la priorité, ou ajoutez des ressources.                                          |
| **Aucun appareil admissible**         | Aucun appareil ne peut exécuter le profil, même lorsqu’il est inactif.                                                                                   | Comparez le système invité, l’image et les ressources du profil aux caractéristiques de vos appareils et à leurs limites. |
| **Échec du démarrage du runner**      | Trois tentatives de démarrage d’un runner ont échoué.                                                                                                    | Testez l’image. Consultez [Images de runners](/fr/guide/sandrun/images).                                                  |
| **Runner perdu**                      | Le bac à sable s’est arrêté ou le programme de l’agent s’est arrêté sur une erreur. Cela inclut les sessions d’agent qui atteignent une limite de durée. | Examinez le **Motif de fin** du runner. Augmentez la durée de vie (TTL) maximale si le motif est une limite de durée.     |
| **Profil supprimé**                   | Quelqu’un a supprimé le profil de runner.                                                                                                                | Recréez le profil et relancez le travail.                                                                                 |
| **Intégration supprimée**             | Quelqu’un a supprimé la liaison avec OwnSand ou l’installation GitHub, ou GitHub a suspendu l’application.                                               | Rétablissez la connexion et relancez le travail.                                                                          |
| **Session supprimée**                 | Quelqu’un a supprimé la session de développement ou son runner.                                                                                          | —                                                                                                                         |
| **TTL de la session expirée**         | La session de développement a atteint sa TTL d’inactivité ou sa TTL maximale.                                                                            | Augmentez les limites de durée du profil.                                                                                 |
| **Membre retiré**                     | Le propriétaire de la session de développement a quitté l’organisation.                                                                                  | —                                                                                                                         |

Lorsque le démarrage d’un runner échoue, SandRun supprime le bac à sable et replace la requête à sa position initiale dans la file d’attente. Après la troisième tentative infructueuse, la requête prend fin.

## États d’un runner

| État                      | Signification                                                                                                           |
| ------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| **Création**              | OwnSand crée le bac à sable. SandRun attend au maximum 30 minutes.                                                      |
| **Préparation**           | SandRun installe le programme du runner ou crée l’espace de travail d’une session de développement.                     |
| **Préchauffé**            | Le runner est prêt et n’a aucun travail à effectuer.                                                                    |
| **En attente de travail** | Le programme du runner est connecté et attend sa tâche ou sa session.                                                   |
| **Occupé**                | Le runner traite une requête.                                                                                           |
| **Suppression**           | SandRun supprime le bac à sable. Si l’appareil est hors ligne, SandRun reprend la suppression dès qu’il est disponible. |
| **Supprimé**              | Le bac à sable a été supprimé.                                                                                          |
| **Échec**                 | Le démarrage a échoué ou le bac à sable s’est arrêté sans que SandRun l’ait demandé.                                    |

Motifs de fin d’un runner :

| Motif de fin                                   | Cause                                                                                                                                                                                                                                       |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Travail terminé**                            | La tâche ou la session est terminée.                                                                                                                                                                                                        |
| **Excédent**                                   | Le pool comptait plus de runners en attente que de tâches en attente, par exemple après l’annulation d’un workflow.                                                                                                                         |
| **Ressources du runner préchauffé récupérées** | SandRun avait besoin des ressources d’un runner préchauffé.                                                                                                                                                                                 |
| **Supprimé par un utilisateur**                | Un propriétaire ou un administrateur a supprimé le runner, ou un utilisateur a supprimé la session de développement.                                                                                                                        |
| **Échec du démarrage**                         | Le bac à sable ou le programme du runner n’a pas pu démarrer.                                                                                                                                                                               |
| **Bac à sable arrêté**                         | OwnSand a arrêté le bac à sable. Le texte entre parenthèses indique le motif dans OwnSand : `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (le bac à sable ne se trouve plus sur l’appareil) ou `CREATE_FAILED`. |
| **Nettoyage**                                  | SandRun a supprimé le runner parce que son profil, son intégration, sa liaison ou sa requête n’existe plus.                                                                                                                                 |

## Annuler une requête

Les propriétaires et les administrateurs peuvent annuler une requête à l’état **En attente**. Ouvrez **Requêtes**, sélectionnez **Annuler** sur la ligne de la requête, puis confirmez avec **Annuler la requête**.

- **Tâche GitHub :** la tâche reste dans la file d’attente de GitHub jusqu’à ce que GitHub y mette fin au bout de 24 heures. Annulez également le workflow dans GitHub.
- **Session d’agent :** SandRun rend la session au fournisseur et ne reprend pas la même requête.
- **Session de développement :** la session prend fin. Son propriétaire peut également la supprimer avec `sandrun session delete`.

Vous ne pouvez pas annuler une requête qui a déjà démarré. Annulez la tâche dans GitHub, arrêtez la session auprès du fournisseur, supprimez la session de développement ou supprimez le runner.

## Supprimer un runner

Les propriétaires et les administrateurs peuvent supprimer un runner sur la page **Runners**. Le travail en cours sur ce runner s’arrête immédiatement et tous ses fichiers sont perdus. Utilisez cette option lorsqu’une tâche ne répond plus. Si vous supprimez un runner préchauffé, SandRun en crée un nouveau.

## Pool d’appareils

La section **Pool d’appareils** de la page **Vue d’ensemble** affiche les quantités de vCPU, de mémoire et d’espace disque utilisées et autorisées pour chaque appareil, ainsi que le nombre de runners SandRun par état. Les ressources utilisées incluent celles de tous les bacs à sable de l’organisation OwnSand. Si la limite de vCPU dépasse le nombre de vCPU, l’appareil utilise la surallocation. Vous pouvez modifier les limites dans la [console OwnSand](https://ownsand.delino.io).

## Étapes suivantes

- [Profils de runners](/fr/guide/sandrun/profiles)
- [Dépannage](/fr/guide/sandrun/troubleshooting)
