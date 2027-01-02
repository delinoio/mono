# Organisations et accès

Une organisation regroupe des appareils, des bacs à sable, des instantanés, des membres et des clés API. Les membres et les clés API d’une organisation ne peuvent pas voir les autres organisations. Vous pouvez être membre de plusieurs organisations.

## Rôles {#roles}

Le propriétaire administre tous les produits. Les autres personnes, y compris les administrateurs de l’organisation, ne peuvent utiliser OwnSand que si le propriétaire leur accorde un accès sous **Paramètres** → **Autorisations** dans Delino Console. Le propriétaire choisit **Administrateur** ou **Membre**. Le tableau ci-dessous désigne ces rôles.

| Action                                                                                                | Propriétaire | Administrateur | Membre | Clé API |
| ----------------------------------------------------------------------------------------------------- | ------------ | -------------- | ------ | ------- |
| Créer, utiliser, mettre en pause et supprimer des bacs à sable                                        | Oui          | Oui            | Oui    | Oui     |
| Gérer les pools préchauffés                                                                           | Oui          | Oui            | Oui    | Oui     |
| Créer, exporter et supprimer des instantanés et des modèles                                           | Oui          | Oui            | Oui    | Oui     |
| Consulter les appareils et la politique de gestion des versions de l’agent                            | Oui          | Oui            | Oui    | Oui     |
| Consulter l’état de la facturation                                                                    | Oui          | Oui            | Oui    | Oui     |
| Consulter l’organisation et ses membres                                                               | Oui          | Oui            | Oui    | Non     |
| Ajouter et retirer des appareils, créer des jetons d’inscription et définir les limites des appareils | Oui          | Oui            | Non    | Non     |
| Modifier la politique de gestion des versions de l’agent                                              | Oui          | Oui            | Non    | Non     |
| Créer et révoquer des clés API de l’organisation                                                      | Oui          | Oui            | Non    | Non     |
| Créer et révoquer ses propres clés API personnelles                                                   | Oui          | Oui            | Oui    | Non     |
| Consulter le solde et la consommation                                                                 | Oui          | Oui            | Non    | Non     |
| Associer un compte de facturation                                                                     | Oui          | Non            | Non    | Non     |
| Transférer la propriété, supprimer l’organisation                                                     | Oui          | Non            | Non    | Non     |

Les bacs à sable, les instantanés et les modèles appartiennent à l’organisation, et non à la personne qui les a créés. Toute personne ayant accès à OwnSand, ainsi que toute clé API, peut les utiliser et les supprimer. Font exception les bacs à sable que [SandRun](/fr/guide/sandrun) crée pour ses exécuteurs et ses sessions de développement : seul SandRun peut y accéder. Si les membres ne doivent pas voir les bacs à sable des autres, utilisez des organisations distinctes.

## Inviter un membre {#invite}

Dans **Paramètres** → **Membres**, le propriétaire ou un administrateur de l’équipe saisit l’adresse e-mail de la personne et partage le lien d’invitation. Le destinataire doit se connecter avec cette adresse principale vérifiée et accepter sous 7 jours.

## Modifier le rôle d’un membre ou le retirer {#members}

Gérez les membres de l’équipe dans [Delino Console](https://console.delino.io) sous **Paramètres** → **Membres**. Seul le propriétaire peut nommer des administrateurs ou transférer la propriété. Un administrateur peut retirer des membres ordinaires.

Lorsque vous retirez un membre :

- la personne perd immédiatement l’accès à l’organisation, et ses connexions ouvertes aux bacs à sable sont interrompues peu après ;
- les invitations en attente envoyées par cette personne sont révoquées ;
- les bacs à sable OwnSand ordinaires de cette personne continuent de fonctionner (les bacs à sable créés pour SandCrew sont supprimés lorsque leur propriétaire perd l’accès) ;
- les clés API personnelles et les jetons d’inscription inutilisés de cette personne cessent de fonctionner ;
- les clés API de l’organisation créées par cette personne restent valides. Révoquez les clés dont elle a connaissance.

## Clés API {#api-keys}

Les programmes, les tâches CI et la CLI utilisent une clé API. Il en existe deux types :

- Une **clé de l’organisation** appartient à l’organisation. Les propriétaires et les administrateurs gèrent ces clés. Elle reste valide après le départ de la personne qui l’a créée.
- Une **clé personnelle** vous appartient. Toute personne ayant accès à OwnSand peut créer et révoquer les siennes. Elle ne fonctionne que tant que vous disposez de cet accès, et OwnSand la révoque lorsque vous quittez l’organisation.

Les deux types permettent d’utiliser les bacs à sable, les instantanés et les modèles, et de consulter les appareils. Ils ne permettent pas de gérer les membres, les appareils ni les autres clés.

1. Dans la console, ouvrez **Clés API**. Les propriétaires et les administrateurs voient d’abord les clés de l’organisation et peuvent sélectionner **Clés API personnelles** pour gérer les leurs. Les membres ne voient que leurs clés personnelles.
2. Sélectionnez **Créer une clé API**.
3. Saisissez un nom qui indique quel programme utilise la clé, puis sélectionnez **Créer la clé**.
4. Copiez la clé. Elle commence par `osk_`. La console ne l’affiche qu’une seule fois.
5. Enregistrez-la dans le gestionnaire de secrets du programme et fournissez-la via la variable `OWNSAND_API_KEY`.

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

Sous **Paramètres** → **Membres**, le propriétaire peut transférer l’équipe à un autre membre. L’ancien propriétaire devient administrateur de l’organisation et perd l’accès aux produits jusqu’à ce que le nouveau propriétaire le lui accorde de nouveau sous **Paramètres** → **Autorisations**.

**Avertissement :** Avant de transférer ou de supprimer une équipe, dissociez le compte de facturation dans Delino Accounts : ouvrez **Organisations** dans le compte de facturation, saisissez le slug de l’organisation et sélectionnez **Dissocier les services**. L’organisation reste bloquée jusqu’à ce que le nouveau propriétaire associe un compte de facturation. Si un compte de facturation est de nouveau dissocié moins de 30 jours après la dernière dissociation, l’organisation est immédiatement suspendue. Dans les autres cas, une organisation à jour de ses paiements dispose de 72 heures avant la suspension. Lorsqu’OwnSand suspend l’organisation, il met en pause les bacs à sable en cours d’exécution et refuse les commandes et les transferts de fichiers.

### Supprimer l’organisation

Seul le propriétaire peut supprimer l’équipe sous **Paramètres** → **Membres**. Cette action supprime définitivement l’accès à l’organisation pour tous les produits. Vous ne pouvez pas supprimer une organisation personnelle séparément.

## Événements d’audit {#audit}

OwnSand enregistre les modifications apportées aux appareils, aux jetons d’inscription, aux clés API et aux politiques, ainsi que le démarrage et l’arrêt des bacs à sable. Ces enregistrements sont conservés pendant 90 jours. Ils ne contiennent ni commandes, ni sorties, ni fichiers, ni étiquettes. Vous ne pouvez pas consulter les événements d’audit dans la console, la CLI ni l’API dans cette version.

## Étapes suivantes

- [Sécurité et données](/fr/guide/ownsand/security) : comment OwnSand stocke les identifiants d’accès.
- [Comptes et facturation](/fr/guide/accounts-billing) : comptes de facturation et tarifs.
