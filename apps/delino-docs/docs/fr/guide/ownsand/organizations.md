# Organisations et accès

Une organisation regroupe des appareils, des bacs à sable, des instantanés, des membres et des clés API. Les membres et les clés API d’une organisation ne peuvent pas voir les autres organisations. Vous pouvez être membre de plusieurs organisations.

## Rôles {#roles}

| Action                                                                                     | Propriétaire | Administrateur | Membre | Clé API |
| ------------------------------------------------------------------------------------------ | ------------ | -------------- | ------ | ------- |
| Créer, utiliser, mettre en pause et supprimer des bacs à sable                             | Oui          | Oui            | Oui    | Oui     |
| Créer, exporter et supprimer des instantanés et des modèles                                | Oui          | Oui            | Oui    | Oui     |
| Consulter les appareils et la politique de gestion des versions de l’agent                 | Oui          | Oui            | Oui    | Oui     |
| Consulter l’état de la facturation                                                         | Oui          | Oui            | Oui    | Oui     |
| Consulter l’organisation et ses membres                                                    | Oui          | Oui            | Oui    | Non     |
| Créer des jetons d’inscription, définir les limites des appareils et retirer des appareils | Oui          | Oui            | Non    | Non     |
| Modifier la politique de gestion des versions de l’agent                                   | Oui          | Oui            | Non    | Non     |
| Créer et révoquer des clés API                                                             | Oui          | Oui            | Non    | Non     |
| Consulter le solde et la consommation                                                      | Oui          | Oui            | Non    | Non     |
| Associer et dissocier un compte de facturation                                             | Oui          | Non            | Non    | Non     |
| Transférer la propriété, supprimer l’organisation                                          | Oui          | Non            | Non    | Non     |

Le propriétaire administre tous les produits. Dans **Paramètres** → **Autorisations**, il accorde aux autres membres, y compris aux administrateurs de l’organisation, un accès par produit.

Les bacs à sable, les instantanés et les modèles appartiennent à l’organisation, et non à la personne qui les a créés. Chaque membre peut les utiliser et les supprimer. Si les membres ne doivent pas voir les bacs à sable des autres, utilisez des organisations distinctes.

## Inviter un membre {#invite}

Dans **Paramètres** → **Membres**, le propriétaire ou un administrateur de l’équipe saisit l’adresse e-mail du membre et partage le lien d’invitation. Le destinataire doit se connecter avec cette adresse principale vérifiée et accepter sous 7 jours.

## Modifier le rôle d’un membre ou le retirer {#members}

Gérez les membres de l’équipe dans [Delino Console](https://console.delino.io) sous **Paramètres** → **Membres**. Seul le propriétaire peut nommer des administrateurs ou transférer la propriété. Un administrateur peut retirer des membres ordinaires.

Lorsque vous retirez un membre :

- la personne perd immédiatement l’accès à l’organisation. Les connexions ouvertes aux bacs à sable sont interrompues ;
- les invitations en attente envoyées par cette personne sont révoquées ;
- les bacs à sable de cette personne continuent de fonctionner ;
- les clés API et les jetons d’inscription créés par cette personne restent valides. Révoquez les clés dont elle a connaissance.

## Clés API {#api-keys}

Les programmes, les tâches CI et la CLI utilisent une clé API. Une clé appartient à l’organisation, et non à une personne. Elle permet d’utiliser les appareils, les bacs à sable, les instantanés et les modèles. Elle ne permet pas de gérer les membres, les appareils ni les autres clés.

1. Dans la console, ouvrez **Clés API**, puis sélectionnez **Créer une clé API**.
2. Saisissez un nom qui indique quel programme utilise la clé, puis sélectionnez **Créer la clé**.
3. Copiez la clé. Elle commence par `osk_`. La console ne l’affiche qu’une seule fois.
4. Enregistrez-la dans le gestionnaire de secrets du programme et fournissez-la via la variable `OWNSAND_API_KEY`.

Une clé n’expire pas et ses autorisations ne peuvent pas être restreintes. Utilisez une clé distincte pour chaque programme, afin de pouvoir en remplacer une sans affecter les autres programmes.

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

### Transférer la propriété

Sous **Paramètres** → **Membres**, le propriétaire peut transférer l’équipe à un autre membre. L’ancien propriétaire devient administrateur de l’organisation. Vérifiez les accès aux produits après le transfert.

**Avertissement :** Le transfert de la propriété dissocie le compte de facturation. L’organisation reste bloquée jusqu’à ce que le nouveau propriétaire associe un compte de facturation. Si aucun compte n’est associé au bout de 3 jours, OwnSand met en pause les bacs à sable en cours d’exécution.

### Supprimer l’organisation

Seul le propriétaire peut supprimer l’équipe sous **Paramètres** → **Membres**. Cette action supprime définitivement l’accès à l’organisation pour tous les produits. Vous ne pouvez pas supprimer une organisation personnelle séparément.

## Événements d’audit {#audit}

OwnSand enregistre les modifications apportées aux membres, aux invitations, aux appareils, aux jetons d’inscription, aux clés API et aux politiques, ainsi que le démarrage et l’arrêt des bacs à sable. Ces enregistrements sont conservés pendant 90 jours. Ils ne contiennent ni commandes, ni sorties, ni fichiers, ni étiquettes. Cette version ne propose aucune page, commande ou API permettant de les consulter.

## Étapes suivantes

- [Sécurité et données](/fr/guide/ownsand/security) : comment OwnSand stocke les identifiants d’accès.
- [Comptes et facturation](/fr/guide/accounts-billing) : comptes de facturation et tarifs.
