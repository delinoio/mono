# Premiers pas

Sélectionnez le produit adapté à votre tâche, préparez votre compte et votre matériel, puis poursuivez avec le guide de ce produit.

## Sélectionner un produit

| Tâche                                                                                                | Produit                                                                 |
| ---------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------- |
| Envoyer des requêtes aux modèles via un point de terminaison unique                                  | [Delino Gateway](/fr/guide/gateway)                                     |
| Utiliser une passerelle hébergée ou gérer une passerelle hybride                                     | [Gateway Cloud](/fr/guide/gateway/cloud)                                |
| Créer des bacs à sable isolés sur vos appareils                                                      | [OwnSand](/fr/guide/ownsand)                                            |
| Exécuter des tâches d’intégration continue ou ouvrir des sessions de développement sur des appareils | [OwnSand](/fr/guide/ownsand) d’abord, puis [SandRun](/fr/guide/sandrun) |
| Demander à un agent de programmation de travailler dans un bac à sable                               | [SandCrew](/fr/guide/sandcrew)                                          |
| Planifier des tâches ou attendre une approbation                                                     | [SandFlow](/fr/guide/sandflow)                                          |
| Gérer des agents et des appareils depuis une application de bureau                                   | [DeliDev](/fr/guide/delidev)                                            |
| Enregistrer des notes personnelles et suivre des rappels                                             | [Lino](/fr/guide/lino) pour les utilisateurs qui y ont accès            |
| Ajouter un agent de programmation à une application de bureau                                        | [BYOA](/fr/guide/byoa)                                                  |

## Vérifier les prérequis

| Produit        | Compte Delino | Compte de facturation     | Autres prérequis                                                                                                                                                                                                                                                                             |
| -------------- | ------------- | ------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | Non           | Non                       | Un hôte Linux et une base de données PostgreSQL                                                                                                                                                                                                                                              |
| Gateway Cloud  | Oui           | Pour l’inférence hébergée | Vos propres identifiants de fournisseur pour l’inférence hébergée ou une passerelle locale pour le mode hybride                                                                                                                                                                              |
| OwnSand        | Oui           | Oui                       | Un ordinateur sous Linux, macOS ou Windows prenant en charge la virtualisation matérielle                                                                                                                                                                                                    |
| SandRun        | Oui           | Via OwnSand               | Une organisation OwnSand disposant d’au moins un appareil. Les tâches GitHub Actions nécessitent également une organisation GitHub et des [services associés](/fr/guide/accounts-billing#set-up-billing).                                                                                    |
| SandCrew       | Oui           | Via OwnSand               | Un identifiant de fournisseur, ainsi qu’un profil de session de développement SandRun autorisé ou un bac à sable OwnSand (via la CLI ou MCP)                                                                                                                                                 |
| SandFlow       | Oui           | Via OwnSand               | Des [services associés](/fr/guide/accounts-billing#set-up-billing), un profil d’exécuteur Linux (avec l’environnement d’exécution JavaScript SJE dans l’image Linux pour les workflows TypeScript) ou OwnSand directement, et une configuration SandCrew pour les tâches confiées aux agents |
| DeliDev        | Oui           | Selon le produit          | Un programme d’installation de l’application de bureau et un accès aux produits que vous utilisez                                                                                                                                                                                            |
| Lino           | Oui           | Pour les tâches d’IA      | Une version de Lino. La configuration d’un ordinateur pour les tâches d’IA nécessite la facturation OwnSand.                                                                                                                                                                                 |
| BYOA           | Non           | Non                       | Un agent de programmation installé. La création d’une application nécessite également Rust, Node.js et Tauri 3.                                                                                                                                                                              |

Un compte de facturation nécessite un abonnement de 10 $ par mois. La page [Comptes et facturation](/fr/guide/accounts-billing) décrit le compte de facturation et la page [Tarifs et utilisation](/fr/guide/accounts-billing/prices) présente les tarifs.

Pour Gateway en auto-hébergement ou BYOA, consultez directement le guide du produit. Pour les produits hébergés, consultez la page [Accès à Delino Console](/fr/guide/getting-started/console). Ne suivez les étapes de facturation que si votre organisation utilise OwnSand, SandRun, SandFlow ou l’inférence hébergée de Gateway Cloud.

## Se connecter {#sign-in}

Connectez-vous à [Delino Console](https://console.delino.io). Delino crée automatiquement votre organisation personnelle.

Une fois la connexion établie, la console ouvre votre organisation personnelle. Consultez la page [Compte Delino](/fr/guide/accounts-billing/account) pour connaître les méthodes de connexion.

## Créer ou rejoindre une organisation {#organization}

Une organisation dispose d’une liste de membres commune à tous les produits. OwnSand gère les appareils et les bacs à sable. SandRun gère les profils d’exécuteur et les intégrations. Les liens vers les produits ouvrent votre organisation personnelle. Pour travailler en équipe, sélectionnez d’abord l’organisation de votre équipe dans Delino Console, puis ouvrez le produit depuis cette organisation.

- Pour créer une organisation d’équipe, sélectionnez **Créer une organisation** et saisissez un nom et une URL. Vous en devenez le propriétaire.
- Dans **Paramètres** → **Membres**, le propriétaire ou un administrateur de l’organisation d’équipe saisit l’adresse e-mail du membre et partage le lien d’invitation. Le destinataire doit se connecter avec cette adresse e-mail principale vérifiée et accepter l’invitation dans un délai de 7 jours.
- Le propriétaire dispose d’un accès administrateur à tous les produits. Pour tous les autres membres, y compris les administrateurs de l’organisation, le propriétaire accorde l’accès à chaque produit dans **Paramètres** → **Autorisations**.

Une organisation OwnSand doit disposer d’un compte de facturation dès sa création. Sans ce compte, OwnSand refuse tout nouvel appareil, bac à sable ou instantané. Pour configurer la facturation :

1. Dans [Delino Accounts](https://accounts.delino.io), créez un compte de facturation et souscrivez à l’abonnement.
2. Dans Delino Accounts, ouvrez **Organisations** dans le compte de facturation. Saisissez le slug de l’organisation et sélectionnez **Associer les services**.

Consultez la page [Comptes et facturation](/fr/guide/accounts-billing#set-up-billing) pour connaître la procédure complète.

## Installer les outils en ligne de commande

Vous pouvez effectuer la plupart des tâches dans Delino Console. Téléchargez ces outils lorsque vous en avez besoin.

- **Agent OwnSand pour appareils :** sur chaque ordinateur qui exécute des bacs à sable.
- **[Delino CLI](/fr/guide/getting-started/cli) :** pour les scripts, les transferts de fichiers, les sessions de développement, les sessions SandCrew, les workflows SandFlow et le serveur MCP Delino.
- **Delino Gateway :** sur le serveur qui exécute la passerelle.

La page [Téléchargements](/fr/guide/getting-started/downloads) répertorie les fichiers et explique comment les vérifier, les installer, les mettre à jour et les supprimer.

## Poursuivre avec un produit

1. **OwnSand :** [Ajouter un appareil et créer un bac à sable](/fr/guide/ownsand).
2. **SandRun :** [Créer un profil d’exécuteur](/fr/guide/sandrun).
3. **Delino Gateway :** [Démarrer la passerelle et envoyer une requête de test](/fr/guide/gateway).
4. **BYOA :** [Créer une petite application qui exécute un agent](/fr/guide/byoa/quickstart).
5. **SandCrew :** [Autoriser un profil et connecter un agent de programmation](/fr/guide/sandcrew/setup).
6. **SandFlow :** [Exécuter un flux de travail](/fr/guide/sandflow).
7. **DeliDev :** [Installer l’application de bureau](/fr/guide/delidev/installation).
8. **Lino :** [Enregistrer votre première note](/fr/guide/lino).
9. **Gateway Cloud :** [Configurer l’inférence hébergée ou le mode hybride](/fr/guide/gateway/cloud).

## Obtenir de l’aide {#get-help}

Pour signaler un problème ou demander de l’aide, envoyez un e-mail à [support@delino.io](mailto:support@delino.io). Fournissez les informations suivantes :

- Le produit et sa version, ou le nom de la console.
- Le système d’exploitation et l’architecture du processeur, si vous utilisez un outil en ligne de commande ou un agent.
- Les étapes suivies, le résultat attendu et le résultat obtenu.
- Le message d’erreur complet.

N’incluez pas de clés API, de jetons, de liens d’invitation, de factures ni d’autres données privées.

Ne signalez pas un problème de sécurité en public ni par e-mail d’assistance ordinaire. [Envoyez plutôt un signalement privé sur GitHub](https://github.com/delinoio/mono/security/advisories/new).
