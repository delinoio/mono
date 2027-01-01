# Sessions de développement

Une session de développement est un bac à sable réservé à un seul utilisateur. Vous y copiez vos fichiers de travail, lancez des compilations et des tests sur un autre système, puis téléchargez les résultats. Vous pouvez par exemple tester une compilation pour macOS depuis un ordinateur sous Linux.

Les sessions de développement s’utilisent avec la [CLI](/fr/guide/sandrun/cli), le [serveur MCP](/fr/guide/sandrun/mcp) pour les agents de programmation ou le [SDK Go](/fr/guide/sandrun/go-sdk). Dans la console, vous pouvez consulter la liste des sessions, les mettre en pause, les reprendre et les supprimer, mais pas voir leurs commandes, leur sortie ni leurs fichiers.

Les sessions de développement SandRun restent prises en charge à des fins de compatibilité. Pour les nouveaux flux de travail de développement, utilisez directement les [bacs à sable OwnSand](/fr/guide/ownsand/sandboxes), les [sessions SandCrew](/fr/guide/sandcrew) ou les [flux de travail SandFlow](/fr/guide/sandflow).

## Avant de commencer

- Un administrateur doit créer un profil d’exécuteur avec le type de charge de travail **Session de développement**. Son image doit contenir les outils de votre projet. Consultez les pages [Profils d’exécuteur](/fr/guide/sandrun/profiles) et [Images d’exécuteur](/fr/guide/sandrun/images).
- Vous avez besoin de la CLI Delino et d’une clé API personnelle. Le [guide de démarrage rapide](/fr/guide/sandrun/quickstart) explique comment obtenir les deux.
- `sync` nécessite `git` sur votre ordinateur et un répertoire dans un dépôt Git.

Les exemples utilisent le profil `macos-dev` avec le chemin d’espace de travail `/Users/Shared/work`.

## Créer une session

```sh
delino sandrun session profiles
delino sandrun session create --label "fix login" --wait 10m macos-dev
```

`session profiles` liste les profils avec leur système, leurs ressources, le chemin de leur espace de travail et leurs limites de durée. `session create` affiche la session avec son identifiant `dev_session_id` et son état.

- Sans `--wait`, la commande se termine immédiatement et la session est généralement encore dans la file d’attente.
- Avec `--wait`, la commande se termine lorsque la session démarre ou prend fin, ou à l’expiration du délai indiqué. Elle renvoie le code `1` si la session n’est pas en cours d’exécution à ce moment-là. Une session encore en attente reste dans la file d’attente. Pour attendre à nouveau, exécutez `delino sandrun session wait --timeout 10m <session-id>`.
- Le libellé sert uniquement à l’affichage et ne peut pas dépasser 100 caractères.
- Pour réessayer sans créer de seconde session, par exemple après une perte de connexion, transmettez le même UUID v7 à `--client-request-id` lors du premier essai et de chaque nouvel essai. Un nouvel essai avec le même identifiant, le même profil et le même libellé renvoie la première session. SandRun refuse cet identifiant avec un autre profil ou un autre libellé.

Une session peut se trouver dans les états suivants :

| État            | Signification                                                                                                                                                |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `queued`        | La session attend que des ressources se libèrent sur un appareil.                                                                                            |
| `starting`      | SandRun est en train de préparer le bac à sable.                                                                                                             |
| `running`       | Vous pouvez exécuter des commandes et copier des fichiers.                                                                                                   |
| `pausing`       | SandRun met la session en pause.                                                                                                                             |
| `paused`        | La session est en pause. Elle conserve ses fichiers et ses processus, mais vous ne pouvez ni exécuter de commandes ni copier de fichiers.                    |
| `resume-queued` | Vous avez repris la session, qui attend que son appareil puisse la poursuivre.                                                                               |
| `resuming`      | La session reprend.                                                                                                                                          |
| `ended`         | Vous avez supprimé la session ou elle a atteint une limite de durée.                                                                                         |
| `canceled`      | La session a été supprimée avant son démarrage ou son profil a été supprimé.                                                                                 |
| `expired`       | La session a dépassé le délai d’attente maximal dans la file d’attente.                                                                                      |
| `failed`        | Le bac à sable n’a pas pu démarrer, aucun appareil ne peut exécuter le profil, une session en pause n’a pas pu être restaurée ou le bac à sable a été perdu. |

`delino sandrun session get <session-id>` affiche l’état sous la forme `REQUEST_STATE_RUNNING`. Pour une session terminée, `end_reason` en indique la cause. La page [File d’attente et exécuteurs](/fr/guide/sandrun/queue) explique toutes les causes possibles.

## Copier vos fichiers dans la session

Ouvrez le dépôt et exécutez :

```sh
delino sandrun session sync <session-id>
```

Pour copier un autre répertoire, ajoutez son chemin après l’identifiant de session. Le contenu du répertoire est copié dans l’espace de travail au chemin défini dans le profil. Utilisez un seul répertoire local par session : si vous copiez un deuxième répertoire, `sync` supprime les fichiers du premier.

SandRun copie les fichiers suivis par Git ainsi que les fichiers non suivis que Git n’ignore pas. La prochaine exécution de `sync` n’envoie que les modifications.

| Élément                                                  | Comportement de sync                                                                           |
| -------------------------------------------------------- | ---------------------------------------------------------------------------------------------- |
| Fichiers modifiés et nouveaux fichiers                   | Les copie. Vous n’avez pas besoin de faire un commit au préalable.                             |
| Fichiers que vous avez supprimés localement              | Les supprime de l’espace de travail.                                                           |
| Fichiers ignorés, tels que `.env` ou `node_modules`      | Ne les copie pas.                                                                              |
| Répertoire `.git`                                        | Ne le copie pas : les commandes Git dans l’espace de travail ne trouvent donc pas votre dépôt. |
| Sous-modules et dépôts imbriqués                         | Les ignore et affiche un avertissement. Un script dans la session doit les télécharger.        |
| Fichiers créés par une commande dans l’espace de travail | Les conserve, par exemple les fichiers issus de la compilation.                                |
| Fichiers copiés puis modifiés par une commande           | Ne les restaure pas tant que vous ne modifiez pas le fichier local.                            |
| Liens symboliques                                        | Crée les liens.                                                                                |
| Droit d’exécution                                        | Le conserve.                                                                                   |

Une exécution de `sync` peut copier au maximum 100 Mio par fichier modifié et 2 Gio pour l’ensemble des fichiers modifiés. Si un fichier est trop volumineux, `sync` ne copie rien et indique le fichier concerné.

Un système invité macOS ne distingue pas les noms qui diffèrent uniquement par la casse. `sync` s’arrête avant la copie si deux chemins y auraient le même nom.

Une seule opération `sync` peut s’exécuter à la fois dans une session. Si vous interrompez une opération `sync` et que la suivante signale un verrou, exécutez `delino sandrun session sync --force <session-id>`. Ne le faites que si aucune autre opération `sync` n’est en cours.

## Exécuter des commandes

Écrivez la commande après `--` :

```sh
delino sandrun session exec <session-id> -- make test
```

La commande démarre dans l’espace de travail. Sa sortie s’affiche dans votre terminal et la CLI se termine avec le code de sortie de la commande.

| Option              | Effet                                                                                                                  |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `--cwd <directory>` | Lance la commande dans un autre répertoire : un chemin absolu ou un chemin dans l’espace de travail.                   |
| `--env KEY=VALUE`   | Définit une variable d’environnement. Vous pouvez utiliser cette option plusieurs fois.                                |
| `--timeout 10m`     | Arrête la commande à l’expiration de ce délai. La CLI renvoie alors le code `124`. Par défaut, il n’y a pas de limite. |

SandRun lance le programme directement, sans interpréteur de commandes. Pour utiliser des tubes, des variables ou plusieurs commandes, lancez un interpréteur de commandes :

```sh
delino sandrun session exec <session-id> -- sh -c 'cd web && npm ci && npm test 2>&1 | tail -n 50'
```

Remarques :

- Les commandes s’exécutent en tant que `root` sur les systèmes invités Linux et macOS.
- Les commandes ne reçoivent aucune entrée standard. Les programmes qui demandent une saisie ne fonctionnent pas : utilisez leurs options non interactives, par exemple `--yes`.
- **Avertissement :** les autres utilisateurs de votre ordinateur peuvent voir les valeurs de `--env` dans la liste des processus. Le [serveur MCP](/fr/guide/sandrun/mcp) peut transmettre des variables sans ce risque.
- La commande, ses variables et le répertoire ne doivent pas dépasser 256 Kio au total.

### Commandes de longue durée

Une commande ne dépend pas de votre terminal. Lorsque vous appuyez sur Ctrl-C ou que la connexion est interrompue, la commande continue de s’exécuter dans le bac à sable. Après un Ctrl-C, la CLI affiche la commande qui permet de se reconnecter à la sortie :

```text
error: interrupted. Detached from the output stream after the command started. Continue with: delino sandrun session attach <session-id> <exec-id> --stdout-offset 5120 --stderr-offset 0
```

`attach` affiche la sortie à partir des positions indiquées et se termine avec le code de sortie de la commande. Le bac à sable conserve les 8 derniers Mio de la sortie standard et les 8 derniers Mio de la sortie d’erreur standard jusqu’à 10 minutes après la fin de la commande. Si une partie de la sortie n’est plus disponible, la CLI affiche un avertissement et renvoie le code `255`.

Pour arrêter une commande, utilisez `--timeout`, arrêtez le processus avec une autre commande `exec` ou supprimez la session.

## Télécharger les résultats

```sh
delino sandrun session download <session-id> dist ./dist-macos
```

Le premier chemin se trouve sur le système invité : il peut s’agir d’un chemin absolu ou d’un chemin dans l’espace de travail. Le deuxième chemin se trouve sur votre ordinateur. Vous pouvez télécharger un fichier ou un répertoire. Le contenu d’un répertoire du système invité devient le contenu du répertoire local.

**Avertissement :** si le chemin local existe, le téléchargement le remplace. Un répertoire local est entièrement remplacé, sans fusion.

Lorsque vous téléchargez un répertoire, SandRun conserve les fichiers de travail et l’historique Git, mais supprime les paramètres et les hooks Git du système invité. La commande affiche un avertissement lorsqu’elle modifie un répertoire Git. Les URL des dépôts distants et les paramètres de suivi des branches du système invité sont supprimés. Vous ne pouvez pas télécharger directement un chemin de configuration ou de hooks Git.

Les limites sont de 500 Mio par fichier et de 2 Gio au total. Pour télécharger davantage de données, compressez ou fractionnez les fichiers dans la session.

## Mettre la session en pause et la reprendre

```sh
delino sandrun session pause <session-id>
```

La pause conserve les fichiers et les commandes en cours d’exécution de la session. Les commandes se poursuivent lorsque vous reprenez la session :

```sh
delino sandrun session resume <session-id>
delino sandrun session wait --timeout 10m <session-id>
```

Dans la console, sélectionnez **Mettre en pause** ou **Reprendre** sur la page **Sessions de développement**. Seul le propriétaire d’une session peut la mettre en pause et la reprendre.

- Les deux commandes se terminent immédiatement. Vous pouvez reprendre la session lorsque son état est `paused`.
- Une session reprise attend dans la file d’attente avec la priorité et la durée maximale en file d’attente de son profil. Elle ne peut se poursuivre que sur l’appareil qui contient son bac à sable.
- Si la durée maximale en file d’attente s’écoule avant, la session repasse à l’état `paused` et vous pouvez exécuter de nouveau `resume`. Comme `wait` ne se termine pas tant que la session est à l’état `paused`, définissez `--timeout`.
- Le **TTL d’inactivité** ne s’écoule pas pendant la pause, contrairement au **TTL maximal**.
- Une session en pause compte toujours dans la limite de sessions par utilisateur. Avec les paramètres par défaut de l’agent de l’appareil, elle conserve aussi ses vCPU et sa mémoire sur l’appareil et est perdue si l’appareil ou l’agent redémarre. Consultez [Mettre en pause et reprendre dans OwnSand](/fr/guide/ownsand/sandboxes#pause).

## Supprimer la session

```sh
delino sandrun session delete <session-id>
```

Cela supprime tous les fichiers de la session et arrête toutes les commandes en cours d’exécution. Vous pouvez également sélectionner **Supprimer** sur la page **Sessions de développement** de la console.

Si vous ne supprimez pas la session, OwnSand la supprime lorsqu’elle atteint l’une des limites du profil :

- le **TTL d’inactivité**, si aucune commande ne s’exécute et que personne ne copie de fichiers pendant cette durée
- le **TTL maximal** à compter de la création du bac à sable, même si une commande est en cours d’exécution ou si la session est en pause. Un profil peut ne pas avoir de TTL maximal.

La fermeture du terminal ne met pas fin à la session. Pour afficher vos sessions, exécutez `delino sandrun session list`. Vous ne pouvez pas prolonger les limites de durée d’une session.

## Qui peut utiliser une session

| Action                                                     | Propriétaire de la session | Propriétaire et administrateur de l’organisation | Autres membres |
| ---------------------------------------------------------- | -------------------------- | ------------------------------------------------ | -------------- |
| Exécuter des commandes, copier et télécharger des fichiers | Oui                        | Non                                              | Non            |
| Mettre la session en pause et la reprendre                 | Oui                        | Non                                              | Non            |
| Voir la session, son libellé, son état et son propriétaire | Oui                        | Oui                                              | Oui            |
| Supprimer la session                                       | Oui                        | Oui                                              | Non            |

`delino sandrun session list --all` affiche les sessions de tous les membres. Un administrateur peut limiter le nombre de sessions par utilisateur dans les **Paramètres**. Lorsque vous atteignez cette limite, `session create` échoue avec le message `the per-user dev session limit of the organization is reached`.

## Exemple : tester une compilation pour Linux depuis un Mac

Ce script Bash crée une session, exécute les tests, télécharge le rapport et supprime toujours la session. Il nécessite `jq`.

```bash
#!/usr/bin/env bash
set -euo pipefail

session=$(delino sandrun session create --output json --label "$(whoami) tests" linux-dev | jq -r .dev_session_id)
trap 'delino sandrun session delete "$session" >/dev/null' EXIT

delino sandrun session wait --timeout 15m "$session" >/dev/null
delino sandrun session sync "$session"

status=0
delino sandrun session exec --timeout 30m "$session" -- make test || status=$?
delino sandrun session download "$session" reports ./reports-linux
exit "$status"
```

## Étapes suivantes

- Le [serveur MCP](/fr/guide/sandrun/mcp) offre les mêmes fonctionnalités à un agent de programmation.
- La [référence de la CLI](/fr/guide/sandrun/cli) répertorie tous les codes de sortie et décrit la sortie JSON.
