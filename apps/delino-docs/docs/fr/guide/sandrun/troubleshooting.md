# Dépannage

Recherchez l’état ou le message qui s’affiche. Les pages **Demandes** et **Exécuteurs** de la [console SandRun](https://sandrun.delino.io) indiquent le **Motif de fin** des tâches qui ont échoué. La page [File d’attente et exécuteurs](/fr/guide/sandrun/queue) explique tous les états et motifs.

## Configuration

| Message ou problème                                                                             | Cause et solution                                                                                                                                |
| ----------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| `invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)`                    | Vous avez saisi un autre type de clé. Créez une clé dans la console OwnSand, et non dans SandRun.                                                |
| `invalid ownsand_api_key: OwnSand rejected the key`                                             | La clé est incorrecte ou a été révoquée. Créez une nouvelle clé.                                                                                 |
| `invalid ownsand_api_key: the key does not belong to OwnSand organization ...`                  | L’ID d’organisation et la clé proviennent d’organisations différentes.                                                                           |
| `another SandRun organization links this OwnSand organization`                                  | Une organisation OwnSand ne peut être liée qu’à une seule organisation SandRun. Supprimez d’abord l’autre liaison.                               |
| **La distribution des demandes est interrompue**                                                | OwnSand a rejeté la clé API enregistrée. [Remplacez la clé](/fr/guide/sandrun/ownsand-link).                                                     |
| **Aucun appareil** dans **Parc d’appareils**                                                    | L’organisation OwnSand ne possède aucun appareil. [Ajoutez un appareil](/fr/guide/ownsand/quickstart).                                           |
| `invalid state: unknown, expired, already used or created by another user or organization; ...` | Le lien d’installation GitHub date de plus de 10 minutes ou a déjà été utilisé. Sélectionnez de nouveau **Connecter GitHub**.                    |
| `the installation is on a personal account; ...`                                                | Installez l’application dans une organisation GitHub.                                                                                            |
| `the installation is linked to another SandRun organization`                                    | Dissociez d’abord l’installation de l’autre organisation SandRun.                                                                                |
| `invalid source.ownsand_template_id: the linked OwnSand organization has no such template`      | L’ID du modèle est incorrect ou le modèle se trouve dans une autre organisation OwnSand. Saisissez l’ID du modèle, et non celui de l’instantané. |
| `a runner profile names this agent integration; delete the profile first`                       | Supprimez d’abord les profils d’exécuteur associés à cette intégration.                                                                          |

## Une demande reste en file d’attente

1. Si la console affiche **La distribution des demandes est interrompue**, remplacez la clé API OwnSand.
2. Sur la page **Vue d’ensemble**, consultez le **Parc d’appareils**. Un appareil doit être **En ligne** et disposer de suffisamment de vCPU, de mémoire et d’espace disque libres pour le profil. Les bacs à sable que SandRun n’a pas créés consomment également des ressources.
3. Pour macOS, comptez les bacs à sable macOS sur le Mac. La limite est de deux. Avec un modèle macOS, un seul bac à sable de cette origine peut fonctionner à la fois, et le bac à sable à partir duquel vous avez créé le modèle compte également. Consultez la page [Images d’exécuteur](/fr/guide/sandrun/images).
4. Si un exécuteur reste à l’état **Création en cours**, vérifiez l’état de la facturation dans OwnSand. Sans crédit ni abonnement actif, OwnSand refuse de créer de nouveaux bacs à sable. Le traitement de la demande reprend une fois le problème de [facturation](/fr/guide/accounts-billing/non-payment) résolu.
5. Si d’autres demandes ont une priorité supérieure, patientez ou modifiez la priorité dans le profil. La modification ne s’applique qu’aux nouvelles demandes.

## Aucun appareil éligible

Aucun appareil ne peut exécuter le profil, même lorsqu’il est inactif. Les causes habituelles sont les suivantes :

- Le profil exige plus de vCPU, de mémoire ou d’espace disque que ne le permettent les limites de chaque appareil.
- Vous n’avez pas défini de limites pour l’appareil dans OwnSand. Un nouvel appareil ne peut exécuter aucun bac à sable tant qu’un administrateur n’a pas défini ces limites.
- Le système invité est macOS, mais aucun Mac équipé d’une puce Apple ne dispose de l’image de base macOS.
- Le modèle provient d’un instantané qui n’a pas été exporté, et l’appareil sur lequel se trouve l’instantané n’est plus disponible dans l’organisation.
- L’architecture du modèle diffère de celle des appareils.

## Échec du démarrage de l’exécuteur

SandRun a effectué trois tentatives. La console n’affiche pas la cause détaillée. Créez un bac à sable à partir de la même source dans OwnSand et vérifiez les points suivants :

1. L’image contient tous les [outils nécessaires à ce type de tâche](/fr/guide/sandrun/images). L’image de base Linux qui contient uniquement BusyBox ne permet pas d’exécuter des tâches GitHub Actions ni des sessions d’agent.
2. Le bac à sable peut se connecter à Internet et effectuer des téléchargements depuis `github.com`, `claude.ai`, `cursor.com` ou `cli.devin.ai`.
3. Le disque du profil est au moins aussi grand que celui du modèle et dispose de suffisamment d’espace pour le programme de l’exécuteur.
4. Pour les sessions de développement, le chemin de l’espace de travail ne correspond pas à celui d’un fichier existant.
5. Si vous utilisez un modèle OwnSand, celui-ci existe toujours.

## GitHub Actions

| Problème                                                                                                  | Cause et solution                                                                                                                                                                                                                                      |
| --------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| La tâche est en file d’attente dans GitHub, mais SandRun n’affiche aucune demande                         | L’application n’est pas installée sur le dépôt, `runs-on` contient des étiquettes autres qu’une étiquette SandRun et `self-hosted`, aucun profil ne porte ce nom ou l’installation n’est pas **Active**. Corrigez le problème, puis relancez la tâche. |
| Un exécuteur est à l’état **En attente de tâches**, mais la tâche reste en file d’attente                 | Le groupe d’exécuteurs n’autorise pas le dépôt. Modifiez le groupe dans les paramètres de l’organisation GitHub.                                                                                                                                       |
| La demande est **Expirée** et la tâche reste en file d’attente                                            | La demande est restée trop longtemps en attente. Annulez la tâche dans GitHub et relancez-la, ou augmentez le temps d’attente maximal en file défini dans le profil.                                                                                   |
| La tâche s’arrête et GitHub signale qu’il a perdu la connexion avec l’exécuteur                           | Consultez le motif de fin de l’exécuteur. Pour `MAX_TTL_EXPIRED`, augmentez la durée de vie maximale. Pour les autres motifs, vérifiez l’appareil.                                                                                                     |
| Une étape échoue avec le message `command not found`                                                      | L’outil ne figure pas dans l’image. Ajoutez-le au [modèle](/fr/guide/sandrun/images) ou installez-le dans la tâche.                                                                                                                                    |
| Vous ne pouvez pas enregistrer un profil : `a previous runner profile still holds this GitHub label; ...` | Un exécuteur d’un ancien profil portant ce nom fonctionne encore. Attendez qu’il s’arrête, puis réessayez.                                                                                                                                             |

## Sessions d’agent

| Problème                                                         | Cause et solution                                                                                                                                                                                                              |
| ---------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Aucune demande n’apparaît pour une session                       | L’intégration n’a pas de profil d’exécuteur, la liaison OwnSand n’est pas active, l’identifiant n’est pas valide ou le nom du pool ou de l’outpost est incorrect. Vérifiez ces éléments et saisissez de nouveau l’identifiant. |
| `invalid guest_os: no guest OS is verified for OPENAI_CODEX yet` | OpenAI Codex n’est pas disponible dans cette version.                                                                                                                                                                          |
| Les demandes Claude Code se terminent à l’état **Expirée**       | Aucun exécuteur n’a été prêt dans les 15 minutes. Augmentez la capacité ou la priorité, ou définissez un nombre de bacs à sable préactivés.                                                                                    |
| La session démarre, mais ne parvient pas à cloner le dépôt       | L’image ne contient pas d’identifiant Git pour le dépôt privé. Consultez la section consacrée à votre fournisseur dans [Sessions d’agent](/fr/guide/sandrun/agent-sessions).                                                   |
| **Exécuteur perdu** pendant une session                          | Le bac à sable a atteint une limite de durée ou le programme de l’agent s’est arrêté. Consultez le motif de fin de l’exécuteur.                                                                                                |
| Vous ne pouvez pas supprimer l’intégration                       | Un profil d’exécuteur l’utilise encore ou une session est toujours active.                                                                                                                                                     |

## CLI et sessions de développement

| Message                                                                            | Cause et solution                                                                                                                                                                                          |
| ---------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'sandrun login' or set SANDRUN_API_KEY`                        | La variable `SANDRUN_API_KEY` n’est pas définie dans ce terminal.                                                                                                                                          |
| `logto: the tenant endpoint and the application ID are required ...`               | `sandrun login` n’est pas disponible dans cette version. Utilisez une clé API. Consultez la [Référence de la CLI](/fr/guide/sandrun/cli).                                                                  |
| `unauthenticated: invalid personal API key`                                        | La clé est incorrecte, a expiré ou a été révoquée. Créez une nouvelle clé.                                                                                                                                 |
| `permission_denied: a personal API key is accepted only on DevSessionService RPCs` | La commande nécessite une connexion à votre compte. Utilisez la console.                                                                                                                                   |
| `not_found: organization not found`                                                | La clé appartient à une autre organisation ou vous n’êtes plus membre de l’organisation. Vérifiez `--org` et `SANDRUN_ORG`.                                                                                |
| `this command needs an organization: ...`                                          | Exécutez `sandrun org use <organization-id>`.                                                                                                                                                              |
| `no dev session profile is named "..."`                                            | Utilisez un nom figurant dans la sortie de `sandrun session profiles`. Les profils destinés aux autres types de tâches n’y apparaissent pas.                                                               |
| `the per-user dev session limit of the organization is reached`                    | Supprimez une session dont vous n’avez pas besoin ou demandez à un administrateur d’augmenter la limite.                                                                                                   |
| `the dev session is not RUNNING`                                                   | La session est en attente, en cours de démarrage, en pause ou terminée. Exécutez `sandrun session get <session-id>`. Pour poursuivre une session en pause, exécutez `sandrun session resume <session-id>`. |
| `only the session owner can run commands and transfer files`                       | Vous ne pouvez pas utiliser la session d’un autre membre. Créez la vôtre.                                                                                                                                  |
| `the command could not start (program-not-found): ...`                             | Le programme ne figure pas dans l’image ou dans le `PATH`. Pour les commandes shell, utilisez `sh -c`.                                                                                                     |
| `rate limit exceeded; retry in ... s`                                              | Trop de tentatives avec une clé API ont échoué. Vérifiez la clé, patientez, puis réessayez.                                                                                                                |

## Synchronisation et téléchargement

| Message                                                                  | Cause et solution                                                                                                                                   |
| ------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the local directory is not in a Git working tree`                       | `sync` fonctionne uniquement dans un dépôt Git. Pour un nouveau répertoire, exécutez `git init`. Vous n’avez pas besoin de créer de commit.         |
| `sandrun: sync needs git on the local machine`                           | Installez Git et vérifiez qu’il figure dans le `PATH`.                                                                                              |
| `another sync runs in this dev session (the sync lock exists); ...`      | Attendez la fin de l’autre opération `sync`. Si aucune n’est en cours, ajoutez `--force`.                                                           |
| `sync limit exceeded (at most 100 MiB per file and 2 GiB in total): ...` | Ajoutez le fichier à `.gitignore` ou téléchargez-le dans la session à l’aide d’une commande.                                                        |
| `paths differ only in case, and the guest file system ignores case: ...` | Renommez l’un des fichiers. macOS ne peut pas enregistrer les deux.                                                                                 |
| Un fichier manque dans l’espace de travail                               | Git l’ignore ou il se trouve dans un sous-module. La commande `git status --ignored` affiche les fichiers ignorés.                                  |
| `the guest path ... does not exist`                                      | Les chemins relatifs ont pour point de départ le chemin de l’espace de travail. Vérifiez le fichier avec `sandrun session exec <session-id> -- ls`. |

## Serveur MCP

| Problème                                                | Cause et solution                                                                                                                                                                                   |
| ------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| L’agent ne trouve pas `sandrun`                         | Utilisez le chemin complet du programme dans `command`.                                                                                                                                             |
| Les outils renvoient `unauthenticated: not signed in`   | L’agent n’a pas transmis `SANDRUN_API_KEY` au serveur. Vérifiez `env` ou `env_vars` dans la [configuration](/fr/guide/sandrun/mcp) et démarrez l’agent dans un terminal où la variable est définie. |
| `exec` renvoie le nom de la variable dans `missing_env` | La variable indiquée avec `--pass-env` n’est pas définie dans l’environnement du serveur.                                                                                                           |
| `transfer_status` renvoie `not_found`                   | Le serveur a redémarré ou le transfert est trop ancien. Relancez l’opération `sync` ou `download`.                                                                                                  |

## Obtenir de l’aide

Si le problème persiste, ouvrez un ticket dans le [dépôt Delino sur GitHub](https://github.com/delinoio/mono/issues). Indiquez la version de la CLI, l’ID de la demande ou de l’exécuteur, ainsi que l’heure. La page **Exécuteurs** et la commande `sandrun session get` affichent les ID. N’incluez pas de clés ni de sorties contenant des informations confidentielles.
