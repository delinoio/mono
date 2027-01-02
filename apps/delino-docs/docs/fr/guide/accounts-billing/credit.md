# Abonnement et crédit

Un compte de facturation règle les frais d’utilisation avec du crédit prépayé. L’abonnement mensuel ajoute du crédit, et vous pouvez en ajouter davantage avec des recharges. Vous gérez les deux dans [Delino Accounts](https://accounts.delino.io), en tant que propriétaire ou administrateur du compte de facturation.

| Achat                | Montant                                                | Crédit                              |
| -------------------- | ------------------------------------------------------ | ----------------------------------- |
| Abonnement           | 10 $ par mois                                          | Jusqu’à 10 000 crédits par paiement |
| Recharge             | De 25 $ à 10 000 $, au centime près                    | 25 000 – 10 000 000 crédits         |
| Recharge automatique | De 25 $ à 10 000 $, au centime près, à chaque recharge | 25 000 – 10 000 000 crédits         |

Les taxes s’ajoutent au montant et ne donnent pas droit à des crédits. 1 USD hors taxes correspond à 1 000 crédits. Le solde et les frais sont indiqués en crédits exacts avec trois décimales au maximum.

## Souscrire un abonnement {#start}

1. Ouvrez le compte de facturation, puis **Vue d’ensemble**.
2. Sélectionnez **S’abonner**.
3. Effectuez le paiement sur la page de paiement de Paddle. Paddle enregistre le moyen de paiement pour les prochains paiements et les recharges.

Le statut reste **En attente de paiement** jusqu’à ce que Paddle confirme le paiement, puis passe à **Actif**. Le crédit peut apparaître peu après le changement de statut. Si vous avez fermé la page de paiement avant de payer, sélectionnez **Reprendre le paiement**.

Le crédit accordé pour un paiement d’abonnement correspond au montant que vous avez payé, hors taxes et après déduction des remises, dans la limite de 10 000 crédits. Un paiement bénéficiant d’une remise de 100 % n’ajoute aucun crédit.

| Statut                     | Signification                                                             | Organisations associées                            |
| -------------------------- | ------------------------------------------------------------------------- | -------------------------------------------------- |
| **Aucun abonnement**       | Vous n’avez pas souscrit d’abonnement.                                    | Bloquées                                           |
| **En attente de paiement** | Le premier paiement n’est pas encore confirmé.                            | Bloquées                                           |
| **Actif**                  | L’abonnement est payé.                                                    | Fonctionnent si le solde est supérieur à 0 crédits |
| **Abonnement inactif**     | L’abonnement est suspendu ou un paiement de renouvellement est en retard. | Bloquées                                           |
| **Résilié**                | L’abonnement a pris fin. Vous pouvez en souscrire un nouveau.             | Bloquées                                           |

## Résilier ou reprendre l’abonnement {#cancel}

Pour résilier l’abonnement, sélectionnez **Résilier l’abonnement** dans **Vue d’ensemble**, puis confirmez. L’abonnement reste actif jusqu’à la fin de la période payée, et la page affiche la date de fin. Avant cette date, vous pouvez sélectionner **Reprendre l’abonnement** pour le conserver.

Après la date de fin, les organisations associées sont bloquées, même s’il reste du crédit sur le compte de facturation. Le crédit reste sur le compte de facturation jusqu’à son expiration. Vous pouvez de nouveau l’utiliser lorsque vous souscrivez un nouvel abonnement.

## Ajouter du crédit avec une recharge {#top-up}

Les recharges nécessitent un abonnement actif. Le montant de la recharge est débité du moyen de paiement de l’abonnement.

1. Dans **Vue d’ensemble**, sélectionnez **Recharger**.
2. 25 000 – 10 000 000 crédits. Saisissez un multiple de 10 crédits. Vérifiez le montant hors taxes.
3. Sélectionnez **Recharger** pour payer.

La page confirme que Paddle a accepté la recharge. Le crédit apparaît dans **Solde** lorsque Paddle confirme le paiement.

Les nouveaux comptes de facturation sont soumis à des limites de recharge réduites pendant les 14 jours suivant leur première attribution de crédit payante enregistrée. Ces limites s’appliquent également tant qu’une attribution de crédit enregistrée fait l’objet d’un litige ouvert ou d’une rétrofacturation non annulée : chaque recharge manuelle ou automatique est plafonnée à 100 000 crédits (100 $), et le total combiné des recharges manuelles et automatiques est plafonné à 200 000 crédits (200 $) par mois civil (UTC).

Si le résultat du paiement est inconnu, ouvrez de nouveau **Recharger** et sélectionnez **Réessayer la recharge**. Cette nouvelle tentative vérifie la même recharge sans vous débiter à nouveau. Vous pouvez réessayer pendant 24 heures tant que vous restez sur la page. Si le délai de 24 heures expire ou si une tentative indique que la recharge ne peut plus être réessayée, aucun nouveau débit n’a été lancé ; consultez **Factures** avant de sélectionner **Faire une autre recharge**, car une autre recharge crée un nouveau débit.

## Configurer la recharge automatique {#automatic-top-up}

La recharge automatique achète du crédit lorsque l’utilisation fait trop baisser le solde. Elle est désactivée par défaut.

1. Ouvrez les **Paramètres** du compte de facturation.
2. Activez la **Recharge automatique** et saisissez les valeurs suivantes : Saisissez un multiple de 10 crédits.

   | Paramètre                            | Limite                             | Effet                                                                                           |
   | ------------------------------------ | ---------------------------------- | ----------------------------------------------------------------------------------------------- |
   | **Seuil (crédits)**                  | Au moins 10 000 crédits            | Une recharge se déclenche lorsque des frais d’utilisation font passer le solde sous ce montant. |
   | **Montant de la recharge (crédits)** | 25 000 – 10 000 000 crédits        | Le crédit acheté à chaque recharge. Les taxes s’ajoutent à ce montant.                          |
   | **Plafond mensuel (crédits)**        | Au moins le montant de la recharge | Le montant maximal de toutes les recharges automatiques d’un mois civil (UTC), hors taxes.      |

3. Sélectionnez **Enregistrer**.

**Exemple :** Le seuil est de 20 000 crédits, le montant de la recharge de 50 000 crédits et le plafond de 150 000 crédits. Lorsque des frais d’utilisation font passer le solde de 20 100 crédits à 19 900 crédits, Delino achète 50 000 crédits et le solde passe à 69 900 crédits. Cela peut se produire trois fois par mois. Une quatrième recharge dépasserait le plafond : elle ne se déclenche donc pas, et le solde peut descendre à 0 crédits, voire en dessous.

- L’abonnement et les recharges manuelles ne comptent pas dans le paramètre **Plafond mensuel**. **Utilisation du plafond mensuel** indique le montant des recharges automatiques du mois en cours. Toutefois, tant que les limites applicables aux nouveaux comptes sont en vigueur, les recharges manuelles et automatiques partagent le plafond mensuel de 200 000 crédits, et l’activation de la recharge automatique avec un **Montant de la recharge** supérieur à 100 000 crédits ou un **Plafond mensuel** supérieur à 200 000 crédits échoue.
- Une seule recharge automatique peut être en cours à la fois.
- Après 2 échecs consécutifs de recharge, Delino désactive la recharge automatique et envoie un e-mail. Corrigez le moyen de paiement, puis réactivez la recharge automatique. Les recharges automatiques bloquées par les limites des nouveaux comptes ou par un litige ouvert ne comptent pas dans la limite de 2 échecs et n’entraînent l’envoi d’aucun e-mail.

## Expiration du crédit et ordre d’utilisation {#expiry}

Le crédit expire 12 mois après son paiement. La section **Crédit** de la **Vue d’ensemble** répertorie chaque achat avec la date d’ajout du crédit, sa date d’expiration et le montant restant.

- Les frais d’utilisation sont déduits en priorité du crédit qui expire le plus tôt.
- Lorsque du crédit expire, la part inutilisée est déduite du solde. Elle apparaît dans le registre sous le libellé **Crédit expiré**.
- Les propriétaires et les administrateurs reçoivent un e-mail dans les 7 jours précédant l’expiration du crédit.

**Exemple :** Vous recevez 10 000 crédits le 10 janvier et en achetez 25 000 crédits le 20 janvier. Vos frais d’utilisation jusqu’en mars s’élèvent à 18 000 crédits. Ils sont d’abord déduits des 10 000 crédits du 10 janvier, puis à hauteur de 8 000 crédits du crédit du 20 janvier. Les 17 000 crédits restants expirent le 20 janvier de l’année suivante.

Le solde peut aussi devenir négatif, car OwnSand signale l’utilisation avec quelques minutes de décalage. Un solde négatif est une dette. Tout nouveau crédit rembourse d’abord la dette. Par exemple, avec un solde de -4 000 crédits et une recharge de 25 000 crédits, le nouveau solde est de 21 000 crédits.

## Moyen de paiement {#payment-method}

Pour modifier votre moyen de paiement, ouvrez le portail client de Paddle depuis un e-mail relatif à votre abonnement. Utilisez l’adresse e-mail que vous avez saisie lors du paiement.

## Factures et reçus {#invoices}

Les propriétaires et les administrateurs peuvent ouvrir **Factures** pour consulter les paiements, du plus récent au plus ancien. Chaque ligne indique le type de paiement, le montant hors taxes, la date et l’identifiant de transaction. Sélectionnez **Ouvrir la facture** pour obtenir le fichier PDF auprès de Paddle. Le lien n’est valable que peu de temps : ouvrez-le donc depuis cette page à chaque fois.

Si le navigateur bloque la nouvelle fenêtre, le PDF s’ouvre dans l’onglet actuel.

## Remboursements et rétrofacturations {#refunds}

Le crédit n’est pas remboursable. Cela inclut le crédit restant lorsque vous résiliez l’abonnement ou supprimez le compte de facturation.

Si un paiement fait l’objet d’un remboursement ou d’une rétrofacturation, le crédit correspondant à cet achat est déduit du solde et apparaît dans le registre sous le libellé **Remboursement**. Le solde peut devenir négatif, auquel cas les organisations associées sont bloquées. Si une rétrofacturation est tranchée en faveur de Delino, le crédit est rétabli sous le libellé **Annulation de rétrofacturation**. Tant qu’une rétrofacturation est en cours, vous ne pouvez pas effectuer de recharge.

## E-mails de facturation {#emails}

Les propriétaires et les administrateurs reçoivent les e-mails suivants. Ils sont rédigés en anglais.

| Objet                                                       | Motif                                                                                                                                |
| ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `A Delino payment failed`                                   | Un renouvellement d’abonnement, une recharge ou une recharge automatique a échoué.                                                   |
| `Delino turned off automatic top-up`                        | Deux recharges automatiques consécutives ont échoué.                                                                                 |
| `Your Delino credit balance fell below its alert threshold` | Le solde est passé sous le seuil d’alerte de solde faible alors que la recharge automatique est désactivée.                          |
| `Your Delino credit expires soon`                           | Du crédit expire dans les 7 prochains jours.                                                                                         |
| `A linked organization was blocked for non-payment`         | Une organisation est bloquée. L’e-mail indique l’heure de la suspension.                                                             |
| `A linked organization was suspended for non-payment`       | Une organisation est restée bloquée pendant 3 jours, ou son association de facturation a de nouveau été supprimée dans les 30 jours. |

Pour modifier le seuil d’alerte de solde faible, ouvrez **Paramètres** et saisissez un montant dans **Seuil d’alerte (crédits)**. Saisissez un multiple de 10 crédits. La valeur par défaut est de 10 000 crédits et le minimum est de 0 crédits. Tant que la recharge automatique est désactivée, vous recevez un e-mail chaque fois que le solde passe sous ce seuil.

Chaque propriétaire et administrateur peut ne plus recevoir ces e-mails en désactivant **Avis relatifs à la facturation et au compte** sur la page **Préférences** de Delino Accounts. Les e-mails d’invitation sont toujours envoyés.

## Étapes suivantes

- [Tarifs et utilisation](/fr/guide/accounts-billing/prices) vous aide à estimer le crédit dont vous avez besoin.
- [Lorsque le crédit est épuisé](/fr/guide/accounts-billing/non-payment) décrit ce qui s’arrête et comment rétablir le service.
