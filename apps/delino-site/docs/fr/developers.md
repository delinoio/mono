---
title: Développeurs
description: Choisissez une passerelle de modèles, exécutez vos tâches de CI et vos agents de programmation dans des bacs à sable privés ou automatisez un workflow avec SandFlow.
sidebar: false
outline: false
---

# Exécutez vos charges de travail d’IA, vos bacs à sable et vos tâches de CI sur votre propre matériel

Commencez avec une machine que vous contrôlez. Enregistrez-la une seule fois, puis utilisez-la pour une tâche de CI, une conversation avec un agent de programmation ou un workflow planifié. Vous pouvez également utiliser Delino Gateway ou BYOA sans enregistrer de machine.

[Ouvrir Delino Console](https://console.delino.io) · [Consulter la documentation](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## Produits

### Delino Gateway

Donnez à vos applications un point de terminaison unique pour tous vos fournisseurs de modèles. Gérez les alias de modèles, les clés virtuelles, la rotation des identifiants, les budgets et les journaux de requêtes sans modifier le code de vos applications. Disponible en version préliminaire auto-hébergée pour le développement sous licence Apache 2.0 et en version préliminaire hébergée (Gateway Cloud).

[Consulter le guide de Delino Gateway](https://docs.delino.io/guide/gateway) · [Ouvrir Gateway Cloud](https://console.delino.io/products/gateway)

### OwnSand

Transformez vos machines Linux, macOS et Windows en un cloud privé de bacs à sable. Chaque bac à sable s’exécute dans une machine virtuelle isolée dont le disque reste sur votre appareil. Gérez vos appareils dans la console web et utilisez vos bacs à sable depuis la console, l’interface en ligne de commande Delino CLI ou le SDK Go.

[Consulter le guide d’OwnSand](https://docs.delino.io/guide/ownsand) · [Ouvrir OwnSand](https://console.delino.io/products/ownsand)

### SandRun

Exécutez des tâches GitHub Actions sur vos appareils OwnSand à partir d’une file d’attente avec gestion des priorités. Chaque tâche dispose d’un nouveau bac à sable dans une machine virtuelle, qui est automatiquement supprimé à la fin du travail.

[Consulter le guide de SandRun](https://docs.delino.io/guide/sandrun) · [Ouvrir SandRun](https://console.delino.io/products/sandrun)

### SandCrew

Démarrez une session de programmation avec Claude Code ou OpenAI Codex en utilisant vos propres identifiants auprès du fournisseur ou ceux de votre organisation. Demandez à l’agent de rechercher la cause de l’échec d’un test, examinez les différences dans le code et répondez aux demandes d’autorisation dans la discussion. Mettez la session en pause et reprenez-la plus tard sans ouvrir de pull request.

[Ouvrir SandCrew](https://console.delino.io/products/sandcrew)

### SandFlow

Décrivez un objectif et ses contraintes en langage naturel ou écrivez un workflow TypeScript. Lancez-le manuellement, selon un calendrier ou en réponse à un événement. Par exemple, exécutez une commande de test, demandez à un agent d’analyser les échecs et attendez une approbation avant de poursuivre. L’historique des exécutions indique l’appareil, les tentatives et le résultat de chaque étape.

[Ouvrir SandFlow](https://console.delino.io/products/sandflow)

### DeliDev

Utilisez une seule application de bureau native pour poursuivre une conversation SandCrew, répondre à une demande d’autorisation, approuver une étape SandFlow, consulter les tâches SandRun en attente ou contrôler un bac à sable OwnSand. Elle peut aussi exécuter, via BYOA, les agents de programmation installés sur votre ordinateur. Ouvrez le même produit et la même organisation dans Delino Console lorsque vous avez besoin de l’interface web. Les versions mobiles sont en test interne.

[Télécharger DeliDev pour Linux, macOS ou Windows](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)

### Delino CLI

Les binaires publiés de la CLI n’intègrent pas de configuration Logto : `delino login` nécessite donc vos propres paramètres Logto pour la CLI. Utilisez une clé API distincte pour chaque service :

- Créez une clé API OwnSand personnelle ou d’organisation (`OWNSAND_API_KEY`) dans Delino Console pour afficher la liste des appareils et gérer les bacs à sable avec `delino ownsand` (et créez une clé personnelle `SANDRUN_API_KEY` dans la console pour les sessions de développement SandRun).
- Utilisez `delino sandcrew` (`SANDCREW_API_KEY`) pour gérer les sessions d’agents de programmation et `delino sandflow` (`SANDFLOW_API_KEY`) pour gérer les workflows à l’aide de clés créées via une session `delino login` configurée. Sans cette configuration, utilisez SandCrew et SandFlow dans [Delino Console](https://console.delino.io).
- Utilisez `delino mcp` pour exécuter le serveur MCP partagé entre les services configurés. Consultez les tâches GitHub Actions de SandRun dans [Delino Console](https://console.delino.io/products/sandrun).

[Installer Delino CLI](https://docs.delino.io/guide/getting-started/downloads) · [Configurer les clés API](https://docs.delino.io/guide/getting-started/downloads#access)

### BYOA by Delino

Intégrez à vos applications de bureau Tauri des agents de programmation tels qu’OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI et OpenCode. Chaque utilisateur exécute l’agent avec son propre compte et son propre abonnement grâce à la commande `byoa`, au plugin Tauri et aux composants React.

[Consulter le guide de BYOA](https://docs.delino.io/guide/byoa)

## Comment les produits fonctionnent ensemble

Dans [Delino Console](https://console.delino.io), choisissez une organisation et passez d’un produit à l’autre sans la quitter. Les liens vers les produits de cette page s’ouvrent dans votre organisation personnelle. Pour travailler en équipe, sélectionnez d’abord votre équipe dans la console, puis ouvrez-y le produit. Les propriétaires accordent séparément l’accès à chaque produit.

- **Delino Gateway** fonctionne de manière autonome. Une passerelle auto-hébergée ne nécessite aucun compte Delino.
- **OwnSand** fonctionne de manière autonome avec votre compte Delino, votre organisation, votre compte de facturation et au moins un appareil inscrit.
- **SandRun** s’appuie sur OwnSand pour planifier les tâches de CI GitHub Actions à partir d’une file d’attente avec gestion des priorités sur les mêmes machines.
- **SandCrew** exécute les sessions d’agents de programmation directement dans des bacs à sable OwnSand, ou dans des profils d’exécuteur SandRun hérités lorsqu’ils sont configurés. Un administrateur sélectionne les profils que l’équipe peut utiliser.
- **SandFlow** exécute les commandes de bac à sable sur OwnSand ou SandRun et confie les tâches des agents à SandCrew. Depuis une exécution, ouvrez la session associée pour voir ce que l’agent a fait.
- **DeliDev** et **Delino CLI** sont des clients. Vous n’avez pas besoin d’inscrire l’ordinateur que vous utilisez pour vous connecter à un bac à sable.
- **BYOA by Delino** fonctionne de manière autonome et ne nécessite aucun compte Delino.

[Configurer une organisation et la facturation](https://docs.delino.io/guide/getting-started) · [Gérer votre compte](https://accounts.delino.io)

## Licences

Le code source publié se trouve dans [delinoio/mono](https://github.com/delinoio/mono).

| Composant                                                                   | Licence                                    |
| --------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway auto-hébergé, DeliDev, Delino CLI, SDK, BYOA et consoles web | Licence Apache 2.0                         |
| Agent d’appareil et utilitaire invité d’OwnSand                             | Functional Source License (`FSL-1.1-ALv2`) |

Chaque version publiée sous licence `FSL-1.1-ALv2` passe sous licence Apache 2.0 deux ans après sa publication.

Vous cherchez un assistant IA personnel pour vos notes, vos liens et vos activités de suivi au quotidien ? [Découvrez Lino](/fr/lino) ou consultez la page [Confidentialité et matériel](/fr/privacy) pour savoir où sont conservées vos données.

Vous devez signaler un problème ou demander de l’aide ? Envoyez un e-mail à [support@delino.io](mailto:support@delino.io).
