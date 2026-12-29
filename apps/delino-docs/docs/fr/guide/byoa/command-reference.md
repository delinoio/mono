# Référence des commandes

Cette page répertorie les commandes, les options, les codes de sortie et les variables d’environnement de `byoa`. Pour les tâches courantes, consultez la page [Ligne de commande](/fr/guide/byoa/command-line).

`byoa <command> --help` affiche les options d’une commande. Les options peuvent précéder ou suivre les arguments. Les syntaxes `--flag value` et `--flag=value` sont équivalentes. Après `--`, tout est considéré comme un argument.

Les noms des agents sont `codex`, `claude-code`, `grok`, `antigravity` et `opencode`.

## Options communes à toutes les commandes

Ces options fonctionnent avec `status`, `login`, `logout`, `run` et `serve` :

| Option                        | Valeur par défaut                         | Fonction                                                                                                          |
| ----------------------------- | ----------------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `--agent-path <agent>=<path>` | [Recherche](/fr/guide/byoa/agents#search) | Utilise cet exécutable pour l’agent. Le chemin doit être absolu. Répétez l’option pour spécifier d’autres agents. |
| `--log-level <level>`         | `warn`, et `info` pour `serve`            | Niveau de journalisation sur stderr : `debug`, `info`, `warn` ou `error`.                                         |

## byoa status

```sh
byoa status [--json]
```

Affiche une ligne par agent avec son nom, sa version et son état.

| Option   | Valeur par défaut | Fonction                                                                                        |
| -------- | ----------------- | ----------------------------------------------------------------------------------------------- |
| `--json` | Désactivée        | Affiche un seul objet JSON contenant l’[état des agents](/fr/guide/byoa/protocol#agent-status). |

Le code de sortie est 0 même si aucun agent n’est prêt.

## byoa login

```sh
byoa login [--device-code] <agent>
```

Lance la procédure de connexion de l’agent, affiche la page ou le code sur stderr et attend la fin de la procédure.

| Option          | Valeur par défaut                          | Fonction                                                                               |
| --------------- | ------------------------------------------ | -------------------------------------------------------------------------------------- |
| `--device-code` | Désactivée. Grok utilise toujours un code. | Permet de se connecter avec un code à usage unique. Fonctionne avec `codex` et `grok`. |

Pour `claude-code` et `opencode`, la commande échoue et affiche la commande de connexion de l’agent.

## byoa logout

```sh
byoa logout <agent>
```

Déconnecte l’agent pour tous les programmes qui utilisent la même installation. Cette commande fonctionne avec `codex`, `grok` et `antigravity`. Elle ne demande pas de confirmation.

## byoa run

```sh
byoa run [flags] <prompt>
```

Exécute un tour. La réponse est envoyée sur stdout et tout le reste sur stderr. Si vous fournissez plusieurs arguments, ils sont réunis en une seule invite, séparés par des espaces. L’invite `-` indique qu’il faut lire stdin jusqu’à la fin.

| Option                           | Valeur par défaut            | Fonction                                                        |
| -------------------------------- | ---------------------------- | --------------------------------------------------------------- |
| `--agent`                        | `codex`                      | Agent à utiliser.                                               |
| `--dir`                          | Répertoire courant           | Répertoire de travail. Le chemin peut être relatif.             |
| `--model`                        | Modèle par défaut de l’agent | Nom du modèle de l’agent.                                       |
| `--session`                      | Nouvelle session             | Poursuit la session portant cet identifiant.                    |
| `--auto-approve`                 | Désactivée                   | Permet à l’agent d’agir sans demander d’autorisation.           |
| `--allow-codex-persistent-rules` | Désactivée                   | Propose des autorisations permanentes pour les commandes Codex. |
| `--no-color`                     | Désactivée                   | Désactive l’affichage en couleur.                               |

`byoa` ne demande une autorisation que si stdin et stderr sont des terminaux et que stdin ne contient pas l’invite. Dans le cas contraire, il refuse la demande. Si l’agent ne propose aucune option pour la refuser, `byoa` interrompt l’exécution avec une erreur.

Avec `--allow-codex-persistent-rules`, vous pouvez autoriser le préfixe de commande complet affiché dans l’option. Codex enregistre cette autorisation de façon permanente pour toutes ses sessions et tous ses projets, y compris pour les commandes correspondantes qui comportent des arguments supplémentaires.

`byoa` supprime les caractères de contrôle du texte d’un agent avant de l’afficher. Lorsqu’une description comporte plusieurs lignes, chaque ligne après la première commence par `|`.

## byoa serve

```sh
byoa serve --stdio [flags]
```

Met le [protocole](/fr/guide/byoa/protocol) à la disposition d’une application via stdin et stdout jusqu’à la fermeture de stdin.

| Option                           | Valeur par défaut                          | Fonction                                                                                                                                            |
| -------------------------------- | ------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--stdio`                        | Obligatoire                                | Utilise stdin et stdout.                                                                                                                            |
| `--allow-dir <directory>`        | Aucune. Aucune exécution ne peut démarrer. | Autorise les exécutions dans ce répertoire et ses sous-répertoires. Le chemin doit être absolu. Répétez l’option pour ajouter d’autres répertoires. |
| `--allow-auto-approve`           | Désactivée                                 | Autorise les exécutions sans demande d’autorisation.                                                                                                |
| `--allow-codex-persistent-rules` | Désactivée                                 | Permet aux utilisateurs d’autoriser définitivement des préfixes de commandes Codex.                                                                 |
| `--deny-codex-persistent-rules`  | Désactivée                                 | Maintient les autorisations permanentes de Codex désactivées et exige un exécutable qui prend en charge cette option.                               |

Un ancien exécutable rejette chacune des deux options avant de traiter des requêtes. Lorsque vous définissez la politique de l’application hôte, choisissez une seule option. Si vous indiquez les deux, la commande renvoie une erreur d’utilisation.

## byoa version

```sh
byoa version
```

Affiche uniquement la version, par exemple `0.2.6`. `byoa --version` fait de même.

## Codes de sortie {#exit-codes}

| Code | Signification                                                                                                                                                   |
| ---- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 0    | La commande a réussi.                                                                                                                                           |
| 1    | La commande a échoué. Pour `run`, cela inclut le refus d’une demande, l’atteinte d’une limite propre à l’agent et la fin d’un tour après le rejet d’une action. |
| 2    | Les arguments sont incorrects, par exemple un nom d’agent inconnu.                                                                                              |
| 130  | Vous avez interrompu la commande, par exemple avec Ctrl+C.                                                                                                      |

Le premier appui sur Ctrl+C arrête l’agent, puis `byoa`. Un deuxième appui arrête immédiatement `byoa`.

## Variables d’environnement

| Variable   | Effet                                                                     |
| ---------- | ------------------------------------------------------------------------- |
| `NO_COLOR` | Si sa valeur n’est pas vide, `byoa run` désactive l’affichage en couleur. |
| `PATH`     | Premier emplacement où `byoa` recherche les agents.                       |

`byoa` n’a ni fichier de configuration ni variables propres. Il transmet l’intégralité de son environnement à l’agent : une variable de l’agent, telle que `ANTHROPIC_API_KEY`, fonctionne donc également lors d’une exécution. Il ajoute à `PATH` le répertoire de l’agent et les [répertoires d’installation habituels](/fr/guide/byoa/agents#search).

BYOA définit la variable `OPENCODE_PERMISSION` ou `OPENCODE_CONFIG_CONTENT` pour [OpenCode](/fr/guide/byoa/agents#opencode).
