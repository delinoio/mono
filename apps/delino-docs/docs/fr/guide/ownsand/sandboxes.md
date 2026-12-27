# Bacs à sable

Un bac à sable est une machine virtuelle sur l’un de vos appareils. Toute personne ayant [accès à OwnSand](/fr/guide/ownsand/organizations#roles), ainsi que toute clé API de l’organisation, peut créer des bacs à sable, et utiliser ou supprimer ceux de l’organisation. Les bacs à sable créés par [SandRun](/fr/guide/sandrun) ne leur sont pas visibles, mais ils occupent de la capacité sur les mêmes appareils.

## Créer un bac à sable {#create}

Vous avez besoin d’un appareil en ligne sur lequel des limites sont définies et qui dispose de l’image de base, de l’instantané ou du modèle que vous souhaitez utiliser.

### Dans la console

1. Ouvrez **Bacs à sable**, puis sélectionnez **Créer un bac à sable**.
2. Choisissez la **Source** : une image de base, un modèle ou un instantané.
3. Modifiez les ressources, les limites de durée, le réseau et l’appareil selon vos besoins. Par défaut, le formulaire propose 2 vCPU, 4096 Mio de mémoire, 20 Gio d’espace disque, un TTL d’inactivité de 60 minutes, un TTL maximal de 24 heures et un accès réseau sortant.
4. Sélectionnez **Créer**. Le nouveau bac à sable affiche l’état **En cours de création**, puis **En cours d’exécution**.

### Avec la CLI

```sh
delino ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

La commande attend que le bac à sable soit en cours d’exécution. Si le bac à sable échoue, la commande se termine avec le code de sortie 1. Pour ne pas attendre, utilisez `--wait=false`.

Dans un script, utilisez la sortie JSON :

```bash
sandbox_id="$(delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --output json | jq -r .sandbox_id)"
```

## Options de création {#options}

| Option              | Options de la CLI                       | Obligatoire | Règles                                                                                                                     |
| ------------------- | --------------------------------------- | ----------- | -------------------------------------------------------------------------------------------------------------------------- |
| Source              | `--image`, `--template` ou `--snapshot` | oui         | Une seule option. `--image` accepte `linux`, `macos` ou `windows`                                                          |
| vCPU                | `--vcpu`                                | oui         | Au moins 1, sans dépasser la limite de vCPU de l’appareil                                                                  |
| Mémoire             | `--memory`                              | oui         | En Mio                                                                                                                     |
| Disque              | `--disk`                                | oui         | En Gio. Au moins la taille de l’image de base ou du disque de l’instantané                                                 |
| TTL d’inactivité    | `--idle-ttl`                            | oui         | Ne doit pas dépasser le TTL maximal. Sans TTL maximal, 7 jours au maximum                                                  |
| TTL maximal         | `--max-ttl`                             | non         | 7 jours au maximum (`7d` ou `168h`). Sans cette option, le bac à sable n’a [pas de durée de vie maximale](#no-maximum-ttl) |
| Réseau              | `--network`                             | non         | `outbound` (par défaut) ou `none`. Les bacs à sable Windows nécessitent `none`                                             |
| Appareil            | `--device`                              | non         | Identifiant de l’appareil à utiliser                                                                                       |
| Filtres d’appareils | `--os`, `--arch`                        | non         | `linux`, `macos` ou `windows`, et `amd64` ou `arm64`                                                                       |
| Étiquettes          | `--label <key>=<value>`                 | non         | 32 au maximum. Une clé comporte de 1 à 63 octets et une valeur, 255 octets au maximum                                      |

La CLI accepte des durées telles que `90s`, `30m`, `8h` et `7d`.

**Avertissement :** Ne placez pas de secrets dans les étiquettes. Tous les membres et toutes les clés API peuvent les lire.

Vous ne pouvez pas modifier les ressources, les limites de durée, le réseau ou les étiquettes d’un bac à sable après sa création. La CLI ne permet pas de filtrer par étiquette. Dans la console, la recherche sur la page **Bacs à sable** porte également sur les étiquettes.

## Comment OwnSand sélectionne un appareil {#placement}

Sans `--device`, OwnSand prend en compte tous les appareils qui remplissent ces conditions :

- l’appareil est en ligne et correspond aux filtres,
- il peut exécuter le système d’exploitation du bac à sable et dispose de la source,
- il prend en charge l’accès sortant si le bac à sable en a besoin,
- il lui reste assez de vCPU, de mémoire et d’espace disque dans ses limites, et l’ordinateur a assez d’espace disque libre et de mémoire disponible.

Parmi ces appareils, OwnSand sélectionne le moins chargé. Pour chaque appareil, il retient la plus élevée de ces valeurs : la part utilisée de chaque limite et l’utilisation du processeur et de la mémoire de l’ordinateur. Il choisit l’appareil pour lequel cette valeur est la plus basse. Pour un instantané avec état de la mémoire, l’appareil capable de restaurer la mémoire est prioritaire. Avec `--device`, OwnSand applique les mêmes règles à cet appareil uniquement.

Si aucun appareil ne convient pour le moment, mais qu’un appareil pourrait convenir plus tard, le code d’erreur est `unavailable`. Si aucun appareil ne pourra jamais convenir, le code est `failed_precondition`. Le message indique la raison, et la page [Dépannage](/fr/guide/ownsand/troubleshooting#placement-errors) répertorie toutes les raisons. OwnSand ne met pas les demandes en file d’attente. Réessayez donc plus tard.

## États {#states}

| Console                     | CLI                         | Signification                                                                                                                  |
| --------------------------- | --------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| **En cours de création**    | `SANDBOX_STATE_CREATING`    | L’appareil prépare le disque et démarre la machine virtuelle                                                                   |
| **En cours d’exécution**    | `SANDBOX_STATE_RUNNING`     | Le bac à sable accepte les commandes et les opérations sur les fichiers                                                        |
| **En pause**                | `SANDBOX_STATE_PAUSED`      | La machine virtuelle est arrêtée et le contenu de sa mémoire est conservé                                                      |
| **En cours de suppression** | `SANDBOX_STATE_DELETING`    | L’appareil supprime le bac à sable                                                                                             |
| **Supprimé**                | `SANDBOX_STATE_DELETED`     | Le bac à sable a pris fin. Son disque a été supprimé                                                                           |
| **Échec**                   | `SANDBOX_STATE_FAILED`      | Le bac à sable n’a pas démarré ou l’appareil l’a perdu. Son disque a été supprimé                                              |
| **Inaccessible**            | `SANDBOX_STATE_UNREACHABLE` | L’appareil est hors ligne. OwnSand affiche aussi le dernier état connu. Le bac à sable peut toujours être en cours d’exécution |

La console et `delino ownsand sandbox list` masquent les bacs à sable supprimés et ceux en échec. Pour les voir, sélectionnez **Afficher les bacs à sable arrêtés** ou utilisez `--include-ended`. OwnSand conserve la trace d’un bac à sable terminé pendant 30 jours.

La suppression ou l’échec d’un bac à sable a l’une des causes suivantes :

| Console                           | CLI                    | Cause                                                                      |
| --------------------------------- | ---------------------- | -------------------------------------------------------------------------- |
| **Suppression par l’appelant**    | `deleted-by-caller`    | Une personne ou un programme l’a supprimé                                  |
| **Délai d’inactivité expiré**     | `idle-ttl-expired`     | Aucune activité n’a eu lieu pendant la durée du TTL d’inactivité           |
| **Durée de vie maximale écoulée** | `max-ttl-expired`      | Le bac à sable a atteint sa durée de vie maximale                          |
| **Appareil retiré**               | `device-removed`       | L’appareil a été retiré de l’organisation                                  |
| **Organisation supprimée**        | `organization-deleted` | L’organisation a été supprimée                                             |
| **Échec de la création**          | `create-failed`        | L’appareil n’a pas pu démarrer le bac à sable                              |
| **Perdu sur l’appareil**          | `lost-on-device`       | L’agent ou l’ordinateur a redémarré, ou la machine virtuelle s’est arrêtée |

`sandbox list` affiche les noms courts du tableau. `sandbox get` et la sortie JSON affichent les noms complets, tels que `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`.

## Limites de durée {#time-limits}

Le **TTL maximal** commence à la création du bac à sable et inclut le temps passé en pause.

Le **TTL d’inactivité** repart de zéro à chacun des événements suivants :

- le début ou la fin d’une commande,
- la lecture ou l’écriture d’un fichier,
- la reprise du bac à sable.

Tant qu’une commande s’exécute, le bac à sable n’est pas considéré comme inactif, même si la commande n’affiche rien. Un processus laissé en arrière-plan ne compte plus une fois sa commande terminée. Le temps d’inactivité n’est pas décompté lorsque le bac à sable est en pause.

### Bacs à sable sans TTL maximal {#no-maximum-ttl}

Pour créer un bac à sable sans durée de vie maximale, omettez `--max-ttl` dans la CLI ou sélectionnez **Aucun TTL maximal** dans la console. Le bac à sable prend fin lorsque vous le supprimez, lorsque son TTL d’inactivité expire, lorsque son appareil est retiré ou son organisation supprimée, ou en cas d’échec. La console affiche **Aucune limite** pour son TTL maximal.

- Le TTL d’inactivité est obligatoire et ne peut pas dépasser 7 jours.
- La CLI refuse une valeur vide ou nulle pour `--max-ttl`, de sorte qu’une variable de shell manquante ne supprime pas la limite.
- L’agent de l’appareil doit prendre en charge ces bacs à sable. OwnSand ne sélectionne pas d’appareil doté d’un agent plus ancien. Si aucun appareil ne les prend en charge, la commande échoue avec le message `the device agent does not support sandboxes without max_ttl; update the agent`.
- Un tel bac à sable peut retarder une [mise à jour de l’agent](/fr/guide/ownsand/manage-devices#updates), car l’agent n’installe une mise à jour que lorsqu’il n’existe aucun bac à sable.

L’appareil applique toutes les limites de durée, même lorsqu’il n’est pas connecté à OwnSand. Vous ne pouvez pas les prolonger. Pour conserver votre travail plus longtemps, copiez les fichiers hors du bac à sable ou prenez un [instantané](/fr/guide/ownsand/snapshots-and-templates) avant la fin du bac à sable.

## Mettre en pause et reprendre {#pause}

La mise en pause arrête les processeurs de la machine virtuelle. Le contenu de la mémoire et tous les processus sont conservés. Les processus poursuivent leur exécution à la reprise.

```sh
delino ownsand sandbox pause <sandbox-id>
delino ownsand sandbox resume <sandbox-id>
```

Dans la console, ouvrez le bac à sable et sélectionnez **Mettre en pause** ou **Reprendre**.

- Les vCPU, la mémoire et le disque d’un bac à sable en pause comptent toujours dans les limites de l’appareil. La mise en pause ne libère pas de ressources.
- Les commandes et les opérations sur les fichiers échouent lorsque le bac à sable est en pause.
- Un bac à sable en pause ne survit pas au redémarrage de l’agent ou de l’appareil.
- Une mise en pause ou une reprise attend la réponse de l’appareil pendant 60 secondes au maximum. Après une erreur `unavailable`, vérifiez l’état du bac à sable avant de réessayer, car l’appareil peut encore terminer l’opération.

## Supprimer un bac à sable {#delete}

```sh
delino ownsand sandbox delete <sandbox-id>
```

Dans la console, ouvrez le bac à sable, sélectionnez **Supprimer**, puis **Supprimer le bac à sable**. Le disque est supprimé de l’appareil. Les instantanés du bac à sable sont conservés.

Si l’appareil est hors ligne, OwnSand conserve la demande et supprime le bac à sable lorsque l’appareil se reconnecte. Supprimez les bacs à sable dont vous n’avez pas besoin, car un bac à sable inactif mobilise des ressources jusqu’à l’expiration de son TTL d’inactivité.

## Étapes suivantes

- [Commandes et fichiers](/fr/guide/ownsand/commands-and-files) : travailler dans le bac à sable.
- [Instantanés et modèles](/fr/guide/ownsand/snapshots-and-templates) : démarrer à partir d’un disque préparé.
