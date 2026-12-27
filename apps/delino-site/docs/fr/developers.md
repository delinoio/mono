---
title: Développeurs
description: Exécutez des passerelles d’IA, des bacs à sable privés sur machines virtuelles, des files d’attente CI et des agents de programmation pour applications de bureau sur votre propre matériel.
sidebar: false
outline: false
---

# Exécutez vos charges de travail d’IA, vos bacs à sable et vos tâches CI sur votre propre matériel

Utilisez chaque outil Delino séparément ou combinez-les pour créer une infrastructure d’exécution privée sous le contrôle de votre équipe.

[Consulter la documentation](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## Produits

### Delino Gateway

Offrez à vos applications un point de terminaison unique pour accéder à vos fournisseurs de modèles. Gérez les alias de modèles, les clés d’espace de travail, la rotation des identifiants, les budgets et la visibilité des requêtes sans modifier vos applications. Disponible en préversion de développement auto-hébergée sous licence Apache 2.0 et en préversion hébergée (Gateway Cloud).

[Consulter le guide Delino Gateway](https://docs.delino.io/guide/gateway)

### OwnSand

Transformez vos machines Linux, macOS et Windows en un cloud privé de bacs à sable. Chaque bac à sable s’exécute dans une machine virtuelle isolée dont le disque reste sur votre appareil. Gérez vos appareils et vos bacs à sable depuis la console web, la CLI Delino ou les SDK TypeScript et Go.

[Consulter le guide OwnSand](https://docs.delino.io/guide/ownsand)

### SandRun

Exécutez des tâches GitHub Actions et des sessions de développement interactives sur vos appareils OwnSand à partir d’une file d’attente unique avec gestion des priorités. Chaque tâche ou session dispose d’un nouveau bac à sable sur machine virtuelle, qui est automatiquement supprimé à la fin du travail.

[Consulter le guide SandRun](https://docs.delino.io/guide/sandrun)

### BYOA by Delino

Intégrez des agents de programmation — notamment OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI et OpenCode — à vos applications de bureau Tauri. Chaque utilisateur exécute l’agent avec ses propres identifiants et son propre abonnement grâce à la commande `byoa`, au plugin Tauri et aux composants React.

[Consulter le guide BYOA](https://docs.delino.io/guide/byoa)

## Comment les produits fonctionnent ensemble

- **Delino Gateway** fonctionne de manière autonome. Une passerelle auto-hébergée ne nécessite aucun compte Delino.
- **OwnSand** fonctionne de manière autonome avec votre compte Delino, votre organisation, votre compte de facturation et au moins un appareil enregistré.
- **SandRun** s’appuie sur OwnSand pour que les tâches CI et les sessions de développement partagent une même file d’attente et les mêmes machines.
- **BYOA by Delino** fonctionne de manière autonome et ne nécessite aucun compte Delino.

## Des licences transparentes

L’intégralité du code source se trouve dans [delinoio/mono](https://github.com/delinoio/mono).

| Composant                                                                                | Licence                                    |
| ---------------------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway, CLI Delino, SDK, BYOA et consoles web                                    | Licence Apache 2.0                         |
| Plans de contrôle hébergés, agent d’appareil et utilitaire pour système invité d’OwnSand | Functional Source License (`FSL-1.1-ALv2`) |

Chaque version publiée sous licence `FSL-1.1-ALv2` passe sous licence Apache 2.0 deux ans après sa publication.

Vous cherchez un assistant IA personnel pour vos notes, vos liens et votre veille au quotidien ? [Découvrez Lino](/fr/lino) ou consultez la page [Confidentialité et matériel](/fr/privacy) pour savoir où restent vos données.
