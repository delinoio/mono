# SandRun

SandRun exécute des tâches GitHub Actions, des sessions d’agents de programmation et des sessions de développement sur les appareils d’une organisation OwnSand. Chaque tâche ou session dispose d’un nouvel environnement isolé, que SandRun supprime à la fin du travail.

SandRun s’adresse aux équipes qui possèdent déjà quelques machines et souhaitent toutes les utiliser pour tous les types de travaux. Les tâches d’intégration continue (CI), les agents et les compilations partagent une même file d’attente. Ainsi, aucun appareil ne reste inactif parce qu’il est réservé à un type de travail alors que des travaux d’un autre type sont en attente.

## Types de travaux

| Travail                   | Mode de démarrage                                                                                                |
| ------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| Tâches GitHub Actions     | Une tâche de workflow utilise l’étiquette d’un profil de runner.                                                 |
| Sessions d’agents         | Cursor ou Devin demande un runner pour une session.                                                              |
| Sessions de développement | Un membre ou un agent de programmation crée un environnement isolé pour compiler et tester sur un autre système. |

## Concepts

- Une **organisation** regroupe les membres, les paramètres et la file d’attente. Elle est liée à une organisation OwnSand, qui possède les appareils.
- Une **intégration** fournit du travail à SandRun. Il s’agit d’une installation GitHub ou d’un compte auprès d’un fournisseur d’agents de programmation. Les sessions de développement ne nécessitent aucune intégration.
- Un **profil de runner** décrit un type de runner : le type de travail, le système d’exploitation invité, l’image, les ressources, les limites de temps et la priorité.
- Une **demande** correspond à une unité de travail : une tâche, une session d’agent ou une session de développement. Elle reste dans la file d’attente jusqu’à ce qu’un appareil dispose de ressources suffisantes.
- Un **runner** est un environnement isolé OwnSand que SandRun crée à partir d’un profil de runner. Il traite au maximum une demande et n’est jamais réutilisé.

Tous les travaux suivent le même parcours :

1. Un événement crée une demande pour un profil de runner, et la demande rejoint la file d’attente.
2. SandRun demande un environnement isolé à OwnSand. OwnSand sélectionne un appareil qui dispose de suffisamment de ressources libres.
3. SandRun prépare l’environnement isolé et lance le travail.
4. Le travail se termine et SandRun supprime l’environnement isolé ainsi que tous ses fichiers.

## Plateformes prises en charge

| Élément                      | Prise en charge                                                                                                |
| ---------------------------- | -------------------------------------------------------------------------------------------------------------- |
| Systèmes invités des runners | Linux et macOS                                                                                                 |
| Appareils                    | Tous les [appareils OwnSand](/fr/guide/ownsand). Les runners macOS nécessitent un Mac équipé d’une puce Apple. |
| CLI SandRun                  | Linux, macOS et Windows, sur `amd64` et `arm64`                                                                |
| Architecture d’un runner     | Identique à celle de son appareil                                                                              |

## Limites actuelles

- Les runners ne peuvent pas utiliser Windows. La console propose Windows comme système invité, mais vous ne pouvez pas enregistrer un tel profil.
- Les tâches GitHub Actions nécessitent une organisation GitHub sur github.com. SandRun ne prend en charge ni les dépôts de comptes personnels ni GitHub Enterprise Server.
- Les sessions d’agents nécessitent un abonnement auprès du fournisseur qui inclut les runners auto-hébergés. Les sessions OpenAI Codex ne sont pas disponibles. La console répertorie OpenAI Codex parmi les fournisseurs, mais vous ne pouvez pas enregistrer de profil de runner pour ce fournisseur.
- La CLI utilise une clé d’API personnelle, qui ne fonctionne que pour les sessions de développement. Utilisez la console pour toutes les autres tâches. Consultez la [référence de la CLI](/fr/guide/sandrun/cli).
- Les sessions de développement ne disposent ni d’un terminal interactif ni d’une entrée standard. Vous ne pouvez pas les mettre en pause ni rediriger de port.
- SandRun n’interrompt pas les travaux en cours pour faire place à des travaux de priorité supérieure.
- SandRun n’envoie aucune notification et ne propose aucun webhook public.

## Coûts

Dans cette version, SandRun ne vous facture rien. OwnSand applique ses [tarifs d’utilisation](/fr/guide/accounts-billing/prices) habituels aux environnements isolés créés par SandRun. SandRun accède aux environnements isolés via le relais Delino. Les sorties de commandes et les transferts de fichiers des sessions de développement sont donc comptabilisés dans le volume de données transitant par le relais.

## Trouver une page

| Tâche                                                                          | Page                                                        |
| ------------------------------------------------------------------------------ | ----------------------------------------------------------- |
| Configurer SandRun et exécuter une première commande                           | [Démarrage rapide](/fr/guide/sandrun/quickstart)            |
| Lier une organisation OwnSand ou changer d’organisation                        | [Liaison avec OwnSand](/fr/guide/sandrun/ownsand-link)      |
| Créer une image avec les outils nécessaires à vos travaux                      | [Images de runners](/fr/guide/sandrun/images)               |
| Définir les ressources, les limites de temps et les priorités                  | [Profils de runners](/fr/guide/sandrun/profiles)            |
| Exécuter des tâches de CI                                                      | [GitHub Actions](/fr/guide/sandrun/github-actions)          |
| Exécuter Cursor ou Devin                                                       | [Sessions d’agents](/fr/guide/sandrun/agent-sessions)       |
| Compiler et tester sur un autre système depuis votre ordinateur                | [Sessions de développement](/fr/guide/sandrun/dev-sessions) |
| Permettre à un agent de programmation d’utiliser des sessions de développement | [Serveur MCP](/fr/guide/sandrun/mcp)                        |
| Comprendre pourquoi un travail est en attente ou s’est terminé                 | [File d’attente et runners](/fr/guide/sandrun/queue)        |
| Gérer les membres, les clés et les paramètres                                  | [Organisation](/fr/guide/sandrun/organization)              |
| Consulter les commandes et les options                                         | [Référence de la CLI](/fr/guide/sandrun/cli)                |
| Utiliser des sessions de développement depuis un programme Go                  | [SDK Go](/fr/guide/sandrun/go-sdk)                          |
| Découvrir ce que SandRun stocke et qui peut consulter ces données              | [Sécurité et données](/fr/guide/sandrun/security)           |
| Résoudre un problème                                                           | [Dépannage](/fr/guide/sandrun/troubleshooting)              |
