# Premiers pas

Choisissez le produit adapté à votre tâche, préparez votre compte et votre matériel, puis suivez le guide de ce produit.

## Choisir un produit

| Tâche                                                                        | Produit                                                                 |
| ---------------------------------------------------------------------------- | ----------------------------------------------------------------------- |
| Envoyer des requêtes à des modèles via un point de terminaison unique        | [Delino Gateway](/fr/guide/gateway)                                     |
| Créer des bacs à sable isolés sur vos appareils                              | [OwnSand](/fr/guide/ownsand)                                            |
| Exécuter des tâches de CI ou des sessions de développement sur des appareils | [OwnSand](/fr/guide/ownsand) d’abord, puis [SandRun](/fr/guide/sandrun) |
| Ajouter un agent de programmation à une application de bureau                | [BYOA](/fr/guide/byoa)                                                  |

## Vérifier les prérequis

| Produit        | Compte Delino | Compte de facturation | Autres prérequis                                                                                                                |
| -------------- | ------------- | --------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | Non           | Non                   | Un hôte Linux et une base de données PostgreSQL                                                                                 |
| OwnSand        | Oui           | Oui                   | Un ordinateur sous Linux, macOS ou Windows prenant en charge la virtualisation matérielle                                       |
| SandRun        | Oui           | Via OwnSand           | Une organisation OwnSand disposant d’au moins un appareil. Les tâches GitHub Actions nécessitent aussi une organisation GitHub. |
| BYOA           | Non           | Non                   | Un agent de programmation installé. Pour créer une application, également Rust, Node.js et Tauri 3                              |

Un compte de facturation nécessite un abonnement de 10 $ par mois. Consultez [Comptes et facturation](/fr/guide/accounts-billing) pour en savoir plus sur le compte de facturation et [Tarifs et utilisation](/fr/guide/accounts-billing/prices) pour les tarifs.

Si vous avez choisi Delino Gateway ou BYOA, consultez dès maintenant le [guide de Delino Gateway](/fr/guide/gateway) ou le [guide de BYOA](/fr/guide/byoa). Les sections suivantes concernent OwnSand et SandRun.

## Se connecter {#sign-in}

Connectez-vous à [Delino Console](https://console.delino.io). Votre organisation personnelle est créée automatiquement.

Une fois la connexion établie, la console affiche vos organisations. Consultez la page [Compte Delino](/fr/guide/accounts-billing/account) pour connaître les méthodes de connexion.

## Créer ou rejoindre une organisation {#organization}

Une organisation a une liste de membres commune aux produits. OwnSand gère les appareils et les bacs à sable. SandRun gère les profils de runner et les intégrations. Les liens des produits ouvrent votre organisation personnelle. Pour travailler en équipe, sélectionnez d’abord son organisation dans Delino Console, puis ouvrez le produit depuis cette organisation.

- Pour une équipe, sélectionnez **Créer une organisation** et saisissez un nom et une URL. Vous devenez propriétaire.
- Dans **Paramètres** → **Membres**, le propriétaire ou un administrateur de l’équipe saisit l’adresse e-mail du membre et partage le lien d’invitation. Le destinataire doit se connecter avec cette adresse principale vérifiée et accepter sous 7 jours.
- Le propriétaire administre tous les produits. Dans **Paramètres** → **Autorisations**, il accorde aux autres membres, y compris aux administrateurs de l’organisation, un accès par produit.

Une organisation OwnSand a besoin d’un compte de facturation dès le départ. Sans ce compte, OwnSand refuse les nouveaux appareils, bacs à sable et instantanés. Pour le préparer :

1. Dans [Delino Accounts](https://accounts.delino.io), créez un compte de facturation et souscrivez l’abonnement.
2. Dans la console OwnSand, ouvrez **Paramètres**, puis **Facturation et consommation**, et sélectionnez **Associer un compte de facturation**.

Consultez la procédure complète dans [Comptes et facturation](/fr/guide/accounts-billing#set-up-billing).

## Installer les outils en ligne de commande

Vous pouvez effectuer la plupart des tâches dans Delino Console. Téléchargez ces outils selon vos besoins.

- **Agent d’appareil OwnSand :** sur chaque ordinateur qui exécute des bacs à sable.
- **CLI Delino :** pour les scripts, les transferts de fichiers, les sessions de développement et le serveur MCP de SandRun.
- **Delino Gateway :** sur le serveur qui exécute la passerelle.

La page [Téléchargements](/fr/guide/getting-started/downloads) répertorie les fichiers et explique comment les vérifier, les installer, les mettre à jour et les supprimer.

## Poursuivre avec un produit

1. **OwnSand :** [Ajouter un appareil et créer un bac à sable](/fr/guide/ownsand).
2. **SandRun:** [Créer un profil de runner](/fr/guide/sandrun).
3. **Delino Gateway :** [Démarrer la passerelle et envoyer une requête de test](/fr/guide/gateway).
4. **BYOA :** [Créer une petite application qui exécute un agent](/fr/guide/byoa/quickstart).

## Obtenir de l’aide {#get-help}

Pour signaler un problème, [ouvrez un ticket sur GitHub](https://github.com/delinoio/mono/issues/new). Les tickets GitHub sont publics. Indiquez les informations suivantes :

- Le produit et sa version, ou le nom de la console.
- Le système d’exploitation et l’architecture du processeur, si vous utilisez un outil en ligne de commande ou un agent.
- Les étapes suivies, le résultat attendu et le résultat obtenu.
- Le message d’erreur complet.

N’incluez pas de clés API, de jetons, de liens d’invitation, de factures ni d’autres données privées.

N’ouvrez pas de ticket public pour un problème de sécurité. [Envoyez plutôt un signalement privé sur GitHub](https://github.com/delinoio/mono/security/advisories/new).
