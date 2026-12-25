# Comptes et facturation

Vous utilisez un seul compte Delino pour tous les services Delino hébergés. Vous gérez les comptes de facturation, le crédit et les factures sur [Delino Accounts](https://accounts.delino.io).

## Comptes de facturation

Un compte de facturation contient du crédit prépayé en dollars américains. Il peut payer pour plusieurs organisations, et chaque organisation a au plus un compte de facturation.

- **Abonnement :** Les services nécessitent un abonnement actif de $10 par mois. Chaque paiement ajoute jusqu’à $10 de crédit.
- **Recharges :** Vous pouvez ajouter de $25 à $10,000 à la fois. Vous pouvez aussi activer la recharge automatique.
- **Expiration :** Le crédit expire 12 mois après l’achat. L’utilisation d’OwnSand consomme d’abord le crédit qui expire le plus tôt.
- **Taxes :** Les prix n’incluent pas les taxes. Paddle traite les paiements et ajoute les taxes.

Un propriétaire ou un administrateur du compte de facturation peut inviter d’autres personnes par e-mail.

## Configurer la facturation

1. Connectez-vous à [Delino Accounts](https://accounts.delino.io) et sélectionnez **Créer un compte de facturation**.
2. Ouvrez le compte de facturation et démarrez l’abonnement.
3. Dans la [console OwnSand](https://ownsand.delino.io), ouvrez **Paramètres**, puis **Facturation et consommation**. Associez le compte de facturation. Vous devez être le propriétaire de l’organisation, ainsi que propriétaire ou administrateur du compte de facturation.

## Tarifs d’OwnSand

| Utilisation                                                                                                | Prix                       |
| ---------------------------------------------------------------------------------------------------------- | -------------------------- |
| Données envoyées par le relais Delino                                                                      | $0.09 par Gio              |
| Stockage des snapshots exportés                                                                            | $0.03 par Gio et par mois  |
| Appels d’API qui lancent une commande, lisent ou écrivent un fichier, ou créent ou modifient une ressource | $4.50 par million d’appels |
| Appels d’API qui ne font qu’obtenir ou lister des ressources, comme les appareils et les sandboxes         | $0.36 par million d’appels |

OwnSand ne facture ni les appareils, ni les membres, ni le temps d’exécution des sandboxes. Il n’y a ni offre gratuite ni période d’essai. Les données qui transitent directement entre votre ordinateur et un appareil n’utilisent pas le relais.

SandRun ne vous facture rien dans cette version. Une instance auto-hébergée de Delino Gateway ne nécessite pas de compte de facturation.

## Lorsque le crédit est épuisé

Une organisation a besoin d’un compte de facturation associé, d’un abonnement actif et d’un solde supérieur à $0.

1. Si l’un de ces éléments manque, OwnSand refuse immédiatement les nouveaux appareils, sandboxes, snapshots et modèles. Vos sandboxes en cours d’exécution continuent.
2. Après 3 jours, OwnSand met en pause les sandboxes en cours d’exécution. Il refuse aussi les commandes et les transferts de fichiers.
3. Lorsque le solde et l’abonnement sont à nouveau corrects, OwnSand lève les restrictions. Il reprend les sandboxes qu’il avait mises en pause.

Pour vérifier l’état, exécutez `ownsand billing status` ou ouvrez **Facturation et consommation** dans la console.
