# Organisation

Une organisation dans SandRun possède ses propres membres, clés, paramètres et historique. Vous les gérez dans la [console SandRun](https://sandrun.delino.io).

## Rôles

| Action                                                                                                                      | Propriétaire         | Administrateur       | Membre                          |
| --------------------------------------------------------------------------------------------------------------------------- | -------------------- | -------------------- | ------------------------------- |
| Consulter les membres, les profils, les intégrations, les demandes, les exécuteurs, les appareils et les événements d’audit | Oui                  | Oui                  | Oui                             |
| Créer des sessions de développement et des clés API personnelles                                                            | Oui                  | Oui                  | Oui                             |
| Exécuter des commandes et copier des fichiers dans une session de développement                                             | Ses propres sessions | Ses propres sessions | Ses propres sessions            |
| Mettre en pause et reprendre une session de développement                                                                   | Ses propres sessions | Ses propres sessions | Ses propres sessions            |
| Supprimer une session de développement                                                                                      | Toutes               | Toutes               | Ses propres sessions uniquement |
| Annuler des demandes et supprimer des exécuteurs                                                                            | Oui                  | Oui                  | Non                             |
| Modifier les profils d’exécuteur                                                                                            | Oui                  | Oui                  | Non                             |
| Modifier la liaison avec OwnSand, les installations GitHub et les intégrations d’agents                                     | Oui                  | Oui                  | Non                             |
| Inviter et supprimer des membres et modifier les rôles                                                                      | Oui                  | Oui                  | Non                             |
| Modifier la limite de sessions de développement                                                                             | Oui                  | Oui                  | Non                             |
| Transférer la propriété et supprimer l’organisation                                                                         | Oui                  | Non                  | Non                             |

Chaque organisation a exactement un propriétaire. Le rôle dans OwnSand n’a aucune incidence sur le rôle dans SandRun.

Personne ne peut consulter un identifiant d’accès enregistré. La console indique uniquement quand il a été défini.

## Inviter un membre

1. Ouvrez **Membres** et sélectionnez **Inviter une personne**.
2. Sélectionnez le **Rôle** : **Administrateur** ou **Membre**. Sélectionnez **Créer le lien**.
3. Copiez le lien et envoyez-le à la personne. La console ne l’affiche qu’une seule fois.

Le lien est valable pour une seule personne et expire au bout de 7 jours. La personne ouvre le lien, se connecte avec un compte Delino et sélectionne **Rejoindre l’organisation**. SandRun n’envoie aucun e-mail.

Pour annuler une invitation, sélectionnez **Révoquer** dans la liste des invitations en attente. SandRun révoque également les invitations en attente émises par une personne qui quitte l’organisation ou qui n’est plus administrateur ni propriétaire.

## Modifier un rôle ou supprimer un membre

Sur la page **Membres**, sélectionnez un rôle dans la ligne du membre ou sélectionnez **Retirer**. Pour quitter vous-même l’organisation, sélectionnez **Quitter l’organisation**.

Lorsqu’une personne quitte l’organisation ou en est supprimée, SandRun effectue immédiatement les opérations suivantes :

- Il révoque les clés API personnelles et les invitations en attente de cette personne dans l’organisation.
- Il met fin aux sessions de développement de cette personne et supprime leurs bacs à sable.

Les profils d’exécuteur, les intégrations et les autres travaux ne sont pas affectés. Si la personne connaissait la clé API OwnSand ou un identifiant d’accès d’un fournisseur, remplacez la clé ou l’identifiant concerné.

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

La page **Événements d’audit** affiche les modifications apportées à l’organisation, des plus récentes aux plus anciennes. Tous les membres peuvent les consulter. SandRun les conserve pendant 90 jours. Chaque événement indique l’heure, l’action, son auteur, la cible et, le cas échéant, l’utilisateur concerné. Si l’action a été effectuée avec une clé API, l’événement indique également la clé utilisée.

SandRun enregistre les actions suivantes :

- la création et la suppression de l’organisation, le transfert de propriété et les modifications des paramètres
- les invitations, les adhésions de nouveaux membres, les changements de rôle et les suppressions de membres
- les modifications de la liaison avec OwnSand, des installations GitHub, des intégrations d’agents et des identifiants d’accès associés
- les modifications des profils d’exécuteur
- les demandes annulées et les exécuteurs supprimés par un utilisateur
- la création et la révocation de clés API personnelles
- la création et la suppression de sessions de développement

SandRun n’enregistre pas les commandes ni les transferts de fichiers des sessions de développement. Les événements d’audit ne contiennent jamais d’identifiants d’accès, de commandes, de sorties ni de fichiers.

## Transférer la propriété

1. Le nouveau propriétaire doit être membre de l’organisation.
2. Ouvrez **Paramètres**, sélectionnez la personne dans **Nouveau propriétaire**, puis sélectionnez **Transférer**.

Vous devenez administrateur. Seul le nouveau propriétaire peut vous rendre la propriété de l’organisation.

## Supprimer l’organisation

**Avertissement :** Cette action est irréversible. SandRun annule toutes les demandes en attente, supprime tous les exécuteurs et retire tous les membres, clés, intégrations et profils.

1. Ouvrez **Paramètres** et sélectionnez **Supprimer l’organisation**.
2. Dans chaque organisation GitHub, désinstallez l’application GitHub SandRun. SandRun ne peut pas la désinstaller.
3. Révoquez la clé API OwnSand dans la console OwnSand et les identifiants d’accès des fournisseurs auprès des fournisseurs concernés.

Si un appareil est hors ligne ou si un fournisseur ne répond pas, la suppression peut échouer, car SandRun doit d’abord supprimer les bacs à sable et rendre les sessions au fournisseur. Réessayez plus tard.

L’organisation OwnSand, ses appareils et ses modèles ne sont pas affectés.

## Étapes suivantes

- [Sécurité et données](/fr/guide/sandrun/security)
- [Liaison avec OwnSand](/fr/guide/sandrun/ownsand-link)
