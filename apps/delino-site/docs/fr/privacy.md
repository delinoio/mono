---
title: Confidentialité et matériel
description: Où sont conservées vos données dans Lino et les outils de développement de Delino, et comment Delino sépare les autorisations du contrôle du matériel.
sidebar: false
outline: false
---

# Confidentialité et limites d’accès au matériel

Les logiciels Delino reposent sur une règle simple : exécuter vos tâches et conserver vos données sensibles sur des machines que vous contrôlez, et rendre explicites toutes les limites des autorisations.

## Où sont conservées vos données

| Données                                                                 | Emplacement                                                                                                                                                                                                         |
| ----------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Notes, liens, fichiers et documents générés enregistrés dans Lino       | Stockés par Delino dans le compte auquel vous êtes connecté, avec un accès réservé à ce compte. La suppression d’un souvenir supprime son contenu, ses notes, ses inférences et ses liens en une seule transaction. |
| Exécution des tâches en arrière-plan de Lino                            | S’effectue dans un bac à sable temporaire en lecture seule sur votre appareil OwnSand. Les bacs à sable n’ont accès ni à votre bureau ni à vos autres fichiers locaux.                                              |
| Disques des bacs à sable et instantanés locaux d’OwnSand                | Restent sur l’appareil qui exécute le bac à sable. Un instantané ne quitte votre appareil que si vous l’exportez explicitement.                                                                                     |
| Sorties de commandes et transferts de fichiers des bacs à sable         | Transmis directement entre votre ordinateur et votre appareil lorsque le réseau le permet ; sinon, ils transitent par un relais Delino sans y être stockés.                                                         |
| Base de données, clés et journaux de Delino Gateway en auto-hébergement | Restent intégralement dans votre propre installation de Delino Gateway.                                                                                                                                             |
| Requêtes et sessions des agents BYOA                                    | Restent sur l’ordinateur de l’utilisateur et chez le fournisseur du modèle de l’agent. Delino ne reçoit rien.                                                                                                       |
| Comptes de facturation, crédit et factures                              | Gérés dans [Delino Accounts](https://accounts.delino.io). Polar traite les paiements et conserve les informations de paiement.                                                                                      |

## Limites explicites dans Lino

- **L’enregistrement ne déclenche jamais de tâche cachée :** lorsque vous enregistrez une note, un fichier ou un lien, Lino conserve l’original sans récupérer le contenu de l’URL ni lancer de tâche d’IA.
- **Lecture seule dès la conception :** Lino exécute chaque tour du modèle dans un bac à sable en lecture seule. Il ne peut pas contrôler votre bureau, modifier vos applications locales, effectuer des achats ni envoyer de messages externes en votre nom.
- **La provenance reste visible :** les fichiers originaux, vos notes personnelles et les interprétations de Lino sont stockés séparément. Les synthèses contiennent des liens vers les éléments sur lesquels elles s’appuient.
- **Aucune suppression locale à votre insu :** par défaut, la désinstallation de Lino Desktop laisse intact tout service OwnSand existant. Avant la suppression d’OwnSand, les données locales concernées sont toujours affichées.

## Sécurité et transparence

- [Delino Docs](https://docs.delino.io) propose des guides publics pour Delino Gateway, OwnSand, SandRun et BYOA by Delino.
- Le code source et les sommes de contrôle des versions publiées (`SHA256SUMS`) sont disponibles sur [GitHub](https://github.com/delinoio/mono).

En savoir plus [sur Delino](/fr/about), découvrir [Lino](/fr/lino) ou consulter les [outils de développement](/fr/developers).
