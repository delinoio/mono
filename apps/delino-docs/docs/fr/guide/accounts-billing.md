# Comptes et facturation

Vous utilisez un seul compte Delino pour tous les services hébergés de Delino et vous gérez vos comptes de facturation, vos crédits et vos factures dans [Delino Accounts](https://accounts.delino.io). À ce jour, OwnSand est le seul service qui facture l’utilisation.

## Concepts

- Un compte Delino unique vous identifie dans [Delino Console](https://console.delino.io) et [Delino Accounts](https://accounts.delino.io).
- Une organisation dispose d’une liste de membres commune à tous les produits. OwnSand gère les appareils et les bacs à sable. SandRun gère les profils d’exécuteurs et les intégrations.
- Un **compte de facturation** contient des crédits prépayés (1 USD permet d’acheter 1 000 crédits) et dispose de ses propres membres. Il couvre les frais des organisations OwnSand qui lui sont associées.
- Le **crédit** correspond à l’argent que vous versez à l’avance. L’utilisation des services par les organisations associées réduit ce crédit.

Un compte de facturation dispose de ses propres membres et rôles, distincts de ceux des organisations. Les membres de votre équipe ne peuvent voir le compte de facturation qu’une fois que vous les y avez invités.

Un compte de facturation peut couvrir les frais de plusieurs organisations, mais chaque organisation ne peut avoir qu’un seul compte de facturation au maximum.

## Ce qui est payant

| Produit                      | Frais facturés par Delino                                                                                                                                                             |
| ---------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                      | Trafic relayé, stockage des instantanés exportés et appels API. Consultez la page [Tarifs et utilisation](/fr/guide/accounts-billing/prices).                                         |
| SandRun                      | Aucuns frais dans cette version. OwnSand applique ses tarifs habituels aux bacs à sable et aux appels API de SandRun.                                                                 |
| SandCrew et SandFlow         | Le travail effectué sur vos appareils est comptabilisé dans l’utilisation d’OwnSand. Le travail des agents peut également entraîner des frais auprès de votre fournisseur de modèles. |
| Gateway Cloud                | Aucuns frais facturés par Delino pendant la [phase de préversion](/fr/guide/gateway/cloud). Vous payez directement les fournisseurs.                                                  |
| Delino Gateway, auto-hébergé | Aucuns frais. Aucun compte de facturation n’est nécessaire.                                                                                                                           |

[DeliDev](/fr/guide/delidev) utilise les services de l’organisation sélectionnée. La [configuration d’un ordinateur pour Lino](/fr/guide/lino/computer) utilise également OwnSand. Vérifiez l’organisation sélectionnée avant de commencer à travailler. Vous n’avez pas besoin d’un compte de facturation distinct pour chaque application.

Un compte de facturation nécessite un abonnement de 10 $ par mois. Chaque paiement ajoute jusqu’à 10 000 crédits, ce qui vous permet de consacrer le montant de l’abonnement à l’utilisation des services. Il n’existe ni offre gratuite ni période d’essai.

Les tarifs s’entendent hors taxes. Polar est le vendeur officiel. Il traite les paiements, ajoute les taxes et émet les factures.

## Configurer la facturation {#set-up-billing}

Vous avez besoin d’un compte Delino. Pour associer une organisation à un compte de facturation, vous devez être propriétaire de l’organisation OwnSand et propriétaire ou administrateur du compte de facturation.

1. Connectez-vous à [Delino Accounts](https://accounts.delino.io) et ouvrez **Facturation**.
2. Sélectionnez **Créer un compte de facturation**, saisissez un nom et sélectionnez **Créer**. La page du nouveau compte de facturation s’ouvre et vous en êtes propriétaire.
3. Dans **Vue d’ensemble**, sélectionnez **Souscrire un abonnement**. Finalisez le paiement sur la page de paiement de Polar.
4. Attendez que l’abonnement affiche le statut **Actif**. La page se met à jour lorsque Polar confirme le paiement. Le crédit apparaît dans **Solde**, parfois peu après le changement de statut.
5. Dans la [console OwnSand](https://console.delino.io/products/ownsand), ouvrez l’organisation, puis **Paramètres** et enfin **Facturation et utilisation**. Les liens vers les produits ouvrent votre organisation personnelle. Pour travailler avec une équipe, sélectionnez d’abord son organisation dans Delino Console, puis ouvrez le produit depuis cette organisation.
6. Sélectionnez **Associer un compte de facturation**, choisissez le compte de facturation et sélectionnez **Associer**.

La page **Facturation et utilisation** affiche désormais le statut **Actif**, le nom du compte de facturation et le solde. Dans Delino Accounts, l’organisation apparaît dans **Organisations**.

Si le message **Cette organisation est bloquée** s’affiche, le compte de facturation n’a pas d’abonnement actif ou n’a plus de crédit. Consultez la page [Lorsque le crédit est épuisé](/fr/guide/accounts-billing/non-payment).

## Modifier ou supprimer l’association

Une organisation déjà associée à un compte de facturation ne peut pas être associée à un autre. Pour changer de compte de facturation :

1. Dans la console OwnSand, ouvrez **Paramètres**, puis **Facturation et utilisation**.
2. Sélectionnez **Dissocier le compte de facturation** et confirmez. OwnSand bloque immédiatement l’organisation.
3. Sélectionnez **Associer un compte de facturation** et choisissez le nouveau compte de facturation. Si ce compte dispose d’un abonnement actif et de crédit, OwnSand débloque l’organisation.

L’utilisation antérieure au changement reste imputée à l’ancien compte de facturation.

Le transfert de propriété de l’organisation supprime également l’association. Le nouveau propriétaire doit associer un compte de facturation dont il est propriétaire ou administrateur.

## Pages de cette section

| Tâche                                                                                     | Page                                                                                  |
| ----------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Se connecter, changer de langue                                                           | [Compte Delino](/fr/guide/accounts-billing/account)                                   |
| Inviter des membres, modifier les rôles, transférer ou supprimer un compte de facturation | [Membres et rôles](/fr/guide/accounts-billing/members)                                |
| Souscrire ou résilier l’abonnement, ajouter du crédit, ouvrir une facture                 | [Abonnement et crédit](/fr/guide/accounts-billing/credit)                             |
| Estimer un coût, consulter l’utilisation mensuelle                                        | [Tarifs et utilisation](/fr/guide/accounts-billing/prices)                            |
| Découvrir ce qui s’arrête lorsque le crédit est épuisé et comment rétablir les services   | [Lorsque le crédit est épuisé](/fr/guide/accounts-billing/non-payment)                |
| Trouver la cause d’un message d’erreur                                                    | [Résolution des problèmes de facturation](/fr/guide/accounts-billing/troubleshooting) |
