# Lorsque le crédit est épuisé

Une organisation OwnSand doit être associée à un compte de facturation dont l’abonnement est actif et le solde supérieur à 0 crédits. Si l’une de ces conditions n’est pas remplie, OwnSand restreint l’organisation en deux phases et lève les restrictions une fois le problème de facturation résolu.

## Phases

| Phase          | Début                                                                                                    | Effet                                                                                                                                                                     |
| -------------- | -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Blocage**    | Immédiatement                                                                                            | OwnSand refuse les nouveaux bacs à sable, pools à chaud (warm pools), instantanés, modèles et appareils. Les bacs à sable en cours d’exécution continuent de fonctionner. |
| **Suspension** | 3 jours après le début du blocage, ou immédiatement en cas de nouvelle dissociation en moins de 30 jours | OwnSand met également en pause les bacs à sable en cours d’exécution et refuse les commandes et les transferts de fichiers.                                               |

Ce tableau indique ce que vous pouvez faire à chaque phase :

| Action                                                                                            | Blocage | Suspension |
| ------------------------------------------------------------------------------------------------- | ------- | ---------- |
| Créer ou reprendre un bac à sable                                                                 | Non     | Non        |
| Créer un pool à chaud (warm pool) ou augmenter sa taille cible                                    | Non     | Non        |
| Créer ou exporter un instantané, créer un modèle                                                  | Non     | Non        |
| Créer un jeton d’inscription, approuver une inscription via le navigateur ou inscrire un appareil | Non     | Non        |
| Exécuter une commande, lire ou écrire un fichier                                                  | Oui     | Non        |
| Mettre un bac à sable en pause                                                                    | Oui     | Oui        |
| Lister et consulter les ressources                                                                | Oui     | Oui        |
| Supprimer des bacs à sable, des instantanés et des modèles, retirer des appareils                 | Oui     | Oui        |
| Modifier l’association au compte de facturation, transférer ou supprimer l’organisation           | Oui     | Oui        |

- Une nouvelle organisation sans compte de facturation est bloquée dès sa création, puis suspendue 3 jours plus tard.
- Si un compte de facturation est de nouveau dissocié moins de 30 jours après la dernière dissociation, l’organisation est immédiatement suspendue. Dans les autres cas, une organisation à jour de ses paiements dispose de 72 heures avant la suspension.
- Si vous dissociez le compte de facturation ou si vous associez un autre compte également dépourvu de crédit, le délai de 3 jours ne repart pas de zéro.
- Un bac à sable en pause conserve son disque. S’il a une durée de vie maximale, le temps continue de s’écouler et OwnSand supprime le bac à sable à la fin de cette durée.
- OwnSand ne supprime pas les instantanés exportés en cas de non-paiement. Leur stockage reste payant et augmente la dette. Supprimez les instantanés dont vous n’avez pas besoin.
- Un appareil hors ligne met ses bacs à sable en pause lorsqu’il se reconnecte.

SandRun ne peut pas démarrer d’exécuteurs pendant ces phases. Les nouvelles demandes restent dans la file d’attente et démarrent une fois le problème de facturation résolu, sauf si leur délai d’attente maximal expire entre-temps.

## SandRun, SandFlow et Gateway Cloud {#shared-services}

Ces services partagent avec OwnSand la même [association à un compte de facturation](/fr/guide/accounts-billing#set-up-billing). Tant que ce compte est bloqué ou suspendu, ou si aucun compte n’est associé, ils ne lancent aucun nouveau travail payant :

- SandRun n’enregistre aucun nouvel exécuteur GitHub Actions. Les exécuteurs déjà enregistrés peuvent encore accepter des tâches.
- SandFlow refuse les nouvelles exécutions et diffère l’exécution.
- Gateway Cloud refuse les nouvelles requêtes de modèles hébergés.

Vous pouvez toujours consulter les résultats et l’historique, annuler des travaux et faire le ménage.

## Vérifier l’état

- **Console OwnSand :** tous les membres voient une bannière indiquant le motif ainsi que la date et l’heure de la suspension.
- **Delino Accounts :** la page **Organisations** affiche l’état **Actif**, **Bloqué** ou **Suspendu** pour chaque organisation, avec le motif **Aucun abonnement actif** ou **Crédit épuisé**.
- **E-mail :** le propriétaire et les administrateurs du compte de facturation reçoivent un e-mail lorsqu’une organisation est bloquée, puis lorsqu’elle est suspendue. Aucun e-mail n’est envoyé pour une organisation sans compte de facturation. Les propriétaires et administrateurs qui ont désactivé les [avis de facturation](/fr/guide/accounts-billing/credit#emails) ne reçoivent pas ces e-mails.
- **Ligne de commande :** exécutez `delino ownsand billing status`. Indiquez l’identifiant de l’organisation dans `OWNSAND_ORG` ou `--org`. La commande utilise la clé d’API de `OWNSAND_API_KEY` si vous la définissez. Sinon, elle utilise la connexion de `delino login`.

Pour une organisation bloquée, la commande affiche par exemple :

```text
organization: 0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b
status: blocked
reason: blocked
billing account: linked
```

Elle affiche également la date et l’heure du début du blocage et de la suspension. Si aucun compte de facturation n’est associé, le motif est `account-required`.

## Rétablir l’accès {#recover}

1. Consultez le motif indiqué dans la bannière de la console OwnSand.
2. Corrigez le problème :

   | Motif                                      | Solution                                                                                                                                                                                                       |
   | ------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
   | Aucun compte de facturation associé        | Le propriétaire de l’organisation [associe un compte de facturation](/fr/guide/accounts-billing#set-up-billing).                                                                                               |
   | Aucun abonnement, ou **Résilié**           | Un propriétaire ou un administrateur du compte de facturation [souscrit l’abonnement](/fr/guide/accounts-billing/credit#start).                                                                                |
   | **Abonnement inactif**                     | Un paiement de renouvellement a échoué. [Corrigez le moyen de paiement](/fr/guide/accounts-billing/credit#payment-method), puis attendez que Paddle encaisse le paiement.                                      |
   | Le solde est inférieur ou égal à 0 crédits | [Ajoutez du crédit](/fr/guide/accounts-billing/credit#top-up) jusqu’à ce que le solde soit supérieur à 0 crédits. Le crédit sert d’abord à rembourser la dette : achetez donc un montant supérieur à celle-ci. |

3. Attendez quelques minutes. OwnSand vérifie l’état de la facturation toutes les minutes.

OwnSand lève alors les restrictions et relance les bacs à sable qu’il avait mis en pause pour non-paiement. Il ne relance pas ceux que vous avez vous-même mis en pause. Les bacs à sable qui ont atteint leur durée de vie maximale entre-temps sont supprimés.

## Éviter une interruption

- Activez la [recharge automatique](/fr/guide/accounts-billing/credit#automatic-top-up) avec un plafond mensuel supérieur à votre consommation habituelle.
- Si vous n’utilisez pas la recharge automatique, réglez le seuil de l’alerte de solde faible sur un montant correspondant à quelques jours de consommation.
- Ajoutez une deuxième personne comme administrateur du compte de facturation afin que plusieurs personnes reçoivent les e-mails et puissent effectuer les paiements.
- Avant de transférer la propriété d’une organisation, préparez un compte de facturation pour le nouveau propriétaire. Dissociez le compte de facturation avant de transférer ou de supprimer une équipe.

## Étapes suivantes

- La page [Résolution des problèmes de facturation](/fr/guide/accounts-billing/troubleshooting) répertorie les messages d’erreur.
