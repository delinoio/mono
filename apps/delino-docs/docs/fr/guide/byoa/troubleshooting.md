# Dépannage

Recherchez le texte ou le code d’erreur qui s’affiche pour en trouver la cause et la solution.

## Premières vérifications

1. Exécutez `byoa status` dans un terminal. Cette commande indique si `byoa` détecte chaque agent, ainsi que sa version et son état de connexion.
2. Lancez directement l’agent, par exemple `claude` ou `codex`, et envoyez une courte invite. En cas d’échec, le problème vient de l’agent.
3. Dans une application, consultez le [journal du plugin](/fr/guide/byoa/tauri#logs).

Si l’agent fonctionne dans le terminal mais pas dans votre application, celle-ci utilise probablement un autre `PATH`. Consultez la section [L’agent affiche l’état « Not installed »](#not-found-in-application).

## Messages dans l’application

### BYOA is not installed (BYOA n’est pas installé)

Le plugin n’a pas trouvé l’exécutable `byoa`. Le journal contient l’événement `byoa_command_not_found`.

- Si vous définissez `command_path`, vérifiez que le chemin est absolu, que le fichier existe et qu’il est exécutable. Le plugin ne cherche pas ailleurs.
- Vérifiez que `externalBin` dans `tauri.conf.json` contient le nom de votre exécutable auxiliaire (sidecar) et que votre code Rust utilise le même nom, avec l’extension `.exe` sous Windows.
- Si vous ne définissez pas `command_path`, installez `byoa` dans un [répertoire où le plugin effectue sa recherche](/fr/guide/byoa/tauri#search).

### BYOA needs an update (BYOA doit être mis à jour)

`byoa` et `@delino/byoa-react` utilisent des versions majeures différentes du protocole. Mettez à jour `byoa`, le plugin et les paquets npm vers la dernière version publiée. Si vous distribuez `byoa` avec votre application, vérifiez que `command_path` pointe vers ce fichier et non vers une ancienne installation.

### BYOA stopped (BYOA s’est arrêté)

`byoa` n’a pas démarré ou s’est arrêté. Sélectionnez **Check again** pour le redémarrer. Si le message réapparaît, recherchez l’une des causes suivantes :

- **Un répertoire autorisé n’existe pas.** Dans ce cas, `byoa serve` s’arrête immédiatement avec le message `permitted directory: the directory does not exist`. Créez le répertoire ou autorisez uniquement les répertoires existants.
- **Le chemin d’un répertoire autorisé n’est pas absolu.** Le message est `permitted directory: the path is not absolute`.
- **Windows refuse l’accès au chemin d’un répertoire autorisé.** Les versions de `byoa` postérieures à la 0.2.6 vérifient le chemin final indiqué par Windows. Pour un partage réseau, le compte Windows peut avoir besoin du droit de lister et de lire les dossiers parents du chemin UNC. Le message est `permitted directory: Windows denied access while resolving the final directory path`. Si vous ne pouvez pas obtenir ce droit, partagez le répertoire lui-même et utilisez ce partage.
- **L’autorisation est manquante.** Ajoutez `byoa:default` à la capacité de la fenêtre. Vérifiez le libellé de la fenêtre dans la capacité.
- **Le plugin n’est pas enregistré.** Ajoutez `tauri_plugin_byoa::init` au constructeur.
- **L’exécutable est destiné à une autre plateforme.** Vérifiez le [fichier correspondant à votre cible](/fr/guide/byoa/distribution#files).

Le journal contient le message de `byoa`. Vous pouvez aussi exécuter la même commande dans un terminal : `byoa serve --stdio --allow-dir <directory>`.

### L’agent affiche l’état « Not installed » {#not-found-in-application}

Le programme ne se trouve dans aucun des [emplacements où `byoa` effectue sa recherche](/fr/guide/byoa/agents#search). Sous macOS, une application de bureau n’hérite pas du `PATH` de votre interpréteur de commandes.

- Exécutez `command -v codex` dans un terminal en utilisant le nom du programme de votre agent. Si le répertoire ne figure pas dans la liste, installez l’agent avec son programme d’installation officiel ou définissez le chemin avec `agent_path`.
- Tout chemin défini avec `agent_path` ou `--agent-path` doit être absolu. Si le chemin est incorrect, `byoa` indique « not installed » et ne cherche pas ailleurs.

### Version ... is too old (la version est trop ancienne)

Exécutez la [commande de mise à jour de l’agent](/fr/guide/byoa/agents#install), puis sélectionnez **Check again**. Si vous avez deux installations, `byoa` utilise la première trouvée dans `PATH`. Mettez celle-ci à jour ou sélectionnez l’autre avec `agent_path`.

### L’état indique « Not logged in » alors que vous vous êtes connecté

- Sélectionnez **Check again**. La liste ne s’actualise pas automatiquement.
- Vérifiez que vous vous êtes connecté avec la même installation et le même compte utilisateur du système d’exploitation.
- Une variable d’environnement définie dans votre interpréteur de commandes, par exemple une clé API ou un autre répertoire de configuration, n’est pas accessible à une application lancée depuis le bureau.

### The login state is unknown (l’état de connexion est inconnu)

L’agent n’a pas répondu à temps à la demande d’état de connexion ou a fourni une réponse que `byoa` ne peut pas lire. Lancez directement l’agent et terminez sa configuration initiale. Sélectionnez ensuite **Check again**.

### Le bouton Open login page ne fonctionne pas

Dans une fenêtre Tauri, `window.open` n’a aucun effet. Passez à `ByoaProvider` une fonction `openUrl`, par exemple celle de `@tauri-apps/plugin-opener`, et ajoutez l’autorisation `opener:default`. BYOA ouvre uniquement les pages `https`.

### Les composants n’ont pas de styles

Importez `@delino/byoa-react/styles.css`. Les composants sans mise en forme de `Agent`, `Login`, `Setup` et `Run` n’incluent aucun style.

## Codes d’erreur {#error-codes}

En TypeScript, les codes sont des valeurs de l’énumération `ErrorCode`. Dans le protocole, ils portent le préfixe `ERROR_CODE_`.

| Code                       | Cause                                                                                                                                                                                                                                                                 | Solution                                                                                                                                                                    |
| -------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `INTERNAL`                 | Un défaut dans BYOA.                                                                                                                                                                                                                                                  | [Signalez-le](https://github.com/delinoio/mono/issues/new) en joignant le journal.                                                                                          |
| `INVALID_REQUEST`          | Un champ contient une valeur non valide : une invite vide, un répertoire inexistant, un chemin relatif, un modèle inconnu ou une session dans laquelle une exécution est déjà en cours. Dans le protocole, une ligne mal formée peut aussi provoquer cette erreur.    | Vérifiez l’invite, le répertoire et le modèle. Attendez la fin de l’exécution en cours.                                                                                     |
| `UNSUPPORTED_REQUEST`      | Cette version de `byoa` ne reconnaît pas la requête.                                                                                                                                                                                                                  | Mettez à jour `byoa`.                                                                                                                                                       |
| `UNSUPPORTED_PROTOCOL`     | Cette version de `byoa` ne prend pas en charge la version majeure du protocole.                                                                                                                                                                                       | Utilisez des versions compatibles de `byoa` et du client.                                                                                                                   |
| `UNSUPPORTED_FEATURE`      | L’agent ne prend pas en charge cette méthode de connexion ou la déconnexion, ou cette version de `byoa` ne reconnaît pas l’agent.                                                                                                                                     | Utilisez une méthode de `loginMethods`. Connectez-vous à Claude Code et à OpenCode avec leurs propres commandes.                                                            |
| `NOT_FOUND`                | La session, l’exécution, la demande d’autorisation ou l’option n’existe pas.                                                                                                                                                                                          | Pour une session, utilisez l’agent et le répertoire de la première exécution ou démarrez une nouvelle session. Ignorez cette erreur si la demande d’autorisation est close. |
| `LOGIN_IN_PROGRESS`        | Une opération de connexion ou de déconnexion du même agent est en cours sur cette connexion.                                                                                                                                                                          | Terminez-la ou annulez-la.                                                                                                                                                  |
| `CANCELLED`                | L’utilisateur ou l’application a annulé la requête.                                                                                                                                                                                                                   | Aucune action nécessaire.                                                                                                                                                   |
| `AGENT_NOT_INSTALLED`      | `byoa` n’a pas trouvé le programme.                                                                                                                                                                                                                                   | [Installez l’agent](/fr/guide/byoa/agents#install).                                                                                                                         |
| `AGENT_INCOMPATIBLE`       | La version du programme est antérieure à la version minimale requise ou il s’agit d’une version d’OpenCode à laquelle `byoa` ne peut pas imposer de demander une autorisation.                                                                                        | Mettez à jour l’agent. Pour une nouvelle version majeure d’OpenCode, mettez à jour `byoa`.                                                                                  |
| `LOGIN_REQUIRED`           | L’agent n’est pas connecté ou sa connexion a expiré.                                                                                                                                                                                                                  | Reconnectez-vous.                                                                                                                                                           |
| `LOGIN_FAILED`             | Le fournisseur a refusé la connexion ou l’utilisateur ne l’a pas terminée à temps.                                                                                                                                                                                    | Réessayez. En cas de nouvel échec, connectez-vous directement avec l’agent pour voir son message.                                                                           |
| `USAGE_LIMIT_REACHED`      | Le quota du forfait ou du compte API est épuisé.                                                                                                                                                                                                                      | Attendez jusqu’à `retryTime` si cette valeur est définie, ou utilisez un autre agent.                                                                                       |
| `DIRECTORY_NOT_ALLOWED`    | La politique n’autorise pas le répertoire de travail. Un lien symbolique peut pointer vers un autre répertoire. Dans les versions de `byoa` postérieures à la 0.2.6, un répertoire inexistant ou un fichier situé hors des répertoires autorisés donne aussi ce code. | Autorisez le répertoire avec `allow_directory`, puis ouvrez une nouvelle connexion.                                                                                         |
| `AUTO_APPROVE_NOT_ALLOWED` | La politique n’autorise pas l’approbation automatique.                                                                                                                                                                                                                | Démarrez l’exécution sans approbation automatique ou appelez `allow_auto_approve()`.                                                                                        |
| `AGENT_FAILED`             | Le processus de l’agent a échoué, s’est arrêté ou a envoyé des données que `byoa` ne peut pas lire.                                                                                                                                                                   | Consultez la section [L’agent a échoué](#agent-failed).                                                                                                                     |

Une erreur `ByoaError` sans code signifie que la connexion à `byoa` s’est interrompue avant la réponse.

## L’agent a échoué {#agent-failed}

`byoa` ignore la sortie d’erreur de l’agent, car elle peut contenir des invites et des chemins. Le message de `byoa` indique uniquement l’étape qui a échoué :

| Message                                                                                                              | Cause                                                                                                                                                 |
| -------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| `<program> did not start`                                                                                            | Le système d’exploitation n’a pas pu démarrer le programme. Vérifiez ses autorisations et, pour une installation via npm, la disponibilité de `node`. |
| `the agent did not answer <step> in time`                                                                            | Le programme a démarré mais n’a pas répondu, par exemple parce qu’il attend sa configuration initiale.                                                |
| `the agent rejected <step> with error <number>`                                                                      | L’agent a renvoyé une erreur. Grok, Antigravity et OpenCode signalent aussi de cette manière qu’une limite d’utilisation est atteinte.                |
| `the agent process ended during <step>`                                                                              | Le programme s’est arrêté, par exemple après un plantage ou une mise à jour.                                                                          |
| `claude ended without a result`                                                                                      | Claude Code s’est arrêté avant la fin du tour. Un fichier de paramètres incorrect peut en être la cause.                                              |
| `codex could not complete the turn`, `claude could not complete the turn`                                            | La requête adressée au modèle a échoué, par exemple à cause d’un problème réseau.                                                                     |
| `the agent ended the turn before it was complete`                                                                    | L’agent a interrompu son tour sans fournir de résultat.                                                                                               |
| `OPENCODE_CONFIG_CONTENT is not a valid JSON configuration`, `OPENCODE_PERMISSION is not a valid JSON configuration` | Corrigez ou supprimez cette variable d’environnement.                                                                                                 |

Pour trouver la cause, lancez directement l’agent dans le même répertoire avec la même invite.

BYOA ne relance pas l’exécution. Vérifiez vos fichiers avant de la relancer, car l’agent peut en avoir modifié certains.

## Messages de la ligne de commande

| Message                                                                                   | Solution                                                                                                                                                                  |
| ----------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Claude Code has its own login; run: claude auth login`                                   | Exécutez la commande indiquée dans le message. OpenCode affiche un message similaire.                                                                                     |
| `unknown agent "<name>"`                                                                  | Utilisez `codex`, `claude-code`, `grok`, `antigravity` ou `opencode`.                                                                                                     |
| `must be <agent>=<path> with a known agent`                                               | Corrigez la valeur de `--agent-path`, par exemple `claude-code=/usr/local/bin/claude`.                                                                                    |
| `agy does not support this login method`                                                  | Exécutez `byoa login antigravity` sans `--device-code`.                                                                                                                   |
| `log out with the claude command`                                                         | Exécutez `claude auth logout`.                                                                                                                                            |
| `opencode does not support a logout`                                                      | Exécutez `opencode auth logout`.                                                                                                                                          |
| `Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.`        | Exécutez `byoa` dans un terminal en passant l’invite en argument ou lisez l’avertissement concernant l’[approbation automatique](/fr/guide/byoa/runs#automatic-approval). |
| `the agent asks for permission and gives no option to reject it, so byoa stopped the run` | Exécutez `byoa` dans un terminal pour pouvoir répondre.                                                                                                                   |
| `serve needs --stdio and takes no argument`                                               | Exécutez `byoa serve --stdio`.                                                                                                                                            |

## La compilation échoue

- **Cargo ne parvient pas à sélectionner une version de `tauri`.** Le plugin exige précisément la version `3.0.0-alpha.7` de `tauri`. Définissez cette version dans `Cargo.toml`. Tauri 2 ne fonctionne pas.
- **npm signale un conflit pour `@tauri-apps/api`.** Installez `@tauri-apps/api@3.0.0-alpha.4`. La version `latest` est destinée à Tauri 2.
- **La compilation signale qu’un chemin de ressource dans `binaries/` n’existe pas.** Téléchargez le fichier `byoa` correspondant à votre cible de compilation. Son nom doit se terminer par le nom de la cible.
- **Rust signale une édition ou une version non prise en charge.** Mettez à jour Rust vers la version 1.95 ou ultérieure.
- **TypeScript ne trouve pas `@delino/byoa-react`.** Définissez `moduleResolution` sur `bundler` ou `nodenext`.

## Obtenir de l’aide

[Ouvrez un ticket sur GitHub](https://github.com/delinoio/mono/issues/new). Joignez la sortie de `byoa version`, le nom de l’agent et sa version, le système d’exploitation, le code d’erreur et le journal. Supprimez les noms de compte et les données privées.
