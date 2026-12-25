# Organisations et accès

Une organisation regroupe des appareils, des bacs à sable, des instantanés, des membres et des clés API. Les membres et les clés API d’une organisation ne peuvent pas voir les autres organisations. Vous pouvez être membre de plusieurs organisations.

## Rôles {#roles}

| Action                                                                                     | Propriétaire | Administrateur | Membre | Clé API |
| ------------------------------------------------------------------------------------------ | ------------ | -------------- | ------ | ------- |
| Créer, utiliser, suspendre et supprimer des bacs à sable                                   | Oui          | Oui            | Oui    | Oui     |
| Créer, exporter et supprimer des instantanés et des modèles                                | Oui          | Oui            | Oui    | Oui     |
| Consulter les appareils et la politique de gestion des versions de l’agent                 | Oui          | Oui            | Oui    | Oui     |
| Consulter l’état de la facturation                                                         | Oui          | Oui            | Oui    | Oui     |
| Consulter l’organisation et ses membres                                                    | Oui          | Oui            | Oui    | Non     |
| Créer des jetons d’inscription, définir les limites des appareils et retirer des appareils | Oui          | Oui            | Non    | Non     |
| Modifier la politique de gestion des versions de l’agent                                   | Oui          | Oui            | Non    | Non     |
| Créer et révoquer des clés API                                                             | Oui          | Oui            | Non    | Non     |
| Inviter et retirer des membres, modifier les rôles                                         | Oui          | Oui            | Non    | Non     |
| Consulter le solde et la consommation                                                      | Oui          | Oui            | Non    | Non     |
| Associer et dissocier un compte de facturation                                             | Oui          | Non            | Non    | Non     |
| Transférer la propriété, supprimer l’organisation                                          | Oui          | Non            | Non    | Non     |

Une organisation a un seul propriétaire. Un administrateur ne peut pas retirer le propriétaire ni modifier son rôle.

Les bacs à sable, les instantanés et les modèles appartiennent à l’organisation, et non à la personne qui les a créés. Chaque membre peut les utiliser et les supprimer. Si les membres ne doivent pas voir les bacs à sable des autres, utilisez des organisations distinctes.

## Inviter un membre {#invite}

1. Dans la console, ouvrez **Membres**.
2. Dans **Invitations**, sélectionnez **Inviter une personne**, choisissez le rôle, puis sélectionnez **Créer un lien**.
3. Copiez le lien et envoyez-le à la personne. La console ne l’affiche qu’une seule fois.
4. La personne ouvre le lien, se connecte et sélectionne **Accepter l’invitation**.

Un lien est à usage unique et reste valide pendant 7 jours. OwnSand n’envoie pas d’e-mail et ne vérifie pas l’identité de la personne qui utilise le lien. Envoyez-le donc par un canal privé. Pour l’annuler, sélectionnez **Révoquer** dans la liste des invitations en attente.

## Modifier le rôle d’un membre ou le retirer {#members}

Dans **Membres**, un propriétaire ou un administrateur peut modifier le rôle dans la liste ou sélectionner **Retirer**. Vous pouvez quitter une organisation en sélectionnant **Quitter l’organisation**. Le propriétaire doit d’abord transférer la propriété.

Lorsque vous retirez un membre :

- la personne perd immédiatement l’accès à l’organisation. Les connexions ouvertes aux bacs à sable sont interrompues ;
- les invitations en attente envoyées par cette personne sont révoquées ;
- les bacs à sable de cette personne continuent de fonctionner ;
- les clés API et les jetons d’inscription créés par cette personne restent valides. Révoquez les clés dont elle a connaissance.

## Clés API {#api-keys}

Les programmes, les tâches d’intégration continue et l’interface en ligne de commande utilisent une clé API. Une clé appartient à l’organisation, et non à une personne. Elle permet d’utiliser les appareils, les bacs à sable, les instantanés et les modèles. Elle ne permet pas de gérer les membres, les appareils ni les autres clés.

1. Dans la console, ouvrez **Clés API**, puis sélectionnez **Créer une clé API**.
2. Saisissez un nom qui indique quel programme utilise la clé, puis sélectionnez **Créer la clé**.
3. Copiez la clé. Elle commence par `osk_`. La console ne l’affiche qu’une seule fois.
4. Enregistrez-la dans le gestionnaire de secrets du programme et fournissez-la via la variable `OWNSAND_API_KEY`.

Une clé n’a pas de date d’expiration et ses autorisations ne peuvent pas être restreintes. Utilisez une clé par programme pour pouvoir en remplacer une sans avoir à remplacer les autres.

Pour remplacer une clé :

1. Créez une clé et fournissez-la au programme.
2. Vérifiez que le programme fonctionne avec la nouvelle clé.
3. Sélectionnez **Révoquer** à côté de l’ancienne clé, puis confirmez. Les programmes qui utilisent l’ancienne clé cessent immédiatement de fonctionner.

Vous ne pouvez pas restaurer une clé révoquée.

## Paramètres de l’organisation {#settings}

| Onglet dans **Paramètres**      | Contenu                                                                                                                               |
| ------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| **Général et politique**        | Identifiant de l’organisation, votre rôle et [politique de gestion des versions de l’agent](/fr/guide/ownsand/manage-devices#updates) |
| **Facturation et consommation** | Compte de facturation, solde et consommation du mois. Réservé aux propriétaires et aux administrateurs                                |
| **Zone de danger**              | Transfert de la propriété et suppression de l’organisation. Réservé au propriétaire                                                   |

### Transférer la propriété

Le nouveau propriétaire doit déjà être membre de l’organisation. Dans **Zone de danger**, choisissez le membre dans **Nouveau propriétaire**, puis sélectionnez **Transférer**. Vous devenez administrateur.

**Avertissement :** Le transfert dissocie le compte de facturation. L’organisation reste bloquée jusqu’à ce que le nouveau propriétaire associe un compte de facturation. Si aucun compte n’est associé au bout de 3 jours, OwnSand suspend les bacs à sable en cours d’exécution.

### Supprimer l’organisation

Dans **Zone de danger**, sélectionnez **Supprimer l’organisation**. Cette action met fin à tous les bacs à sable, retire tous les appareils, toutes les clés API et tous les membres, et supprime les instantanés exportés. Elle est irréversible. Les frais de consommation impayés restent à la charge du compte de facturation.

## Événements d’audit {#audit}

OwnSand enregistre les modifications apportées aux membres, aux invitations, aux appareils, aux jetons d’inscription, aux clés API et aux politiques, ainsi que le démarrage et l’arrêt des bacs à sable. Ces enregistrements sont conservés pendant 90 jours. Ils ne contiennent ni commandes, ni sorties, ni fichiers, ni étiquettes. Cette version ne propose aucune page, commande ou API permettant de les consulter.

## Étapes suivantes

- [Sécurité et données](/fr/guide/ownsand/security) : comment OwnSand stocke les identifiants d’accès.
- [Comptes et facturation](/fr/guide/accounts-billing) : comptes de facturation et tarifs.
