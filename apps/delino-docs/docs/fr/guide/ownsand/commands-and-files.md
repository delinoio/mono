# Commandes et fichiers

Un bac à sable en cours d’exécution s’utilise avec des commandes et des opérations sur les fichiers. Cette page explique comment procéder avec la CLI. Le [SDK Go](/fr/guide/ownsand/go-sdk) permet de faire la même chose. La console n’affiche ni les sorties des commandes ni les fichiers.

Les commandes nécessitent une [clé API](/fr/guide/ownsand/organizations#api-keys) dans `OWNSAND_API_KEY` et l’identifiant de l’organisation dans `OWNSAND_ORG`.

## Exécuter une commande {#run-a-command}

```sh
delino ownsand sandbox exec <sandbox-id> -- uname -a
```

Tout ce qui suit `--` correspond au programme et à ses arguments. La CLI écrit les sorties de la commande sur sa propre sortie standard et sa propre sortie d’erreur standard, puis se termine avec le code de sortie de la commande.

Si le bac à sable est en pause, `sandbox exec` n’échoue pas. La CLI le signale sur la sortie d’erreur standard et attend que vous repreniez le bac à sable. Appuyez sur Ctrl+C pour ne plus attendre. Une commande déjà en cours au moment de la mise en pause se poursuit après la reprise, et la CLI peut n’afficher aucun message pendant la pause.

OwnSand ne lance pas d’interpréteur de commandes. Pour utiliser des tubes, des variables ou plusieurs commandes, lancez vous-même un interpréteur de commandes :

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'cd /root && ls -l | wc -l'
```

Dans un bac à sable Windows :

```sh
delino ownsand sandbox exec <sandbox-id> -- cmd /c "dir C:\ & whoami"
```

### Options

| Option                 | Valeur par défaut                 | Signification                                                                  |
| ---------------------- | --------------------------------- | ------------------------------------------------------------------------------ |
| `--env <name>=<value>` | aucune                            | Variable d’environnement de la commande. Vous pouvez répéter l’option          |
| `--cwd <directory>`    | Répertoire de l’utilitaire invité | Répertoire de travail. Dans un bac à sable Linux, la valeur par défaut est `/` |
| `--timeout <duration>` | aucune limite                     | Arrêter la commande après ce délai, par exemple `10m`                          |
| `--output json`        | `text`                            | Écrire un objet JSON pour chaque événement                                     |
| `--binary`             | désactivée                        | Avec `--output json`, écrire la sortie en Base64                               |

Placez les options avant l’identifiant du bac à sable ou juste après celui-ci, et avant `--`.

Les autres utilisateurs de votre ordinateur qui peuvent afficher la liste des processus voient les valeurs de `--env`. Pour un secret, écrivez un fichier avec le mode `0600` dans le bac à sable et lisez-le dans la commande.

### Ressources accessibles à une commande

- **Utilisateur :** `root` dans les bacs à sable Linux et macOS, et `LocalSystem` dans les bacs à sable Windows.
- **Environnement :** dans un bac à sable Linux, `PATH` contient les répertoires système habituels et `HOME` vaut `/root`. Dans une image dont l’assistant invité provient de la version 0.4.3 de l’agent ou d’une version antérieure, `HOME` vaut `/`. Utilisez alors `--env HOME=/root` pour les programmes qui conservent des fichiers dans le répertoire personnel.
- **Entrée :** une commande ne dispose ni d’une entrée standard ni d’un terminal. Les programmes qui posent des questions ne fonctionnent pas. Utilisez leurs options de réponse automatique, comme `apt-get install -y`.
- **Taille :** la taille totale de la commande, de ses variables d’environnement et de son répertoire de travail ne peut pas dépasser 256 Kio. Si le script est plus long, écrivez-le d’abord dans un fichier.

### Commandes de longue durée

La commande s’exécute sur l’appareil, indépendamment de la connexion. Si la connexion est interrompue, la CLI se reconnecte et reprend l’affichage de la sortie.

- Ctrl+C met uniquement fin à la CLI. La commande continue de s’exécuter dans le bac à sable. Pour arrêter une commande, utilisez `--timeout` ou arrêtez son processus à l’aide d’une deuxième commande.
- La CLI ne peut pas se rattacher à une commande qu’elle a lancée précédemment. Le SDK le permet.
- À l’expiration du délai, OwnSand demande aux processus d’un bac à sable Linux ou macOS de s’arrêter, puis force leur arrêt 10 secondes plus tard. Dans un bac à sable Windows, il y met fin immédiatement.
- Pour le cas où la connexion serait interrompue, l’appareil conserve les 8 derniers Mio de la sortie standard et les 8 derniers Mio de la sortie d’erreur standard. Si la sortie que la CLI n’a pas reçue dépasse cette quantité, elle affiche `warning: output was lost`. Si la sortie est volumineuse, écrivez-la dans un fichier du bac à sable, puis lisez ce fichier.

Pour lancer un processus qui continue de s’exécuter après la fin de la commande, placez-le en arrière-plan et redirigez sa sortie vers un fichier :

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'nohup my-server > /var/log/my-server.log 2>&1 &'
```

### Code de sortie {#exit-status}

| Code        | Signification                                                                               |
| ----------- | ------------------------------------------------------------------------------------------- |
| `0` à `255` | Code de sortie de la commande                                                               |
| `124`       | L’expiration du délai a arrêté la commande                                                  |
| `125`       | Le bac à sable s’est arrêté avant la fin de la commande                                     |
| `127`       | La commande n’a pas pu démarrer, par exemple parce que le programme n’existe pas            |
| `128` + n   | Le signal n a mis fin à la commande                                                         |
| `130`       | Vous avez appuyé sur Ctrl+C                                                                 |
| `255`       | La connexion a échoué ou des données de sortie ont été perdues. La commande a pu s’exécuter |

Une commande peut elle-même utiliser les mêmes codes. Pour obtenir un résultat sans ambiguïté dans un script, utilisez la sortie JSON.

### Sortie JSON

```sh
delino ownsand sandbox exec --output json <sandbox-id> -- /bin/sh -c 'echo hello; exit 3'
```

```json
{"event":"started","exec_id":"<exec-id>"}
{"event":"stdout","exec_id":"<exec-id>","offset":0,"data":"hello\n"}
{"event":"exited","exec_id":"<exec-id>","exit_code":3,"timed_out":false,"transport":"peer-to-peer"}
```

La dernière ligne indique le résultat : `exited`, `failed`, `sandbox_ended` ou `data_path_error`. Avec `--output json`, le code de sortie est 0 pour tout résultat complet, même si la commande a échoué. Lisez `exit_code` dans la dernière ligne. Le code est 255 si la connexion a échoué ou si des données de sortie ont été perdues.

## Copier des fichiers {#copy-files}

Copier un fichier vers le bac à sable :

```sh
delino ownsand file write <sandbox-id> /root/project.tar.gz --from project.tar.gz
```

Copier un fichier depuis le bac à sable :

```sh
delino ownsand file read <sandbox-id> /root/result.json --to result.json
```

Sans `--from` ni `--to`, la CLI utilise l’entrée standard et la sortie standard :

```sh
tar -cz src | delino ownsand file write <sandbox-id> /root/src.tar.gz
delino ownsand sandbox exec <sandbox-id> -- tar -xzf /root/src.tar.gz -C /root
```

Il n’existe pas de commande pour copier un répertoire. Créez une archive avec `tar` comme dans cet exemple.

Règles :

- Le chemin dans le bac à sable doit être absolu, par exemple `/root/file` ou `C:\work\file`.
- Le répertoire parent doit exister. Créez-le d’abord à l’aide d’une commande.
- `file write` remplace un fichier existant. Le nouveau contenu apparaît en une seule étape à la fin du transfert, de sorte qu’un programme ne lit jamais un fichier partiel. Si le transfert s’interrompt, l’ancien fichier est conservé.
- `--mode` définit les permissions sous forme de nombre octal. La valeur par défaut est `0644`. Pour un secret, utilisez `--mode 0600`. Les bacs à sable Windows ignorent le mode.
- `file read` ne lit que les fichiers ordinaires. Le bac à sable crée d’abord une copie privée du fichier. Vous obtenez donc toujours une version cohérente, mais il lui faut autant d’espace disque libre que la taille du fichier.
- `file read --to` ne remplace le fichier local qu’une fois le transfert terminé.

## Connexion directe et relais {#transport}

La CLI tente d’abord d’établir une connexion directe et chiffrée à l’appareil. Si les réseaux ne le permettent pas dans un délai d’environ 10 secondes, la CLI utilise le relais de Delino. Le relais transmet les données sans les stocker, mais son utilisation est [payante](/fr/guide/accounts-billing/prices).

L’option `--transport` ou la variable `OWNSAND_TRANSPORT` permet de modifier ce comportement :

| Valeur         | Effet                                                                   |
| -------------- | ----------------------------------------------------------------------- |
| `auto`         | Connexion directe d’abord, puis relais. C’est la valeur par défaut      |
| `peer-to-peer` | Connexion directe uniquement. L’opération échoue si elle est impossible |
| `relay`        | Relais uniquement                                                       |

Pour savoir quelle connexion une commande a utilisée, ajoutez `--verbose` ou consultez `transport` dans le résultat JSON. La page [Réseau](/fr/guide/ownsand/networking) indique les règles de pare-feu pour les connexions directes.

## Étapes suivantes

- [Outil en ligne de commande](/fr/guide/ownsand/cli) : toutes les commandes et variables.
- [SDK Go](/fr/guide/ownsand/go-sdk) : les mêmes opérations dans un programme.
