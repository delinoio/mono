# Organisation

Une organisation a une liste de membres commune aux produits. OwnSand gère les appareils et les bacs à sable, et SandRun gère les profils d’exécuteur et les intégrations. SandRun utilise les appareils OwnSand de la même organisation : vous n’avez donc pas à lui fournir de clé API OwnSand.

## Rôles

La gestion des membres, le transfert de propriété et la suppression de l’organisation sont des actions au niveau de l’organisation dans [Delino Console](https://console.delino.io).

| Action                                                                                                                      | Propriétaire         | Administrateur       | Membre                          |
| --------------------------------------------------------------------------------------------------------------------------- | -------------------- | -------------------- | ------------------------------- |
| Consulter les membres, les profils, les intégrations, les demandes, les exécuteurs, les appareils et les événements d’audit | Oui                  | Oui                  | Oui                             |
| Créer des sessions de développement et des clés API personnelles                                                            | Oui                  | Oui                  | Oui                             |
| Exécuter des commandes et copier des fichiers dans une session de développement                                             | Ses propres sessions | Ses propres sessions | Ses propres sessions            |
| Mettre en pause et reprendre une session de développement                                                                   | Ses propres sessions | Ses propres sessions | Ses propres sessions            |
| Supprimer une session de développement                                                                                      | Toutes               | Toutes               | Ses propres sessions uniquement |
| Annuler des demandes et supprimer des exécuteurs                                                                            | Oui                  | Oui                  | Non                             |
| Modifier les profils d’exécuteur                                                                                            | Oui                  | Oui                  | Non                             |
| Gérer les installations GitHub                                                                                              | Oui                  | Oui                  | Non                             |
| Modifier la limite de sessions de développement                                                                             | Oui                  | Oui                  | Non                             |
| Transférer la propriété et supprimer l’organisation                                                                         | Oui                  | Non                  | Non                             |

Le propriétaire administre tous les produits. Dans **Paramètres** → **Autorisations**, il accorde aux autres membres, y compris aux administrateurs de l’organisation, un accès par produit.

## Inviter un membre

Dans **Paramètres** → **Membres**, le propriétaire ou un administrateur de l’équipe saisit l’adresse e-mail du membre et partage le lien d’invitation. Le destinataire doit se connecter avec cette adresse principale vérifiée et accepter sous 7 jours.

## Modifier un rôle ou supprimer un membre

Gérez les membres de l’équipe dans [Delino Console](https://console.delino.io) sous **Paramètres** → **Membres**. Seul le propriétaire peut nommer des administrateurs ou transférer la propriété. Un administrateur peut retirer des membres ordinaires.

Lorsqu’une personne quitte l’organisation ou en est supprimée, SandRun effectue immédiatement les opérations suivantes :

- Il révoque les clés API personnelles de cette personne dans l’organisation.
- Il met fin aux sessions de développement de cette personne et supprime leurs bacs à sable.

Les autres travaux, les profils d’exécuteur et les intégrations sont conservés.

Le propriétaire ne peut pas quitter l’organisation ni en être supprimé. Transférez d’abord la propriété.

## Clés API personnelles

Une clé API personnelle permet à un programme, par exemple la [CLI](/fr/guide/sandrun/cli) ou le [serveur MCP](/fr/guide/sandrun/mcp), d’utiliser des sessions de développement en votre nom. Elle fonctionne uniquement pour les sessions de développement d’une seule organisation. Elle ne permet pas de lire ni de modifier d’autres données.

1. Ouvrez **Clés API** et sélectionnez **Créer une clé API**.
2. Saisissez un nom de 64 caractères maximum, par exemple le nom de l’ordinateur.
3. Dans **Expire après**, sélectionnez 30 jours, 90 jours, 365 jours ou **Jamais**. La valeur par défaut est de 90 jours.
4. Sélectionnez **Créer la clé**, puis copiez la clé. La console ne l’affiche qu’une seule fois.

Vous ne voyez que vos propres clés. Un administrateur ne peut ni consulter ni révoquer les clés des autres membres, mais supprimer un membre révoque toutes ses clés. La liste indique la date de dernière utilisation de chaque clé.

Pour remplacer une clé, créez-en une nouvelle, configurez vos programmes pour l’utiliser, puis sélectionnez **Révoquer** pour l’ancienne clé. Les programmes ne peuvent pas utiliser une clé révoquée.

## Limiter le nombre de sessions de développement par utilisateur

Par défaut, un membre peut créer autant de sessions de développement qu’il le souhaite. Pour définir une limite, ouvrez **Paramètres**, saisissez un nombre dans **Limite par utilisateur** et sélectionnez **Enregistrer la limite**. La limite prend en compte toutes les sessions qui ne sont pas terminées, y compris celles en file d’attente ou en pause. Abaisser la limite ne met pas fin aux sessions existantes. Pour supprimer la limite, effacez le contenu du champ et enregistrez.

## Événements d’audit

La page **Événements d’audit** affiche les modifications apportées à l’organisation, des plus récentes aux plus anciennes. Tous les membres peuvent les consulter. SandRun les conserve pendant 90 jours. Chaque événement indique l’heure, l’action, son auteur, la cible et, le cas échéant, l’utilisateur concerné. Si l’action a été effectuée avec une clé API, l’événement indique également la clé utilisée. Lorsqu’un autre service Delino, comme SandCrew ou SandFlow, a agi au nom de la personne, l’événement indique également l’identifiant client de ce service.

SandRun enregistre les actions suivantes :

- les modifications des paramètres et des installations GitHub
- les modifications des profils d’exécuteur
- les demandes annulées et les exécuteurs supprimés par un utilisateur
- la création et la révocation de clés API personnelles
- la création, la mise en pause, la reprise et la suppression de sessions de développement

SandRun n’enregistre pas les commandes ni les transferts de fichiers des sessions de développement. Les événements d’audit ne contiennent jamais d’identifiants d’accès, de commandes, de sorties ni de fichiers.

## Transférer la propriété

Sous **Paramètres** → **Membres**, le propriétaire peut transférer l’équipe à un autre membre. L’ancien propriétaire devient administrateur de l’organisation. Vérifiez les accès aux produits après le transfert.

## Supprimer l’organisation

Seul le propriétaire peut supprimer l’équipe sous **Paramètres** → **Membres**. Cette action supprime définitivement l’accès à l’organisation pour tous les produits. Vous ne pouvez pas supprimer une organisation personnelle séparément.

Dans chaque organisation GitHub, désinstallez l’application GitHub SandRun. SandRun ne peut pas la désinstaller.

## Étapes suivantes

- [Sécurité et données](/fr/guide/sandrun/security)
- [Utiliser les appareils OwnSand](/fr/guide/sandrun/ownsand-link)
