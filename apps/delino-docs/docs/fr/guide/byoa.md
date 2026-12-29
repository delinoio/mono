# BYOA

BYOA de Delino (« Bring Your Own Agent ») permet à une application de bureau d’exécuter un agent de programmation dont l’utilisateur dispose déjà, avec son compte et son forfait. Il prend en charge Codex, Claude Code, Grok Build, Antigravity CLI et OpenCode.

BYOA n’est pas un agent. Il ne fait aucun appel à un modèle et ne possède ni outils ni boucle d’agent. Il repère le programme installé de l’agent, le démarre, convertit ses messages dans un protocole commun et transmet ses demandes d’autorisation à l’utilisateur.

## À qui s’adresse BYOA ?

- **Développeurs d’applications :** ajoutez un agent de programmation à une application de bureau Tauri sans avoir besoin de votre propre agent, d’un compte auprès d’un fournisseur de modèles ou d’une clé API.
- **Personnes qui travaillent dans un terminal :** utilisez une seule commande, `byoa`, pour afficher les agents présents sur votre machine, vous y connecter et les exécuter.
- **Développeurs Go et TypeScript :** pilotez les agents depuis votre propre programme à l’aide du protocole ou des paquets Go.

## Éléments

| Élément                 | Rôle                                                                                                           | Où l’obtenir                                |
| ----------------------- | -------------------------------------------------------------------------------------------------------------- | ------------------------------------------- |
| `byoa`                  | La commande qui repère les agents, permet de s’y connecter et les exécute. `byoa serve` sert une application.  | GitHub Releases                             |
| `tauri-plugin-byoa`     | Le plugin Rust qui démarre `byoa` pour une application Tauri et définit ce que le contenu web peut faire.      | Une dépendance Git au dépôt `delinoio/mono` |
| `@delino/byoa-tauri`    | La liaison entre le contenu web et le plugin Rust.                                                             | npm                                         |
| `@delino/byoa-react`    | Des hooks et composants React pour la configuration, la connexion, l’exécution et les demandes d’autorisation. | npm                                         |
| `@delino/byoa-protocol` | Les types de messages et l’interface `Transport` pour votre propre client ou votre propre connexion.           | npm                                         |

Dans une application Tauri, les éléments interagissent dans cet ordre :

```text
React components -> @delino/byoa-tauri -> tauri-plugin-byoa -> byoa serve -> agent
```

## Concepts

- Un **agent** est un programme d’aide à la programmation fourni par un autre fournisseur, par exemple `codex` ou `claude`. L’agent conserve ses propres informations de connexion, paramètres et sessions.
- Une **exécution** correspond à un tour de conversation : une invite, les événements de l’agent et un résultat.
- Une **session** est une conversation. Chaque exécution renvoie un identifiant de session. Une exécution ultérieure peut reprendre la session à l’aide de cet identifiant.
- Une **demande d’autorisation** est une question que l’agent pose avant d’agir, par exemple avant d’exécuter une commande. L’utilisateur y répond.
- Une **politique** définit ce que l’application autorise : les répertoires dans lesquels une exécution peut démarrer et la possibilité pour un agent d’agir sans demander d’autorisation. Seul le code natif de l’application peut la définir.
- Une **connexion** correspond à un processus `byoa serve` qui sert une seule fenêtre. Sa politique reste la même du début à la fin.

## Plateformes prises en charge

- La commande `byoa` fonctionne sous Linux, macOS 12 ou version ultérieure et Windows, sur les architectures `amd64` et `arm64`.
- Le plugin Rust prend uniquement en charge Tauri `3.0.0-alpha.7`, sur ordinateur. Il ne prend pas en charge Tauri 2.
- Le paquet React nécessite React 19. Ses styles par défaut nécessitent un moteur de navigateur compatible avec la fonction CSS `light-dark()`, par exemple Chromium 123 ou Safari 17.5.

## Limites actuelles

- La commande `byoa` en est à la version `0.2.6` et les paquets npm à la version `0.1.5`.
- Les applications mobiles ne peuvent pas utiliser le plugin, car elles ne peuvent pas démarrer `byoa`.
- BYOA n’installe pas les agents et ne les met pas à jour. Les composants React affichent la commande d’installation à l’utilisateur.
- BYOA ne propose pas de champ pour saisir une clé API. Si un agent utilise déjà une clé API, il fonctionne et BYOA le signale.
- BYOA ne peut pas lancer la procédure de connexion de Claude Code ou d’OpenCode. L’utilisateur se connecte à l’aide du programme de l’agent.
- Une invite ne contient que du texte. Vous ne pouvez pas y joindre d’images ni de fichiers.
- BYOA ne transmet à l’utilisateur que les demandes d’autorisation de l’agent, pas ses autres questions.
- BYOA ne conserve pas de liste des conversations. Votre application stocke les identifiants de session dont elle a besoin.

BYOA ne nécessite pas de compte Delino. L’utilisation des modèles est imputée au forfait ou à la clé API de l’utilisateur. Tous les éléments sont sous licence Apache-2.0.

BYOA n’est affilié ni à OpenAI, ni à Anthropic, ni à xAI, ni à Google, ni au projet OpenCode.

## Trouvez votre tâche

| Tâche                                                                  | Page                                                        |
| ---------------------------------------------------------------------- | ----------------------------------------------------------- |
| Créer une petite application Tauri qui exécute un agent                | [Démarrage rapide](/fr/guide/byoa/quickstart)               |
| Installer `byoa` et l’utiliser dans un terminal                        | [Ligne de commande](/fr/guide/byoa/command-line)            |
| Voir les prérequis et les possibilités de chaque agent                 | [Agents pris en charge](/fr/guide/byoa/agents)              |
| Ajouter le plugin et définir la politique                              | [Intégration à Tauri](/fr/guide/byoa/tauri)                 |
| Inclure `byoa` dans votre programme d’installation                     | [Distribuer votre application](/fr/guide/byoa/distribution) |
| Utiliser les composants complets                                       | [Composants React](/fr/guide/byoa/react-components)         |
| Créer votre propre interface                                           | [Hooks React](/fr/guide/byoa/react-hooks)                   |
| Modifier les couleurs, le texte ou le balisage                         | [Styles et textes](/fr/guide/byoa/customization)            |
| Gérer les autorisations, l’annulation et les sessions                  | [Exécutions et autorisations](/fr/guide/byoa/runs)          |
| Écrire un client ou une connexion sans Tauri                           | [Protocole et transports](/fr/guide/byoa/protocol)          |
| Exécuter un agent depuis un programme Go                               | [Paquets Go](/fr/guide/byoa/go)                             |
| Consulter la documentation d’une commande ou d’une option              | [Référence des commandes](/fr/guide/byoa/command-reference) |
| Savoir quelles données sont stockées et lesquelles quittent la machine | [Sécurité et données](/fr/guide/byoa/security)              |
| Trouver la cause d’une erreur                                          | [Dépannage](/fr/guide/byoa/troubleshooting)                 |
