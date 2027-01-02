# Introduction

Utilisez Delino pour connecter des fournisseurs de modèles, lancer des builds et exécuter des agents de programmation sur votre matériel, ou encore prendre des notes personnelles et assurer le suivi de vos tâches. Commencez par le produit qui répond à vos besoins.

## Produits

| Produit                                              | Fonction                                                                                                                                   |
| ---------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| [Delino Gateway](/fr/guide/gateway)                  | Offrez à vos applications un point de terminaison unique pour vos fournisseurs de modèles. Vous gérez les routes, les clés et les budgets. |
| [OwnSand](/fr/guide/ownsand)                         | Transformez vos appareils Linux, macOS et Windows en un cloud privé de bacs à sable.                                                       |
| [SandRun](/fr/guide/sandrun)                         | Exécutez des jobs GitHub Actions et des sessions de développement sur les appareils de votre organisation OwnSand.                         |
| [SandCrew](/fr/guide/sandcrew)                       | Travaillez avec un agent de programmation dans un bac à sable et examinez les modifications dans le chat.                                  |
| [SandFlow](/fr/guide/sandflow)                       | Combinez des commandes, des agents et des approbations dans un workflow reproductible.                                                     |
| [DeliDev](/fr/guide/delidev)                         | Gérez les sessions, les exécutions et les environnements depuis votre bureau.                                                              |
| [Lino](/fr/guide/lino)                               | Stockez des souvenirs et suivez vos tâches (pour les utilisateurs qui ont accès à Lino).                                                   |
| [BYOA](/fr/guide/byoa)                               | Intégrez un agent de programmation à une application de bureau. Il utilise les identifiants et le forfait de l’utilisateur.                |
| [Comptes et facturation](/fr/guide/accounts-billing) | Utilisez un seul compte pour les services hébergés et réglez votre consommation avec du crédit prépayé.                                    |

### Delino Gateway

Utilisez Delino Gateway lorsque plusieurs applications ou équipes font appel à des fournisseurs de modèles. Chaque application reçoit une clé d’espace de travail et utilise un alias de modèle pour ses appels. Vous pouvez changer le fournisseur, le modèle ou les identifiants associés à un alias sans modifier les applications. Vous pouvez aussi définir des budgets et consulter chaque requête.

Delino Gateway est disponible en version préliminaire de développement. Vous l’hébergez sur un serveur Linux avec une base de données PostgreSQL. Delino propose également une version préliminaire hébergée, [Gateway Cloud](/fr/guide/gateway/cloud), qui nécessite un compte Delino.

### OwnSand

Utilisez OwnSand lorsque des personnes ou des programmes ont besoin de machines isolées pour une courte durée et que vous disposez d’ordinateurs avec des ressources disponibles. Chaque bac à sable est une machine virtuelle qui s’exécute sur l’un de vos appareils. Vous créez, utilisez et supprimez les bacs à sable dans la console, avec l’outil en ligne de commande ou avec un SDK.

Delino héberge le plan de contrôle, qui sélectionne un appareil pour chaque bac à sable et contrôle les accès. Les bacs à sable eux-mêmes s’exécutent toujours sur vos appareils.

### SandRun

Utilisez SandRun lorsque vos appareils doivent traiter une file d’attente de jobs d’intégration continue (CI) et de builds à exécuter sur un autre système d’exploitation. SandRun crée un bac à sable OwnSand pour chaque job ou session et le supprime une fois le travail terminé.

### SandCrew et SandFlow

Utilisez SandCrew pour dialoguer avec un seul agent. Utilisez SandFlow pour un processus qui peut nécessiter plusieurs agents, commandes ou décisions. Par exemple, planifiez un workflow qui lance une vérification, puis demande une approbation avant qu’un agent ne recherche la cause d’un échec.

### DeliDev et Lino

Utilisez DeliDev pour gérer le travail de votre équipe depuis une application de bureau. Lino est un assistant personnel distinct. Il peut enregistrer du contenu sans entreprendre d’action. Configurez un ordinateur lorsque vous souhaitez que Lino exécute des tâches.

### BYOA

Utilisez BYOA by Delino (« Bring Your Own Agent ») si vous développez une application de bureau qui doit exécuter un agent de programmation tel que Codex ou Claude Code. BYOA trouve l’agent sur l’ordinateur de l’utilisateur, le démarre et affiche ses demandes d’autorisation. Il comprend un outil en ligne de commande, un plugin Tauri et des composants React.

## Comment les produits fonctionnent ensemble

- Delino Gateway fonctionne de manière autonome. Une passerelle que vous hébergez vous-même ne nécessite pas de compte Delino.
- OwnSand fonctionne également de manière autonome. Vous avez besoin d’un compte Delino, d’une organisation, d’un compte de facturation et d’au moins un appareil.
- SandRun utilise OwnSand. Il regroupe tous les travaux dans une seule file d’attente, ce qui permet à un job de CI et à une session de développement d’utiliser les mêmes appareils.
- SandCrew s’exécute dans des bacs à sable OwnSand ou des sessions de développement SandRun. SandFlow peut exécuter des commandes et des scripts sur OwnSand ou via SandRun, et faire appel aux agents de SandCrew. Pour suivre l’avancement du travail, ouvrez le produit qui l’a lancé.
- [Delino Console](/fr/guide/getting-started/console) gère les accès des équipes. La [Delino CLI](/fr/guide/getting-started/cli) permet aux scripts d’accéder à OwnSand, SandRun, SandCrew, SandFlow et au serveur MCP partagé.
- BYOA fonctionne de manière autonome. Il ne nécessite pas de compte Delino.

### Exemple : un serveur Linux et deux Mac

Une équipe dispose d’un serveur Linux et de deux Mac. Elle souhaite les utiliser pour l’intégration continue, les agents de programmation et les tests d’une application de bureau.

1. Le propriétaire crée une équipe dans Delino Console, [associe un compte de facturation](/fr/guide/accounts-billing#set-up-billing) pour OwnSand et SandRun, puis ajoute les trois ordinateurs en définissant des limites pour chacun.
2. Le propriétaire accorde à un membre de l’équipe un accès administrateur à SandRun. L’administrateur connecte GitHub dans la même organisation.
3. L’administrateur crée des profils d’exécuteur, par exemple `linux-build` avec une priorité élevée et `mac-test` avec une priorité plus faible.
4. Un développeur pousse un commit. Le workflow utilise l’étiquette `sandrun-linux-build` : SandRun crée donc un bac à sable sur le serveur Linux et y exécute le job.
5. Un agent de programmation sur un ordinateur portable doit tester une modification sous macOS. Il crée une session de développement, copie le projet dans le bac à sable et lance les tests sur l’un des Mac.
6. Les Mac sont occupés. Les demandes suivantes rejoignent donc la même file d’attente. SandRun traite en premier la demande dont la priorité est la plus élevée.
7. L’équipe héberge également Delino Gateway sur son propre serveur. Les agents de programmation utilisent un même alias de modèle pour leurs appels et l’administrateur leur attribue un budget. SandRun et OwnSand n’ont pas besoin de la passerelle, et la passerelle n’a pas besoin d’eux.

À la fin du mois, le compte de facturation indique la consommation d’OwnSand pour l’ensemble de ces travaux, ainsi que les frais SandRun des tâches de CI. OwnSand ne facture ni les appareils, ni les membres, ni la durée d’exécution des bacs à sable. Consultez la page [Tarifs et consommation](/fr/guide/accounts-billing/prices).

## Où sont conservées vos données

| Données                                                                            | Emplacement                                                                                                                                                          |
| ---------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Base de données, identités et clés des fournisseurs de Gateway en auto-hébergement | Votre installation de Delino Gateway. Consultez [Gateway Cloud](/fr/guide/gateway/cloud) pour les modes hébergé et hybride.                                          |
| Prompts et sessions d’un agent BYOA                                                | Sur l’ordinateur de l’utilisateur et chez le fournisseur de modèles de l’agent. Delino ne reçoit rien.                                                               |
| Disques des bacs à sable et instantanés locaux                                     | Sur l’appareil qui exécute le bac à sable.                                                                                                                           |
| Instantanés exportés                                                               | Dans un espace de stockage géré par Delino. Un instantané ne quitte un appareil que lorsque vous l’exportez.                                                         |
| Sorties des commandes interactives OwnSand et fichiers                             | Transmis directement entre votre ordinateur et l’appareil lorsque le réseau le permet. Sinon, un relais Delino les transmet sans les stocker.                        |
| Conversations SandCrew et modifications de fichiers affichées dans le chat         | SandCrew conserve la [transcription](/fr/guide/sandcrew/sessions) après la fermeture du bac à sable. L’agent envoie également du contexte au fournisseur de modèles. |
| Définitions des workflows, mémoire et résultats des étapes de SandFlow             | SandFlow conserve l’[historique des exécutions](/fr/guide/sandflow/runs) pour le propriétaire du workflow.                                                           |
| Originaux et documents générés dans Lino                                           | Lino les stocke dans votre compte. Lors d’un échange avec le modèle, des [extraits](/fr/guide/lino/memories) peuvent être envoyés au fournisseur.                    |
| Organisations, membres, appareils et liste des bacs à sable                        | Delino Accounts et les services produit que vous utilisez (OwnSand, SandRun, SandCrew, SandFlow, Gateway Cloud)                                                      |
| Comptes de facturation, consommation, crédit et factures                           | Delino Accounts. Paddle traite les paiements et conserve les informations de paiement.                                                                               |

## Code source et licences

Le code source se trouve dans le dépôt [delinoio/mono](https://github.com/delinoio/mono).

| Composant                                                                    | Licence                                    |
| ---------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                                               | Licence Apache 2.0                         |
| Delino CLI et les SDK                                                        | Licence Apache 2.0                         |
| BYOA                                                                         | Licence Apache 2.0                         |
| Consoles web, applications DeliDev et Lino                                   | Licence Apache 2.0                         |
| Serveurs hébergés                                                            | Functional Source License (`FSL-1.1-ALv2`) |
| Agent OwnSand sur l’appareil et son programme auxiliaire dans un bac à sable | Functional Source License (`FSL-1.1-ALv2`) |

Chaque version publiée sous la Functional Source License passe sous la licence Apache 2.0 deux ans après sa mise à disposition par Delino. Le fichier de licence de chaque version contient l’intégralité des conditions.

## Étapes suivantes

- Consultez la page [Premiers pas](/fr/guide/getting-started) pour choisir un produit et préparer votre compte.
- Pour signaler un problème ou demander de l’aide, envoyez un e-mail à [support@delino.io](mailto:support@delino.io) ou consultez [Obtenir de l’aide](/fr/guide/getting-started#get-help).
