---
title: Confidentialité et matériel
description: Où sont conservées vos données dans Lino et les outils de développement Delino, et comment Delino sépare les autorisations et le contrôle du matériel.
sidebar: false
outline: false
---

# Confidentialité et limites du contrôle du matériel

Lorsque vous exécutez un bac à sable sur votre ordinateur, son disque reste en local. Cela ne signifie pas que toutes les données restent sur cet ordinateur. Les services Delino stockent les informations nécessaires à la coordination de votre travail, et les fournisseurs de modèles traitent les requêtes que vous leur envoyez.

## Où sont conservées vos données

| Données                                                                 | Lieu de conservation                                                                                                                                                                                                |
| ----------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Notes, liens, fichiers et documents générés enregistrés dans Lino       | Stockés par Delino dans le compte auquel vous êtes connecté, avec un accès réservé à ce compte. La suppression d’un souvenir supprime son contenu, ses notes, ses inférences et ses liens en une seule transaction. |
| Exécution des tâches en arrière-plan de Lino                            | Les tâches s’exécutent dans un bac à sable temporaire en lecture seule sur votre appareil OwnSand. Les bacs à sable n’ont accès ni à votre bureau ni à vos autres fichiers locaux.                                  |
| Disques des bacs à sable et instantanés locaux OwnSand                  | Ils restent sur l’appareil qui exécute le bac à sable. Un instantané ne quitte votre appareil que si vous l’exportez explicitement.                                                                                 |
| Sorties de commandes et transferts de fichiers des bacs à sable OwnSand | Les données sont transmises directement entre votre ordinateur et votre appareil lorsque le réseau le permet. Sinon, un relais Delino les transmet sans les stocker.                                                |
| Tâches et sessions de développement SandRun                             | SandRun gère la file d’attente et l’état des sessions. Les tâches s’exécutent dans des machines virtuelles sur vos appareils OwnSand.                                                                               |
| Conversations avec les agents SandCrew                                  | SandCrew stocke la transcription de la session. L’agent s’exécute dans un bac à sable et envoie des requêtes au fournisseur de modèles sélectionné.                                                                 |
| Flux de travail SandFlow                                                | SandFlow stocke les définitions des flux de travail, les déclencheurs, les révisions de la mémoire et l’historique des exécutions, y compris les approbations et les résultats des étapes.                          |
| Base de données, clés et journaux de Delino Gateway en auto-hébergement | Ils restent intégralement au sein de votre propre installation de Delino Gateway.                                                                                                                                   |
| Gateway Cloud                                                           | Le service hébergé stocke les paramètres de l’espace de travail, les identifiants chiffrés des fournisseurs et les relevés d’utilisation.                                                                           |
| Instructions et sessions des agents BYOA                                | Elles restent sur l’ordinateur de l’utilisateur et chez le fournisseur de modèles de l’agent. Delino ne reçoit rien.                                                                                                |
| Comptes de facturation, crédit et factures                              | Ils sont gérés dans [Delino Accounts](https://accounts.delino.io). Polar traite les paiements et conserve les données de paiement.                                                                                  |

## Accès aux différents produits

[Delino Accounts](https://accounts.delino.io) gère l’appartenance aux organisations et les rôles dans les produits. Vous connecter à Delino Console ou à DeliDev ne vous donne pas accès à tous les produits. Delino CLI utilise une clé API distincte pour chaque service. Chaque service vérifie vos autorisations avant de vous transmettre des données.

## Limites explicites de Lino

- **L’enregistrement ne déclenche jamais de tâche cachée :** lorsque vous enregistrez une note, un fichier ou un lien, Lino stocke l’original sans récupérer le contenu de l’URL ni lancer de tâche d’IA.
- **Lecture seule dès la conception :** Lino exécute les interactions avec le modèle dans un bac à sable en lecture seule. Il ne peut pas contrôler votre bureau, modifier vos applications locales, effectuer des achats ni envoyer de messages externes en votre nom.
- **La provenance reste visible :** les fichiers originaux, vos notes personnelles et les interprétations de Lino sont stockés séparément, et les synthèses contiennent des liens vers les sources sur lesquelles elles s’appuient.
- **Aucune donnée locale n’est supprimée à votre insu :** par défaut, la désinstallation de Lino Desktop laisse intact le service OwnSand existant. Avant toute suppression d’OwnSand, les données locales concernées sont toujours affichées.

## Sécurité et transparence

- [Delino Docs](https://docs.delino.io) propose des guides publics pour Delino Gateway, OwnSand, SandRun et BYOA by Delino.
- Le code source et les sommes de contrôle des versions publiées (`SHA256SUMS`) sont disponibles sur [GitHub](https://github.com/delinoio/mono).

Apprenez-en plus [sur Delino](/fr/about), découvrez [Lino](/fr/lino) ou consultez les [outils de développement](/fr/developers).
