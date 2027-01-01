# Comptes et facturation

Vous utilisez un seul compte Delino pour tous les services hébergés de Delino et vous gérez vos comptes de facturation, votre crédit et vos factures dans [Delino Accounts](https://accounts.delino.io).

## Concepts

- Un compte Delino unique vous identifie dans [Delino Console](https://console.delino.io) et [Delino Accounts](https://accounts.delino.io).
- Une organisation dispose d’une liste de membres commune à tous les produits. OwnSand gère les appareils et les bacs à sable. SandRun gère les profils d’exécuteurs et les intégrations.
- Un **compte de facturation** contient des crédits prépayés (1 USD donne droit à 1 000 crédits) et possède ses propres membres. Il prend en charge les frais des organisations que vous lui associez.
- Le **crédit** correspond à l’argent que vous versez à l’avance. L’utilisation des services par les organisations associées réduit ce crédit.

Un compte de facturation dispose de ses propres membres et rôles, distincts de ceux des organisations. Les membres de votre équipe ne peuvent voir le compte de facturation qu’une fois que vous les y avez invités.

Un compte de facturation peut couvrir plusieurs organisations. Chaque organisation associe OwnSand, SandRun, SandFlow et Gateway Cloud à un seul compte.

## Ce qui est payant

| Produit                            | Frais facturés par Delino                                                                                                                                                                                                                                  |
| ---------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                            | Trafic relayé, stockage des instantanés exportés et appels API. Consultez la page [Tarifs et utilisation](/fr/guide/accounts-billing/prices).                                                                                                              |
| SandRun                            | 5 crédits par tâche CI qui démarre sur un exécuteur SandRun. Les frais OwnSand sont facturés séparément.                                                                                                                                                   |
| SandCrew et SandFlow               | 1 crédit par étape SandFlow exécutée avec succès (commande, agent, message de suivi, provisionnement de bac à sable, exécution dans un bac à sable ou instantané). Des frais OwnSand et des frais du fournisseur de modèles peuvent également s’appliquer. |
| Gateway Cloud                      | 0,1 crédit par [requête adressée à un modèle](/fr/guide/gateway/cloud) qui aboutit. Vous payez directement les fournisseurs.                                                                                                                               |
| Historique des exécutions SandFlow | 30 crédits par Gio et par mois pour les exécutions réussies et annulées archivées dans R2.                                                                                                                                                                 |
| Delino Gateway, auto-hébergé       | Aucuns frais. Aucun compte de facturation n’est nécessaire.                                                                                                                                                                                                |

[DeliDev](/fr/guide/delidev) utilise les services de l’organisation sélectionnée. La [configuration d’un ordinateur pour Lino](/fr/guide/lino/computer) utilise également OwnSand. Vérifiez l’organisation sélectionnée avant de commencer à travailler. Vous n’avez pas besoin d’un compte de facturation distinct pour chaque application.

Un compte de facturation nécessite un abonnement de 10 $ par mois. Chaque paiement ajoute jusqu’à 10 000 crédits, ce qui vous permet de consacrer le montant de l’abonnement à l’utilisation des services. Il n’existe ni offre gratuite ni période d’essai.

Les tarifs s’entendent hors taxes. Paddle est le vendeur officiel. Il traite les paiements, ajoute les taxes et émet les factures.

## Configurer la facturation {#set-up-billing}

Vous devez disposer d’un compte Delino. Pour associer une organisation, vous devez être propriétaire de l’organisation et propriétaire ou administrateur du compte de facturation.

1. Connectez-vous à [Delino Accounts](https://accounts.delino.io) et ouvrez **Facturation**.
2. Sélectionnez **Créer un compte de facturation**, saisissez un nom et sélectionnez **Créer**. La page du nouveau compte de facturation s’ouvre et vous en êtes propriétaire.
3. Dans **Vue d’ensemble**, sélectionnez **S’abonner**. Finalisez le paiement sur la page de paiement de Paddle.
4. Attendez que l’abonnement affiche le statut **Actif**. La page se met à jour lorsque Paddle confirme le paiement. Le crédit apparaît dans **Solde**, parfois peu après le changement de statut.
5. Pour OwnSand, SandRun, SandFlow et Gateway Cloud, ouvrez **Organisations** dans le compte de facturation. Saisissez le slug de l’organisation et sélectionnez **Associer les services**. Cette opération associe les quatre services en même temps. Pour lancer de nouvelles tâches payantes, vous devez disposer d’un abonnement actif et de crédit.

Si seuls certains services sont associés, répétez l’étape 5 pour ajouter les autres. Si un autre compte paie un service, demandez d’abord à son propriétaire ou à un administrateur de le dissocier.

Dans la [console OwnSand](https://console.delino.io/products/ownsand), ouvrez l’organisation, puis **Paramètres** et enfin **Facturation et consommation**. Les liens vers les produits ouvrent votre organisation personnelle. Pour travailler avec une équipe, sélectionnez d’abord son organisation dans Delino Console, puis ouvrez le produit depuis cette organisation.

La page **Facturation et consommation** affiche désormais le statut **Actif**, le nom du compte de facturation et le solde. Dans Delino Accounts, l’organisation apparaît dans **Organisations**.

Si le message **Cette organisation est bloquée** s’affiche, le compte de facturation n’a pas d’abonnement actif ou n’a plus de crédit. Consultez la page [Lorsque le crédit est épuisé](/fr/guide/accounts-billing/non-payment).

## Modifier ou supprimer l’association {#change-link}

Pour OwnSand, SandRun, SandFlow et Gateway Cloud, ouvrez **Organisations** dans Delino Accounts. Saisissez le slug de l’organisation et sélectionnez **Dissocier les services** avant de transférer ou de supprimer une équipe. Pour changer de compte payeur, associez les services depuis le nouveau compte de facturation.

Le propriétaire ou un administrateur du compte de facturation peut dissocier l’organisation. Cette action supprime toutes ses associations à ce compte.

OwnSand bloque immédiatement l’organisation. Si un compte de facturation est de nouveau dissocié moins de 30 jours après la dernière dissociation, l’organisation est immédiatement suspendue. Dans les autres cas, une organisation à jour de ses paiements dispose de 72 heures avant la suspension.

L’utilisation antérieure au changement reste imputée à l’ancien compte de facturation.

Le nouveau propriétaire doit associer un compte de facturation dont il est propriétaire ou administrateur.

## Pages de cette section

| Tâche                                                                                     | Page                                                                                  |
| ----------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Se connecter, changer de langue                                                           | [Compte Delino](/fr/guide/accounts-billing/account)                                   |
| Inviter des membres, modifier les rôles, transférer ou supprimer un compte de facturation | [Membres et rôles](/fr/guide/accounts-billing/members)                                |
| Souscrire ou résilier l’abonnement, ajouter du crédit, ouvrir une facture                 | [Abonnement et crédit](/fr/guide/accounts-billing/credit)                             |
| Estimer un coût, consulter l’utilisation mensuelle                                        | [Tarifs et utilisation](/fr/guide/accounts-billing/prices)                            |
| Découvrir ce qui s’arrête lorsque le crédit est épuisé et comment rétablir les services   | [Lorsque le crédit est épuisé](/fr/guide/accounts-billing/non-payment)                |
| Trouver la cause d’un message d’erreur                                                    | [Résolution des problèmes de facturation](/fr/guide/accounts-billing/troubleshooting) |
