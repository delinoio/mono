# Membres et rôles

Un compte de facturation a un seul propriétaire et peut avoir d’autres membres. Ses membres sont indépendants de ceux des organisations dont il prend en charge les frais.

## Créer un compte de facturation

1. Dans [Delino Accounts](https://accounts.delino.io), ouvrez **Facturation** et sélectionnez **Créer un compte de facturation**.
2. Saisissez un nom de 1 à 100 caractères. Le nom n’a pas besoin d’être unique.
3. Sélectionnez **Créer**.

Vous devenez propriétaire du compte. Un nouveau compte de facturation ne dispose d’aucun crédit et ne peut pas couvrir les frais d’utilisation tant que vous n’avez pas [souscrit l’abonnement](/fr/guide/accounts-billing/credit#start). Vous pouvez créer plusieurs comptes de facturation, mais chacun doit avoir son propre abonnement.

Les propriétaires et les administrateurs peuvent modifier le nom dans **Paramètres**.

## Rôles {#roles}

| Action                                                                                                       | Propriétaire | Administrateur | Lecteur |
| ------------------------------------------------------------------------------------------------------------ | ------------ | -------------- | ------- |
| Consulter le solde, le crédit, le registre, l’utilisation, l’abonnement, les paramètres et les organisations | Oui          | Oui            | Oui     |
| Voir les membres                                                                                             | Oui          | Oui            | Oui     |
| Ouvrir les factures                                                                                          | Oui          | Oui            | Non     |
| Souscrire, résilier et reprendre l’abonnement                                                                | Oui          | Oui            | Non     |
| Ajouter du crédit et modifier la recharge automatique et l’alerte de solde faible                            | Oui          | Oui            | Non     |
| Associer une organisation dont on est propriétaire                                                           | Oui          | Oui            | Non     |
| Modifier le nom                                                                                              | Oui          | Oui            | Non     |
| Inviter des personnes, modifier les rôles et retirer des administrateurs et des lecteurs                     | Oui          | Oui            | Non     |
| Quitter le compte de facturation                                                                             | Non          | Oui            | Oui     |
| Transférer la propriété                                                                                      | Oui          | Non            | Non     |
| Supprimer le compte de facturation                                                                           | Oui          | Non            | Non     |

Les propriétaires et les administrateurs reçoivent également les [e-mails de facturation](/fr/guide/accounts-billing/credit#emails).

## Inviter une personne {#invite}

1. Ouvrez le compte de facturation, puis **Membres**.
2. Sélectionnez **Inviter par e-mail**.
3. Saisissez l’adresse e-mail. Il doit s’agir de l’adresse e-mail principale du compte Delino que la personne utilisera.
4. Choisissez le rôle **Lecteur** ou **Administrateur**, puis sélectionnez **Envoyer l’invitation**.

La personne reçoit un e-mail contenant un lien. L’invitation apparaît dans **Invitations en attente** jusqu’à ce qu’elle soit acceptée.

- Le lien est à usage unique et expire au bout de 7 jours.
- Une adresse e-mail ne peut avoir qu’une seule invitation en attente par compte de facturation.
- Vous pouvez créer au maximum 30 invitations en 24 heures. Une même adresse e-mail peut recevoir au maximum 5 invitations en 24 heures. Ces limites s’appliquent aux invitations de tous les comptes de facturation, y compris celles que vous avez révoquées.

Pour annuler une invitation, sélectionnez **Révoquer** à côté de celle-ci. Pour envoyer un nouveau lien à la même personne, révoquez d’abord l’invitation en attente.

## Accepter une invitation {#accept}

1. Ouvrez le lien dans l’e-mail d’invitation.
2. Sélectionnez **Se connecter pour accepter**, puis connectez-vous avec l’adresse e-mail à laquelle l’invitation a été envoyée.
3. Sélectionnez **Accepter l’invitation**.

Le compte de facturation s’ouvre. Si vous vous êtes connecté avec un compte associé à une autre adresse e-mail, déconnectez-vous, ouvrez à nouveau le lien et utilisez le bon compte.

## Modifier un rôle ou retirer un membre

Dans **Membres**, les propriétaires et les administrateurs peuvent sélectionner **Administrateur** ou **Lecteur** pour chacun des autres membres. La modification prend effet immédiatement. Pour retirer une personne, sélectionnez **Retirer**, puis **Retirer le membre**.

Le retrait d’un membre (y compris lorsqu’il quitte le compte) ou le changement du rôle d’un administrateur en **Lecteur** révoque également les invitations en attente et non expirées de ce membre dans le compte de facturation. Une promotion ultérieure ne restaure pas les invitations révoquées.

Les changements apportés à la liste des membres n’ont aucune incidence sur les organisations associées. Elles restent associées, même si la personne qui les a associées quitte le compte.

Personne ne peut modifier le rôle du propriétaire ni le retirer du compte.

## Quitter un compte de facturation {#leave}

Les administrateurs et les lecteurs peuvent sélectionner **Quitter le compte de facturation** dans **Membres**. Vous perdez immédiatement l’accès au compte, mais un propriétaire ou un administrateur peut vous inviter à nouveau. Le propriétaire doit transférer la propriété du compte avant de le quitter.

## Transférer la propriété {#transfer}

1. Si le nouveau propriétaire n’est pas encore membre, invitez-le.
2. Dans **Membres**, sélectionnez **Nommer comme propriétaire** à côté de la personne, puis **Transférer la propriété**.

La personne devient immédiatement propriétaire et vous devenez administrateur. Seul le nouveau propriétaire peut vous rendre la propriété du compte.

## Supprimer un compte de facturation {#delete}

**Avertissement :** La suppression est irréversible. L’abonnement prend fin immédiatement et Delino ne rembourse pas le crédit restant.

Seul le propriétaire peut supprimer un compte de facturation. Toutes les conditions suivantes doivent être remplies :

- La dette du compte est inférieure à 0,01 USD (10 crédits).
- Aucune organisation n’est associée au compte. Dans **Organisations**, saisissez le slug de chaque organisation et sélectionnez **Dissocier les services**. OwnSand bloque toute organisation sans compte de facturation.
- Aucune recharge n’est en attente de confirmation de paiement.

Pour supprimer le compte de facturation, ouvrez **Paramètres**, sélectionnez **Supprimer le compte de facturation** et confirmez. Tous les membres perdent l’accès au compte et les invitations en attente cessent de fonctionner. Téléchargez les factures dont vous avez besoin avant de supprimer le compte de facturation, car ses pages ne seront plus accessibles après la suppression.

## Étapes suivantes

- [Souscrire l’abonnement](/fr/guide/accounts-billing/credit#start).
- [Associer une organisation](/fr/guide/accounts-billing#set-up-billing).
