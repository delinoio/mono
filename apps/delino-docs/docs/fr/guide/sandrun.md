# SandRun

SandRun exécute des tâches GitHub Actions, des sessions d’agents de programmation et des sessions de développement sur les appareils d’une organisation OwnSand. Chaque tâche ou session dispose d’un nouveau bac à sable, que SandRun supprime à la fin du travail.

SandRun s’adresse aux équipes qui possèdent déjà quelques machines et souhaitent les utiliser toutes pour n’importe quel type de travail. Les tâches d’intégration continue, les agents et les compilations partagent une même file d’attente. Ainsi, aucun appareil ne reste inactif parce qu’il est réservé à un type de travail alors que des travaux d’un autre type sont en attente.

## Types de travaux

| Travail                   | Mode de démarrage                                                                                        |
| ------------------------- | -------------------------------------------------------------------------------------------------------- |
| Tâches GitHub Actions     | Une tâche de workflow utilise l’étiquette d’un profil d’exécuteur.                                       |
| Sessions d’agents         | Claude Code, Cursor ou Devin demande un exécuteur pour une session.                                      |
| Sessions de développement | Un membre ou un agent de programmation crée un bac à sable pour compiler et tester sur un autre système. |

## Concepts

- Une **organisation** regroupe les membres, les paramètres et la file d’attente. Elle est liée à une seule organisation OwnSand, qui possède les appareils.
- Une **intégration** transmet des travaux à SandRun. Il s’agit d’une installation GitHub ou d’un compte auprès d’un fournisseur d’agents de programmation. Les sessions de développement ne nécessitent aucune intégration.
- Un **profil d’exécuteur** décrit un type d’exécuteur : le type de travail, le système d’exploitation invité, l’image, les ressources, les limites de durée et la priorité.
- Une **demande** correspond à une unité de travail : une tâche, une session d’agent ou une session de développement. Elle reste dans la file d’attente jusqu’à ce qu’un appareil dispose des ressources nécessaires.
- Un **exécuteur** est un bac à sable OwnSand que SandRun crée à partir d’un profil d’exécuteur. Il traite au maximum une demande et n’est jamais réutilisé.

Tous les travaux suivent le même parcours :

1. Un événement crée une demande pour un profil d’exécuteur, puis la demande entre dans la file d’attente.
2. SandRun demande un bac à sable à OwnSand. OwnSand sélectionne un appareil disposant de suffisamment de ressources libres.
3. SandRun prépare le bac à sable et lance le travail.
4. Le travail se termine et SandRun supprime le bac à sable ainsi que tous ses fichiers.

## Plateformes prises en charge

| Élément                         | Prise en charge                                                                                           |
| ------------------------------- | --------------------------------------------------------------------------------------------------------- |
| Systèmes invités des exécuteurs | Linux et macOS                                                                                            |
| Appareils                       | Tous les [appareils OwnSand](/fr/guide/ownsand). Les exécuteurs macOS nécessitent un Mac avec puce Apple. |
| CLI SandRun                     | Linux, macOS et Windows, sur `amd64` et `arm64`                                                           |
| Architecture d’un exécuteur     | Identique à celle de son appareil                                                                         |

## Limites actuelles

- Les exécuteurs ne peuvent pas utiliser Windows. La console affiche Windows comme système invité, mais vous ne pouvez pas enregistrer un profil utilisant ce système.
- Les tâches GitHub Actions nécessitent une organisation GitHub sur github.com. SandRun ne prend en charge ni les dépôts de comptes personnels ni GitHub Enterprise Server.
- Les sessions d’agents nécessitent un forfait du fournisseur qui inclut les exécuteurs auto-hébergés. Les sessions OpenAI Codex ne sont pas disponibles. La console répertorie OpenAI Codex parmi les fournisseurs, mais vous ne pouvez pas enregistrer de profil d’exécuteur pour ce fournisseur.
- La CLI fonctionne avec une clé API personnelle, qui ne permet d’utiliser que les sessions de développement. Utilisez la console pour toutes les autres tâches. Consultez la [référence de la CLI](/fr/guide/sandrun/cli).
- Les sessions de développement ne disposent ni d’un terminal interactif ni d’une entrée standard. Vous ne pouvez pas les suspendre ni rediriger un port.
- SandRun n’interrompt pas les travaux en cours pour faire de la place à des travaux plus prioritaires.
- SandRun n’envoie aucune notification et ne propose aucun webhook public.

## Coûts

SandRun ne vous facture rien dans cette version. OwnSand applique ses [tarifs d’utilisation](/fr/guide/accounts-billing/prices) habituels aux bacs à sable créés par SandRun. SandRun accède aux bacs à sable via le relais Delino. Les sorties de commandes et les transferts de fichiers des sessions de développement sont donc comptabilisés dans le volume de données du relais.

## Trouver une page

| Tâche                                                                          | Page                                                        |
| ------------------------------------------------------------------------------ | ----------------------------------------------------------- |
| Configurer SandRun et exécuter une première commande                           | [Démarrage rapide](/fr/guide/sandrun/quickstart)            |
| Associer ou changer l’organisation OwnSand                                     | [Liaison avec OwnSand](/fr/guide/sandrun/ownsand-link)      |
| Créer une image avec les outils nécessaires à vos travaux                      | [Images d’exécuteur](/fr/guide/sandrun/images)              |
| Définir les ressources, les limites de durée et les priorités                  | [Profils d’exécuteur](/fr/guide/sandrun/profiles)           |
| Exécuter des tâches d’intégration continue                                     | [GitHub Actions](/fr/guide/sandrun/github-actions)          |
| Exécuter Claude Code, Cursor ou Devin                                          | [Sessions d’agents](/fr/guide/sandrun/agent-sessions)       |
| Compiler et tester sur un autre système depuis votre ordinateur                | [Sessions de développement](/fr/guide/sandrun/dev-sessions) |
| Permettre à un agent de programmation d’utiliser des sessions de développement | [Serveur MCP](/fr/guide/sandrun/mcp)                        |
| Comprendre pourquoi un travail est en attente ou s’est terminé                 | [File d’attente et exécuteurs](/fr/guide/sandrun/queue)     |
| Gérer les membres, les clés et les paramètres                                  | [Organisation](/fr/guide/sandrun/organization)              |
| Consulter les commandes et les options                                         | [Référence de la CLI](/fr/guide/sandrun/cli)                |
| Utiliser des sessions de développement depuis un programme Go                  | [SDK Go](/fr/guide/sandrun/go-sdk)                          |
| Vérifier quelles données SandRun stocke et qui peut les consulter              | [Sécurité et données](/fr/guide/sandrun/security)           |
| Résoudre un problème                                                           | [Dépannage](/fr/guide/sandrun/troubleshooting)              |
