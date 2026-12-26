# Sécurité et données

SandRun pilote les tâches et vos appareils les exécutent. Cette page explique où vont les données, qui peut les lire et comment remplacer les identifiants.

## Où les tâches s’exécutent

- Chaque tâche ou session s’exécute dans sa propre machine virtuelle sur un appareil de votre organisation OwnSand. SandRun n’exécute aucun code client sur ses serveurs.
- SandRun utilise un bac à sable pour une seule tâche ou session, puis le supprime avec son disque.
- Un runner peut se connecter à Internet. Il ne peut pas se connecter à l’appareil ni à son réseau local.
- Les commandes et les tâches s’exécutent en tant que `root` dans la machine virtuelle, et non sur l’appareil.

## Ce que SandRun stocke

| Données                                                                          | Stockage par SandRun                                              |
| -------------------------------------------------------------------------------- | ----------------------------------------------------------------- |
| Organisation, membres, invitations, paramètres et profils de runners             | Jusqu’à leur suppression ou à celle de l’organisation             |
| Clé API OwnSand et identifiants des fournisseurs                                 | Chiffrés, jusqu’à leur remplacement ou leur suppression           |
| Clés API personnelles et liens d’invitation                                      | Uniquement un hachage et les premiers caractères pour l’affichage |
| Requêtes et runners : horaires, états, appareil, nom du dépôt et nom de la tâche | Au moins 30 jours après leur fin                                  |
| Libellés des sessions de développement                                           | Avec la requête                                                   |
| Événements d’audit                                                               | 90 jours                                                          |
| Commandes, variables d’environnement, sorties et fichiers                        | Aucun stockage                                                    |

Les commandes, les sorties et les fichiers des sessions de développement transitent par le service SandRun dans les deux sens entre votre ordinateur et l’appareil. Les connexions sont chiffrées, mais SandRun traite les données en mémoire pour les transmettre. SandRun ne les stocke pas et ne les consigne pas dans ses journaux. Ne mettez pas de secrets dans les noms ou les libellés.

## Données auprès d’autres services

- **GitHub Actions :** le runner envoie les journaux, les caches et les artefacts d’une tâche directement à GitHub.
- **Sessions d’agent :** le programme de l’agent envoie le contenu de la session, par exemple les fichiers, les sorties de commandes et les captures d’écran, à son fournisseur. Les politiques du fournisseur s’appliquent.
- **OwnSand :** les instantanés exportés sont stockés dans l’espace de stockage de Delino. Toutes les autres données des bacs à sable restent sur les appareils.

## Identifiants

| Identifiant                         | Qui peut le lire                                                                                                             |
| ----------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| Clé API OwnSand                     | Personne après son enregistrement. SandRun l’utilise pour créer des bacs à sable. Elle n’est jamais présente dans un runner. |
| Clé d’environnement Claude Code     | Personne. Un runner reçoit un identifiant valable pour une seule session.                                                    |
| Jeton API Devin                     | Personne. Il n’est jamais présent dans un runner.                                                                            |
| Clé API de compte de service Cursor | Personne. Elle n’est jamais présente dans un runner.                                                                         |
| Jeton de session Cursor             | Le code exécuté dans cette session Cursor. Il ne fonctionne que pour cette session.                                          |
| Jeton d’outpost Devin               | Le code exécuté dans une session Devin                                                                                       |
| Enregistrement d’un runner GitHub   | Le code exécuté dans la tâche. L’enregistrement est valable pour un seul runner et une seule tâche.                          |
| Clé API personnelle                 | La personne qui l’a créée, au moment de sa création                                                                          |

Une session de développement ne reçoit aucun identifiant de SandRun. Elle contient uniquement ce que vous y copiez ou lui transmettez.

## Qui peut voir quoi

- Tous les membres de l’organisation SandRun peuvent voir les requêtes, les noms des dépôts et des tâches, les libellés des sessions de développement et les événements d’audit.
- Seul le propriétaire d’une session de développement peut y exécuter des commandes et y lire des fichiers. Cette règle s’applique aussi aux administrateurs.
- Les membres et les clés API de l’organisation **OwnSand** peuvent exécuter des commandes dans tous les bacs à sable. Une personne disposant d’un accès administrateur à un appareil peut lire le contenu des bacs à sable qui s’y trouvent. N’accordez cet accès qu’aux personnes à qui vous faites confiance pour l’ensemble de vos travaux.

## Recommandations

1. Utilisez une clé API OwnSand, un compte fournisseur et un outpost distincts pour SandRun.
2. N’enregistrez pas d’identifiants dans les modèles. Toutes les tâches et sessions qui utilisent le modèle peuvent les lire.
3. Choisissez des durées de validité courtes pour les clés API personnelles et utilisez une clé par programme.
4. N’exécutez pas de tâches pour des dépôts publics, sauf si vous acceptez qu’un fork puisse exécuter du code sur vos appareils. Consultez [GitHub Actions](/fr/guide/sandrun/github-actions).
5. Pour Claude Code, Cursor et Devin, limitez les personnes autorisées à démarrer des sessions dans les paramètres du fournisseur.
6. Consultez régulièrement les [événements d’audit](/fr/guide/sandrun/organization).

## Remplacer un identifiant

| Identifiant                | Étapes                                                                                                                                                                                   |
| -------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Clé API OwnSand            | Créez une clé dans OwnSand, sélectionnez **Remplacer la clé API** dans **Intégrations**, puis révoquez l’ancienne clé. Consultez [Liaison avec OwnSand](/fr/guide/sandrun/ownsand-link). |
| Identifiant du fournisseur | Créez un identifiant auprès du fournisseur, sélectionnez **Modifier** pour l’intégration, saisissez la nouvelle valeur, puis révoquez l’ancien identifiant.                              |
| Clé API personnelle        | Créez une clé, mettez à jour vos programmes, puis révoquez l’ancienne clé. Consultez [Organisation](/fr/guide/sandrun/organization).                                                     |
| Application GitHub         | Aucune action requise. SandRun crée un nouvel enregistrement pour chaque runner.                                                                                                         |

Si un identifiant a été divulgué à d’autres personnes, révoquez-le d’abord. L’exécution des tâches et des sessions s’interrompt jusqu’à ce que vous saisissiez le nouvel identifiant.

## Accès réseau

| Origine                          | Destination                                                                                    |
| -------------------------------- | ---------------------------------------------------------------------------------------------- |
| Votre ordinateur (CLI, MCP, SDK) | `https://sandrun.api.delino.io`                                                                |
| Navigateur                       | `https://sandrun.delino.io`, `https://sandrun.api.delino.io` et la page de connexion de Delino |
| Runner pour GitHub Actions       | GitHub et les serveurs utilisés par vos tâches                                                 |
| Runner pour les sessions d’agent | Le fournisseur, votre hébergeur Git et les serveurs utilisés par la session                    |

SandRun ne se connecte jamais directement à votre réseau. Il utilise la connexion ouverte par l’agent OwnSand de l’appareil.

## Signaler un problème de sécurité

N’ouvrez pas de ticket public. [Envoyez un signalement privé sur GitHub](https://github.com/delinoio/mono/security/advisories/new).
