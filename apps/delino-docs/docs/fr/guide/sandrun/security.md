# Sécurité et données

SandRun gère les tâches et vos appareils les exécutent. Cette page explique où vont les données, qui peut les lire et comment remplacer les identifiants.

## Où les tâches s’exécutent

- Chaque tâche ou session s’exécute dans sa propre machine virtuelle sur un appareil de votre organisation OwnSand. SandRun n’exécute aucun code client sur ses serveurs.
- SandRun utilise chaque bac à sable pour une seule tâche ou session, puis le supprime avec son disque.
- Un exécuteur peut se connecter à Internet. Il ne peut pas se connecter à l’appareil ni à son réseau local.
- Les commandes et les tâches s’exécutent en tant que `root` dans la machine virtuelle, et non sur l’appareil.

## Ce que SandRun conserve

| Données                                                                                | Conservation par SandRun                                             |
| -------------------------------------------------------------------------------------- | -------------------------------------------------------------------- |
| Paramètres et profils d’exécuteur                                                      | Jusqu’à ce que vous les supprimiez ou supprimiez l’organisation      |
| Clé API personnelle                                                                    | Uniquement une empreinte et les premiers caractères pour l’affichage |
| Requêtes et exécuteurs : horodatages, états, appareil, nom du dépôt et nom de la tâche | Au moins 30 jours après leur fin                                     |
| Libellés des sessions de développement                                                 | Avec la requête                                                      |
| Événements d’audit                                                                     | 90 jours                                                             |
| Commandes, variables d’environnement, sorties et fichiers                              | Non conservés                                                        |

Les commandes, les sorties et les fichiers des sessions de développement transitent par le service SandRun lors des échanges avec l’appareil. Les connexions sont chiffrées, mais SandRun traite les données en mémoire pour les transmettre. SandRun ne les conserve pas et ne les consigne pas dans les journaux. Ne mettez pas de secrets dans les noms ou les libellés.

## Données chez les autres services

- **GitHub Actions :** l’exécuteur envoie les journaux, les caches et les artefacts d’une tâche directement à GitHub.
- **OwnSand :** les instantanés exportés sont conservés dans l’espace de stockage de Delino. Toutes les autres données des bacs à sable restent sur les appareils.

## Identifiants

| Identifiant                                                  | Qui peut le lire                                                                                  |
| ------------------------------------------------------------ | ------------------------------------------------------------------------------------------------- |
| Identifiant d’enregistrement d’un exécuteur auprès de GitHub | Le code de la tâche. Cet identifiant n’est valable que pour un seul exécuteur et une seule tâche. |
| Clé API personnelle                                          | La personne qui l’a créée, uniquement au moment de sa création                                    |

Une session de développement ne reçoit aucun identifiant de SandRun. Elle ne contient que ce que vous y copiez ou lui transmettez.

SandRun utilise les appareils OwnSand de la même organisation. Vous n’avez donc pas besoin de lui communiquer de clé API OwnSand.

## Qui peut voir quoi

- Les membres de SandRun peuvent voir les requêtes, les noms des dépôts et des tâches, les libellés des sessions de développement et les événements d’audit. Les sessions qu’un autre produit démarre pour votre compte n’apparaissent ni dans la liste des sessions ni dans la file d’attente de SandRun.
- Seul le propriétaire d’une session de développement peut y exécuter des commandes et y lire des fichiers. Cette règle s’applique aussi aux administrateurs.
- Les membres et les clés API de l’organisation ne permettent pas d’exécuter de commandes dans les bacs à sable des exécuteurs via OwnSand. Une personne disposant de droits d’administrateur sur un appareil peut lire le contenu des bacs à sable qui s’y trouvent. N’accordez ces droits qu’aux personnes à qui vous faites confiance pour l’ensemble des tâches.

## Recommandations

1. N’enregistrez pas d’identifiants dans les modèles. Toutes les tâches qui utilisent le modèle peuvent les lire.
2. Choisissez des durées de validité courtes pour les clés API personnelles et utilisez une clé par programme.
3. N’exécutez pas de tâches pour des dépôts publics, sauf si vous acceptez qu’un fork puisse exécuter du code sur vos appareils. Consultez la page [GitHub Actions](/fr/guide/sandrun/github-actions).
4. Consultez régulièrement les [événements d’audit](/fr/guide/sandrun/organization).

## Remplacer un identifiant

| Identifiant         | Marche à suivre                                                                                                                                                   |
| ------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Clé API personnelle | Créez une clé, configurez vos programmes pour qu’ils l’utilisent, puis révoquez l’ancienne clé. Consultez la page [Organisation](/fr/guide/sandrun/organization). |
| GitHub App          | Aucune action nécessaire. SandRun crée un nouvel enregistrement pour chaque exécuteur.                                                                            |

Si une clé API personnelle a été divulguée, révoquez-la en premier lieu. Les programmes qui l’utilisent cessent de fonctionner jusqu’à ce que vous leur fournissiez une nouvelle clé.

## Accès au réseau

| Depuis                           | Vers                                                                                           |
| -------------------------------- | ---------------------------------------------------------------------------------------------- |
| Votre ordinateur (CLI, MCP, SDK) | `https://sandrun.api.delino.io`                                                                |
| Navigateur                       | `https://console.delino.io`, `https://sandrun.api.delino.io` et la page de connexion de Delino |
| Exécuteur pour GitHub Actions    | GitHub et les serveurs utilisés par vos tâches                                                 |

SandRun ne se connecte jamais directement à votre réseau. Il utilise la connexion ouverte par l’agent OwnSand de l’appareil.

## Signaler un problème de sécurité

Ne signalez pas un problème de sécurité en public. [Envoyez un signalement privé sur GitHub](https://github.com/delinoio/mono/security/advisories/new).
