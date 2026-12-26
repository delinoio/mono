# Introduction

Delino développe des outils pour les équipes de développement qui exécutent des charges de travail d’IA, des bacs à sable et des tâches d’intégration continue (CI) sur leur propre matériel. Delino Gateway, OwnSand et BYOA fonctionnent chacun de manière autonome. SandRun s’appuie sur OwnSand pour exécuter ses tâches.

## Produits

| Produit                                              | Fonction                                                                                                                                                     |
| ---------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| [Delino Gateway](/fr/guide/gateway)                  | Offrez à vos applications un point d’accès unique à vos fournisseurs de modèles. Vous gérez les routes, les clés et les budgets.                             |
| [OwnSand](/fr/guide/ownsand)                         | Transformez vos appareils Linux, macOS et Windows en un cloud privé de bacs à sable.                                                                         |
| [SandRun](/fr/guide/sandrun)                         | Exécutez des tâches GitHub Actions, des sessions d’agents de programmation et des sessions de développement sur les appareils de votre organisation OwnSand. |
| [BYOA](/fr/guide/byoa)                               | Intégrez un agent de programmation à une application de bureau en utilisant les identifiants et l’abonnement de l’utilisateur.                               |
| [Comptes et facturation](/fr/guide/accounts-billing) | Utilisez un seul compte pour les services hébergés et réglez leur utilisation avec du crédit prépayé.                                                        |

### Delino Gateway

Utilisez Delino Gateway lorsque plusieurs applications ou équipes font appel à des fournisseurs de modèles. Chaque application reçoit une clé d’espace de travail et appelle un alias de modèle. Vous pouvez changer le fournisseur, le modèle ou les identifiants associés à un alias sans modifier les applications. Vous pouvez également définir des budgets et consulter chaque requête.

Delino Gateway est disponible en version préliminaire de développement. Vous l’hébergez sur un serveur Linux avec une base de données PostgreSQL. Delino propose également une version préliminaire hébergée, [Gateway Cloud](/fr/guide/gateway), qui nécessite un compte Delino.

### OwnSand

Utilisez OwnSand lorsque des personnes ou des programmes ont besoin de machines isolées pour une courte durée et que vous disposez d’ordinateurs ayant des ressources disponibles. Chaque bac à sable est une machine virtuelle qui s’exécute sur l’un de vos appareils. Vous pouvez créer, utiliser et supprimer des bacs à sable depuis la console, avec l’outil en ligne de commande ou avec un SDK.

Delino héberge le plan de contrôle. Celui-ci sélectionne un appareil pour chaque bac à sable et en contrôle l’accès. Les bacs à sable eux-mêmes s’exécutent toujours sur vos appareils.

### SandRun

Utilisez SandRun lorsque les appareils doivent traiter une file d’attente de travaux : tâches de CI, agents de programmation et compilations sur un autre système d’exploitation. SandRun crée un bac à sable OwnSand pour chaque tâche ou session et le supprime une fois le travail terminé.

### BYOA

Utilisez BYOA de Delino (« Bring Your Own Agent ») lorsque vous développez une application de bureau qui doit exécuter un agent de programmation, comme Codex ou Claude Code. BYOA détecte l’agent sur l’ordinateur de l’utilisateur, le lance et affiche ses demandes d’autorisation. Il comprend un outil en ligne de commande, un plugin Tauri et des composants React.

## Comment les produits fonctionnent ensemble

- Delino Gateway fonctionne de manière autonome. Si vous hébergez vous-même la passerelle, vous n’avez pas besoin de compte Delino.
- OwnSand fonctionne également de manière autonome. Vous avez besoin d’un compte Delino, d’une organisation, d’un compte de facturation et d’au moins un appareil.
- SandRun s’appuie sur OwnSand. Il utilise une file d’attente unique pour tous les travaux, ce qui permet à une tâche de CI et à une session d’agent d’utiliser les mêmes appareils.
- BYOA fonctionne de manière autonome. Il ne nécessite pas de compte Delino.

### Exemple : un serveur Linux et deux Mac

Une équipe dispose d’un serveur Linux et de deux Mac. Elle souhaite les utiliser pour la CI, pour les agents de programmation et pour les tests d’une application de bureau.

1. Un administrateur crée une organisation OwnSand, y associe un compte de facturation et ajoute les trois ordinateurs comme appareils. Il définit la part des ressources de chaque ordinateur que les bacs à sable peuvent utiliser.
2. L’administrateur crée une organisation SandRun, l’associe à l’organisation OwnSand et connecte GitHub.
3. L’administrateur crée des profils d’exécuteur, par exemple `linux-build` avec une priorité élevée et `mac-test` avec une priorité plus faible.
4. Un développeur pousse un commit. Le workflow utilise l’étiquette `sandrun-linux-build`. SandRun crée donc un bac à sable sur le serveur Linux et y exécute la tâche.
5. Un agent de programmation sur un ordinateur portable doit tester une modification sous macOS. Il crée une session de développement, copie le projet dans le bac à sable et exécute les tests sur l’un des Mac.
6. Les Mac sont occupés. Les demandes suivantes sont placées dans la même file d’attente et SandRun traite d’abord la demande dont la priorité est la plus élevée.
7. L’équipe exécute également Delino Gateway sur son propre serveur. Les agents de programmation appellent un même alias de modèle et l’administrateur leur attribue un budget. SandRun et OwnSand n’ont pas besoin de la passerelle, et la passerelle n’a pas besoin d’eux.

À la fin du mois, le compte de facturation indique la consommation OwnSand pour l’ensemble de ces travaux. OwnSand ne facture ni les appareils, ni les membres, ni la durée d’exécution des bacs à sable. Consultez la page [Tarifs et consommation](/fr/guide/accounts-billing/prices).

## Où résident vos données

| Données                                                            | Emplacement                                                                                                                                   |
| ------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------- |
| Base de données de la passerelle, identités, clés des fournisseurs | Votre installation Delino Gateway.                                                                                                            |
| Prompts et sessions d’un agent dans BYOA                           | Sur l’ordinateur de l’utilisateur et chez le fournisseur de modèles de l’agent. Delino ne reçoit rien.                                        |
| Disques des bacs à sable et instantanés locaux                     | Sur l’appareil qui exécute le bac à sable.                                                                                                    |
| Instantanés exportés                                               | Dans un espace de stockage géré par Delino. Un instantané ne quitte un appareil que lorsque vous l’exportez.                                  |
| Sorties des commandes et contenu des fichiers                      | Transmis directement entre votre ordinateur et l’appareil lorsque le réseau le permet. Sinon, un relais Delino les transmet sans les stocker. |
| Organisations, membres, appareils et liste des bacs à sable        | Dans les plans de contrôle d’OwnSand et de SandRun, hébergés par Delino.                                                                      |
| Comptes de facturation, consommation, crédit et factures           | Dans Delino Accounts. Polar traite les paiements et conserve les informations de paiement.                                                    |

## Code source et licences

Le code source se trouve dans le dépôt [delinoio/mono](https://github.com/delinoio/mono).

| Composant                                                                    | Licence                                    |
| ---------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                                               | Licence Apache 2.0                         |
| Outils en ligne de commande OwnSand et SandRun et SDK                        | Licence Apache 2.0                         |
| BYOA                                                                         | Licence Apache 2.0                         |
| Consoles web                                                                 | Licence Apache 2.0                         |
| Serveurs hébergés                                                            | Functional Source License (`FSL-1.1-ALv2`) |
| Agent OwnSand sur l’appareil et son programme auxiliaire dans un bac à sable | Functional Source License (`FSL-1.1-ALv2`) |

Chaque version publiée sous la Functional Source License passe sous licence Apache 2.0 deux ans après sa mise à disposition par Delino. Le fichier de licence de chaque version contient l’intégralité des conditions.

## Étapes suivantes

- Consultez la page [Premiers pas](/fr/guide/getting-started) pour choisir un produit et préparer votre compte.
