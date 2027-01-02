# Tarifs et utilisation

OwnSand facture quatre types d’utilisation. Cette page présente les tarifs, explique comment l’utilisation est comptabilisée, donne des exemples et indique où consulter l’utilisation mensuelle. 1 USD hors taxes correspond à 1 000 crédits.

## Tarifs {#prices}

| Utilisation              | Tarif                              | Éléments comptabilisés                                                                                        |
| ------------------------ | ---------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| Trafic sortant du relais | 90 crédits par Gio                 | Données que le relais Delino envoie à votre ordinateur ou à un appareil                                       |
| Stockage des instantanés | 30 crédits par Gio par mois        | Instantanés exportés, avec un minimum de 24 heures par exportation                                            |
| Appels d’API de classe A | 4 500 crédits par million d’appels | Appels qui lancent une commande, lisent ou écrivent un fichier, ou créent ou modifient une ressource          |
| Appels d’API de classe B | 360 crédits par million d’appels   | Appels qui servent uniquement à récupérer ou à lister des ressources, comme les appareils et les bacs à sable |

Un Gio correspond à 1 073 741 824 octets. Un mois de stockage correspond à 730 heures. Les tarifs s’entendent hors taxes.

Les éléments suivants ne sont pas facturés :

- Les appareils, les membres et la durée de fonctionnement des bacs à sable
- Les données qui transitent directement entre votre ordinateur et un appareil
- Les disques des bacs à sable et les instantanés qui restent sur un appareil
- La connexion entre l’agent d’un appareil et OwnSand

### Services partagés de l’organisation

- SandRun facture 5 crédits au démarrage d’une tâche CI sur un exécuteur SandRun, même si la tâche échoue. Les tâches en file d’attente et les exécuteurs inactifs ne consomment aucun crédit au titre des tâches. La consommation d’OwnSand reste comptabilisée séparément.
- SandFlow facture 1 crédit pour chaque étape réussie de commande, d’agent, de message de suivi, de provisionnement de bac à sable, d’exécution dans un bac à sable (y compris avec un code de sortie différent de zéro) ou d’instantané. Les temps d’attente, les approbations, les lectures et écritures de fichiers, les opérations de mise en pause, de reprise et de libération, les tentatives infructueuses et les réexécutions sont gratuits.
- Gateway Cloud facture 0,1 crédit par requête réussie auprès d’un modèle, soit 1 000 crédits pour 10 000 requêtes. Le recours à une solution de repli ne compte qu’une fois. Les requêtes simulées et les vérifications de l’état des lots sont gratuites. Vous payez les fournisseurs de modèles séparément. Delino ne facture pas les passerelles que vous hébergez vous-même.
- SandFlow facture 30 crédits par Gio pour 730 heures de stockage des historiques d’exécution dans R2. Le stockage est comptabilisé toutes les 5 minutes à partir du moment où SandFlow vérifie l’archive d’une exécution réussie ou annulée. Le stockage des historiques encore dans la base de données et des transcriptions des conversations SandCrew est gratuit.

Il n’existe ni offre gratuite ni période d’essai.

Le compte de facturation nécessite également un [abonnement de 10 $ par mois](/fr/guide/accounts-billing/credit), qui ajoute jusqu’à 10 000 crédits à chaque paiement.

## Comment l’utilisation est comptabilisée

### Trafic sortant du relais

OwnSand connecte directement votre ordinateur à l’appareil lorsque le réseau le permet. Dans le cas contraire, les données transitent par le relais, qui comptabilise les données qu’il envoie :

- À votre ordinateur : les sorties des commandes et les fichiers que vous lisez.
- À l’appareil : les fichiers que vous écrivez.

L’entrée d’une commande n’est pas comptabilisée. Une petite partie du volume comptabilisé correspond à des données de protocole. Si vous choisissez vous-même le relais avec `--transport relay` ou `OWNSAND_TRANSPORT=relay`, toutes ces données sont comptabilisées.

### Stockage des instantanés

Une fois l’exportation terminée, OwnSand facture les 24 premières heures de stockage à compter de la période de 5 minutes au cours de laquelle l’exportation a eu lieu. Supprimer l’instantané avant la fin de ces 24 heures ne réduit pas ce montant. Par exemple, l’exportation d’un instantané de 100 Gio coûte environ 99 crédits, même si vous le supprimez au bout d’une heure. Après les 24 premières heures, OwnSand mesure le volume stocké toutes les 5 minutes jusqu’à la suppression de l’instantané. Le stockage reste comptabilisé lorsqu’une organisation est bloquée ou suspendue.

### Appels d’API

La console OwnSand, l’outil en ligne de commande, les SDK et SandRun effectuent tous des appels à l’API OwnSand. Seuls les appels réussis sont comptabilisés. Les appels rejetés par OwnSand ne sont pas facturés.

| Action                                                                                                                                                                                                | Appels                                                                               |
| ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| Créer, supprimer, mettre en pause ou relancer un bac à sable                                                                                                                                          | 1 appel de classe A par action                                                       |
| Créer, mettre à jour ou supprimer un pool à chaud (warm pool)                                                                                                                                         | 1 appel de classe A par action                                                       |
| Créer, supprimer ou exporter un instantané, créer ou supprimer un modèle                                                                                                                              | 1 appel de classe A par action                                                       |
| Enregistrer ou retirer un appareil, approuver une inscription via le navigateur, modifier les limites d’un appareil, créer ou révoquer un jeton ou une clé API, inviter un membre ou modifier un rôle | 1 appel de classe A par action                                                       |
| Récupérer ou lister des bacs à sable, des pools à chaud (warm pools), des instantanés, des appareils, des sessions d’inscription via le navigateur, des membres ou des clés                           | 1 appel de classe B par appel ou page de résultats                                   |
| Ouvrir une connexion directe à un bac à sable                                                                                                                                                         | 1 appel de classe A et 1 appel de classe B                                           |
| Exécuter des commandes ou transférer des fichiers sur une connexion directe ouverte                                                                                                                   | Aucun                                                                                |
| Exécuter une commande ou lire un fichier via le relais                                                                                                                                                | 1 appel de classe A pour autoriser l’opération et 1 appel de classe A pour la lancer |
| Écrire un fichier via le relais                                                                                                                                                                       | 1 appel de classe A pour autoriser l’opération et 1 appel de classe A par Mio        |

- Chaque exécution de `delino ownsand sandbox exec`, `delino ownsand file read` ou `delino ownsand file write` ouvre une nouvelle connexion. Un programme qui utilise un SDK peut réutiliser une même connexion pour plusieurs commandes.
- Si une tentative de connexion directe échoue et que le relais est utilisé, les appels de la tentative infructueuse sont également comptabilisés.
- Les opérations de longue durée via le relais entraînent des appels de classe A supplémentaires, car OwnSand ouvre un nouveau flux toutes les 14 minutes environ.
- Les appels suivants ne sont pas facturés : créer une organisation, lister vos organisations, accepter une invitation et consulter ou modifier l’association au compte de facturation.

### Arrondi

OwnSand comptabilise avec exactitude les octets et les appels par périodes de 5 minutes. Pour chaque période, il calcule le coût de chaque type d’utilisation et l’arrondit une seule fois au multiple supérieur de 0,001 crédits. Sur un mois, cet arrondi ajoute moins de 10 crédits par type d’utilisation et par organisation.

## Exemples

### Une petite équipe avec un instantané exporté

Les frais de cet exemple sont arrondis au crédit le plus proche. Sur un mois de 30 jours, une organisation fait transiter 25 Gio par le relais, stocke un instantané de 100 Gio pendant tout le mois et effectue 200 000 appels de classe A et 1 000 000 d’appels de classe B.

| Utilisation              | Calcul                         | Coût              |
| ------------------------ | ------------------------------ | ----------------- |
| Trafic sortant du relais | 25 × 90 crédits                | 2 250 crédits     |
| Stockage des instantanés | 100 × (720 ÷ 730) × 30 crédits | 2 959 crédits     |
| Appels d’API de classe A | 0,2 × 4 500 crédits            | 900 crédits       |
| Appels d’API de classe B | 1 × 360 crédits                | 360 crédits       |
| **Total**                |                                | **6 469 crédits** |

Les 10 000 crédits issus du paiement de l’abonnement couvrent cette utilisation.

### Un fichier volumineux transféré via le relais

Vous écrivez un fichier de 10 Gio dans un bac à sable et aucune connexion directe n’est possible.

- Trafic sortant du relais : 10 × 90 crédits = 900 crédits
- Appels de classe A : environ 10 241 appels, pour un coût d’environ 46 crédits

Si une connexion directe est possible, le coût est inférieur à 0,01 crédits, car seuls les appels nécessaires à l’ouverture de la connexion sont comptabilisés.

### Un instantané que vous conservez pendant 10 jours

Vous exportez un instantané de 100 Gio et le supprimez au bout de 10 jours : 100 × (240 ÷ 730) × 30 crédits ≈ 986 crédits.

## Consulter l’utilisation mensuelle {#monthly-usage}

Tous les membres du compte de facturation peuvent consulter l’utilisation de toutes les organisations associées :

1. Dans [Delino Accounts](https://accounts.delino.io), ouvrez le compte de facturation, puis **Utilisation**.
2. Sélectionnez le mois à l’aide des flèches. **Mois en cours** vous ramène au mois actuel. Un mois commence et se termine à minuit UTC.

Le tableau indique le service, l’organisation, le type d’utilisation, la quantité et le coût. La page affiche également le total du mois. Le trafic sortant du relais est exprimé en octets et le stockage des instantanés en octets-secondes. Pour convertir les octets-secondes en Gio-mois, divisez la valeur par 2 821 793 513 472 000.

Sur la même page, le **Registre** affiche tous les mouvements du solde, du plus récent au plus ancien : frais d’utilisation, paiements, crédits expirés et remboursements.

Les propriétaires et les administrateurs d’une organisation OwnSand peuvent également consulter son utilisation pour le mois en cours :

- Dans la [console OwnSand](https://console.delino.io/products/ownsand), ouvrez **Paramètres**, puis **Facturation et consommation**. Cette page affiche les valeurs en Gio et en Gio-mois.
- La commande `delino ownsand billing status` indique si l’organisation est autorisée, bloquée ou suspendue. Avec une clé API, elle n’affiche ni le solde ni l’utilisation.

L’utilisation des 10 dernières minutes environ n’est pas encore prise en compte. Le solde et les frais sont indiqués en crédits exacts avec trois décimales au maximum.

Les mêmes types d’utilisation portent des noms différents selon les outils :

| Delino Accounts              | Console OwnSand                      | `delino ownsand billing status` |
| ---------------------------- | ------------------------------------ | ------------------------------- |
| **Trafic sortant du relais** | **Trafic sortant du relais**         | `relay egress`                  |
| **Stockage des instantanés** | **Stockage des instantanés dans R2** | `R2 storage`                    |
| **Appels d’API de classe A** | **Appels RPC de classe A**           | `Class A RPCs`                  |
| **Appels d’API de classe B** | **Appels RPC de classe B**           | `Class B RPCs`                  |

## Réduire les coûts

- Autorisez les connexions directes entre vos ordinateurs et les appareils. Le [guide OwnSand](/fr/guide/ownsand) décrit le fonctionnement du réseau.
- Supprimez les instantanés exportés dont vous n’avez pas besoin. Les instantanés qui restent sur un appareil ne sont pas facturés.
- Dans vos programmes, réutilisez une même connexion pour plusieurs commandes et évitez de lister les ressources dans une boucle rapide.

## Étapes suivantes

- [Configurer la recharge automatique](/fr/guide/accounts-billing/credit#automatic-top-up).
- [Lorsque le crédit est épuisé](/fr/guide/accounts-billing/non-payment).
