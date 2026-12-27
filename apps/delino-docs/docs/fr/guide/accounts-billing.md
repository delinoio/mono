# Comptes et facturation

Vous utilisez un seul compte Delino pour tous les services hébergés de Delino, et vous gérez vos comptes de facturation, votre crédit et vos factures dans [Delino Accounts](https://accounts.delino.io). Aujourd’hui, OwnSand est le seul service qui facture l’utilisation.

## Concepts

- Un seul compte Delino vous identifie dans [Delino Console](https://console.delino.io) et [Delino Accounts](https://accounts.delino.io).
- Une organisation a une liste de membres commune aux produits. OwnSand gère les appareils et les bacs à sable. SandRun gère les profils de runner et les intégrations.
- Un **compte de facturation** dispose d’un crédit prépayé et de ses propres membres. Il couvre les frais des organisations OwnSand qui lui sont associées. 1 USD hors taxes correspond à 1 000 crédits.
- Le **crédit** est une somme que vous payez d’avance. L’utilisation des organisations associées en est déduite.

Les comptes de facturation ont leurs propres membres et rôles. Invitez le membre de l’équipe au compte pour qu’il puisse le consulter.

Un compte de facturation peut couvrir les frais de plusieurs organisations, mais chaque organisation est associée à un seul compte de facturation au maximum.

## Ce qui est payant

| Produit                      | Frais facturés par Delino                                                                                                          |
| ---------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                      | Trafic relayé, stockage des instantanés exportés et appels d’API. Voir [Tarifs et utilisation](/fr/guide/accounts-billing/prices). |
| SandRun                      | Aucun dans cette version. OwnSand applique ses tarifs habituels aux bacs à sable et aux appels d’API de SandRun.                   |
| Delino Gateway, auto-hébergé | Aucun. Aucun compte de facturation n’est nécessaire.                                                                               |

Le compte de facturation nécessite un abonnement de 10 $ par mois. Chaque paiement ajoute jusqu’à 10 000 crédits : vous pouvez donc utiliser le montant de l’abonnement pour couvrir vos frais d’utilisation. Il n’existe ni offre gratuite ni période d’essai.

Les prix s’entendent hors taxes. Polar est le vendeur légal (Merchant of Record) : il traite les paiements, ajoute les taxes et émet les factures.

## Configurer la facturation {#set-up-billing}

Vous devez disposer d’un compte Delino. Pour associer une organisation à un compte de facturation, vous devez être propriétaire de l’organisation OwnSand et propriétaire ou administrateur du compte de facturation.

1. Connectez-vous à [Delino Accounts](https://accounts.delino.io) et ouvrez **Facturation**.
2. Sélectionnez **Créer un compte de facturation**, saisissez un nom et sélectionnez **Créer**. La page du nouveau compte de facturation s’ouvre, et vous en êtes le propriétaire.
3. Dans **Vue d’ensemble**, sélectionnez **S’abonner**. Finalisez le paiement sur la page de paiement de Polar.
4. Attendez que l’abonnement affiche le statut **Actif**. La page se met à jour lorsque Polar confirme le paiement. Le crédit apparaît dans **Solde**, parfois peu après la mise à jour du statut.
5. Dans la [console OwnSand](https://console.delino.io/products/ownsand), ouvrez l’organisation, puis **Paramètres** et **Facturation et consommation**. Les liens des produits ouvrent votre organisation personnelle. Pour travailler en équipe, sélectionnez d’abord son organisation dans Delino Console, puis ouvrez le produit depuis cette organisation.
6. Sélectionnez **Associer un compte de facturation**, choisissez le compte de facturation et sélectionnez **Associer**.

La page **Facturation et consommation** affiche désormais le statut **Actif**, le nom du compte de facturation et le solde. Dans Delino Accounts, l’organisation apparaît dans **Organisations**.

Si l’organisation affiche le message **Cette organisation est bloquée**, le compte de facturation n’a pas d’abonnement actif ou n’a plus de crédit. Voir [Lorsque le crédit est épuisé](/fr/guide/accounts-billing/non-payment).

## Modifier ou supprimer l’association

Une organisation déjà associée à un compte de facturation ne peut pas être associée à un autre compte. Pour changer de compte de facturation :

1. Dans la console OwnSand, ouvrez **Paramètres**, puis **Facturation et consommation**.
2. Sélectionnez **Dissocier le compte de facturation** et confirmez. OwnSand bloque immédiatement l’organisation.
3. Sélectionnez **Associer un compte de facturation** et choisissez le nouveau compte de facturation. Si celui-ci dispose d’un abonnement actif et de crédit, OwnSand débloque l’organisation.

Les frais d’utilisation antérieurs au changement restent à la charge de l’ancien compte de facturation.

Le transfert de propriété de l’organisation supprime également l’association. Le nouveau propriétaire doit associer un compte de facturation dont il est propriétaire ou administrateur.

## Pages de cette section

| Tâche                                                                                       | Page                                                                                  |
| ------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Se connecter, changer de langue                                                             | [Compte Delino](/fr/guide/accounts-billing/account)                                   |
| Inviter des personnes, modifier les rôles, transférer ou supprimer un compte de facturation | [Membres et rôles](/fr/guide/accounts-billing/members)                                |
| Souscrire ou résilier un abonnement, ajouter du crédit, ouvrir une facture                  | [Abonnement et crédit](/fr/guide/accounts-billing/credit)                             |
| Estimer un coût, consulter l’utilisation mensuelle                                          | [Tarifs et utilisation](/fr/guide/accounts-billing/prices)                            |
| Savoir ce qui s’arrête lorsque le crédit est épuisé et comment rétablir le service          | [Lorsque le crédit est épuisé](/fr/guide/accounts-billing/non-payment)                |
| Trouver la cause d’un message d’erreur                                                      | [Résolution des problèmes de facturation](/fr/guide/accounts-billing/troubleshooting) |
