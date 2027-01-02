# Bacs à sable

Un bac à sable est une machine virtuelle qui s’exécute sur l’un de vos appareils. Toutes les personnes ayant [accès à OwnSand](/fr/guide/ownsand/organizations#roles) et toutes les clés API de l’organisation peuvent créer des bacs à sable, utiliser ceux de l’organisation et les supprimer. Les bacs à sable créés par [SandRun](/fr/guide/sandrun) ne leur sont pas visibles, mais ils utilisent les ressources des mêmes appareils.

## Créer un bac à sable {#create}

Vous avez besoin d’un appareil en ligne dont les limites sont définies et qui dispose de l’image de base, de l’instantané ou du modèle que vous souhaitez utiliser.

### Dans la console

1. Ouvrez **Bacs à sable**, puis sélectionnez **Créer un bac à sable**.
2. Choisissez la **Source** : une image de base, un modèle ou un instantané.
3. Modifiez les ressources, les limites de durée, le réseau et l’appareil selon vos besoins. Par défaut, le formulaire propose 2 vCPU, 4096 Mio de mémoire, 20 Gio de disque, un TTL d’inactivité de 60 minutes, un TTL maximal de 24 heures et un accès réseau sortant.
4. Sélectionnez **Créer**. Le nouveau bac à sable affiche l’état **Création en cours**, puis **En cours d’exécution**.

### Avec la CLI

```sh
delino ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

La commande attend que le bac à sable soit en cours d’exécution. En cas d’échec du bac à sable, la commande se termine avec le code de sortie 1. Pour reprendre la main sans attendre, utilisez `--wait=false`.

Dans un script, utilisez la sortie JSON :

```bash
sandbox_id="$(delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --output json | jq -r .sandbox_id)"
```

## Options de création {#options}

| Option               | Options de la CLI                       | Obligatoire | Règles                                                                                                                                     |
| -------------------- | --------------------------------------- | ----------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| Source               | `--image`, `--template` ou `--snapshot` | oui         | Une seule option. `--image` accepte `linux`, `macos` ou `windows`                                                                          |
| vCPU                 | `--vcpu`                                | oui         | Au moins 1, sans dépasser la limite de vCPU de l’appareil                                                                                  |
| Mémoire              | `--memory`                              | oui         | En Mio                                                                                                                                     |
| Disque               | `--disk`                                | oui         | En Gio. Au moins la taille de l’image de base ou du disque de l’instantané                                                                 |
| TTL d’inactivité     | `--idle-ttl`                            | oui         | Ne doit pas dépasser le TTL maximal. Sans TTL maximal, 7 jours au maximum                                                                  |
| TTL maximal          | `--max-ttl`                             | non         | 7 jours au maximum (`7d` ou `168h`). Sans cette option, le bac à sable n’a [pas de durée de vie maximale](#no-maximum-ttl)                 |
| Priorité             | `--priority`                            | non         | `high`, `normal` (par défaut) ou `low`. Les demandes en file d’attente de priorité plus élevée démarrent en premier. CLI et SDK uniquement |
| Attente dans la file | `--max-queue-wait`                      | non         | Durée d’attente d’une capacité, `24h` au maximum. Sans cette option, seul le placement immédiat est tenté. CLI et SDK uniquement           |
| Réseau               | `--network`                             | non         | `outbound` (par défaut) ou `none`. Les bacs à sable Windows nécessitent `none`                                                             |
| Appareil             | `--device`                              | non         | Identifiant de l’appareil à utiliser                                                                                                       |
| Filtres d’appareils  | `--os`, `--arch`                        | non         | `linux`, `macos` ou `windows`, et `amd64` ou `arm64`                                                                                       |
| Étiquettes           | `--label <key>=<value>`                 | non         | 32 au maximum. Une clé comporte de 1 à 63 octets, une valeur de 255 octets au maximum                                                      |

La CLI accepte des durées telles que `90s`, `30m`, `8h` et `7d`. La priorité (`--priority`) et l’attente dans la file (`--max-queue-wait`) sont des options réservées à la CLI et au SDK et n’apparaissent pas dans la boîte de dialogue **Créer un bac à sable** de la console.

**Avertissement :** Ne placez pas de secrets dans les étiquettes. Tous les membres et toutes les clés API peuvent les lire.

Une fois le bac à sable créé, vous ne pouvez plus modifier ses ressources, ses limites de durée, son réseau ni ses étiquettes. La CLI ne permet pas de filtrer par étiquette. Dans la console, la recherche sur la page **Bacs à sable** porte également sur les étiquettes.

## Comment OwnSand sélectionne un appareil {#placement}

Avant un placement à froid, `CreateSandbox` vérifie d’abord si une machine virtuelle en cours d’exécution correspondante est disponible dans un pool préchauffé de l’organisation. Si aucune ne correspond, OwnSand sélectionne un appareil pour le placement à froid.

Sans `--device`, OwnSand prend en compte tous les appareils qui :

- sont en ligne et correspondent aux filtres,
- peuvent exécuter le système d’exploitation du bac à sable et disposent de la source,
- prennent en charge l’accès sortant si le bac à sable en a besoin,
- disposent de suffisamment de vCPU, de mémoire et d’espace disque libres dans les limites définies, ainsi que de suffisamment d’espace disque libre et de mémoire disponible sur l’ordinateur.

Parmi ces appareils, OwnSand sélectionne le moins sollicité. Pour chaque appareil, il retient la valeur la plus élevée parmi les suivantes : la proportion utilisée de chacune des limites et les taux d’utilisation du processeur et de la mémoire de l’ordinateur. Il sélectionne l’appareil pour lequel cette valeur est la plus faible. Pour un instantané qui inclut l’état de la mémoire, l’appareil capable de restaurer la mémoire est prioritaire. Avec `--device`, OwnSand applique les mêmes règles au seul appareil indiqué.

Si aucun appareil ne convient pour le moment, mais que l’un d’eux pourrait convenir ultérieurement, le placement immédiat renvoie le code d’erreur `unavailable`. Si aucun appareil ne peut convenir, le code est `failed_precondition`. Le message en indique la raison, et la section [Dépannage](/fr/guide/ownsand/troubleshooting#placement-errors) répertorie toutes les raisons possibles.

Avec un délai d’attente maximal dans la file, une pénurie temporaire de capacité place le bac à sable dans l’état **En file d’attente** au lieu de renvoyer `unavailable`. Un bac à sable en file d’attente n’occupe aucune capacité d’appareil. OwnSand démarre les bacs à sable en file d’attente par ordre de priorité (`high`, `normal` ou `low` ; `normal` par défaut) et, à priorité égale, du plus ancien au plus récent. Il met fin au bac à sable avec **Délai d’attente dépassé** (`queue-expired`) lorsque le délai d’attente maximal dans la file expire. Si le TTL maximal expire avant, il met fin au bac à sable avec **Durée de vie maximale écoulée** (`max-ttl-expired`). Supprimer un bac à sable en file d’attente le termine avec **Annulé** (`canceled`).

## États {#states}

| Console                  | CLI                         | Signification                                                                                                                          |
| ------------------------ | --------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| **En file d’attente**    | `SANDBOX_STATE_QUEUED`      | Le bac à sable attend un appareil. Il n’occupe aucune capacité d’appareil.                                                             |
| **Création en cours**    | `SANDBOX_STATE_CREATING`    | L’appareil prépare le disque et démarre la machine virtuelle                                                                           |
| **En cours d’exécution** | `SANDBOX_STATE_RUNNING`     | Le bac à sable accepte les commandes et les opérations sur les fichiers                                                                |
| **En pause**             | `SANDBOX_STATE_PAUSED`      | La machine virtuelle est arrêtée et le contenu de sa mémoire est conservé                                                              |
| **Suppression en cours** | `SANDBOX_STATE_DELETING`    | L’appareil supprime le bac à sable                                                                                                     |
| **Supprimé**             | `SANDBOX_STATE_DELETED`     | Le bac à sable a pris fin. Son disque a été supprimé                                                                                   |
| **Échec**                | `SANDBOX_STATE_FAILED`      | Le bac à sable n’a pas démarré ou l’appareil l’a perdu. Son disque a été supprimé                                                      |
| **Inaccessible**         | `SANDBOX_STATE_UNREACHABLE` | L’appareil est hors ligne. OwnSand affiche également le dernier état connu. Le bac à sable est peut-être toujours en cours d’exécution |

La console et `delino ownsand sandbox list` masquent les bacs à sable supprimés ou en échec. Pour les voir, sélectionnez **Afficher les bacs à sable arrêtés** ou utilisez `--include-ended`. OwnSand conserve les informations relatives à un bac à sable terminé pendant 30 jours.

La suppression ou l’échec d’un bac à sable s’explique par l’une des raisons suivantes :

| Console                           | CLI                    | Cause                                                                                         |
| --------------------------------- | ---------------------- | --------------------------------------------------------------------------------------------- |
| **Suppression par l’appelant**    | `deleted-by-caller`    | Une personne ou un programme l’a supprimé                                                     |
| **Délai d’inactivité expiré**     | `idle-ttl-expired`     | Aucune activité n’a eu lieu pendant toute la durée du TTL d’inactivité                        |
| **Durée de vie maximale écoulée** | `max-ttl-expired`      | Le bac à sable a atteint sa durée de vie maximale                                             |
| **Appareil retiré**               | `device-removed`       | L’appareil a été retiré de l’organisation                                                     |
| **Organisation supprimée**        | `organization-deleted` | L’organisation a été supprimée                                                                |
| **Échec de la création**          | `create-failed`        | L’appareil n’a pas pu démarrer le bac à sable                                                 |
| **Perdu sur l’appareil**          | `lost-on-device`       | L’agent ou l’ordinateur a redémarré, ou la machine virtuelle s’est arrêtée                    |
| **Échec de la restauration**      | `restore-failed`       | L’état de la mémoire enregistré n’a pas pu être restauré à la reprise                         |
| **Délai d’attente dépassé**       | `queue-expired`        | La demande a attendu plus longtemps que son délai maximal dans la file.                       |
| **Annulé**                        | `canceled`             | Une personne ou un programme a supprimé le bac à sable en file d’attente avant son démarrage. |

`sandbox list` affiche les noms courts du tableau. `sandbox get` et la sortie JSON affichent les noms complets, tels que `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`.

## Limites de durée {#time-limits}

Le décompte du **TTL maximal** commence à la création du bac à sable et se poursuit pendant que le bac à sable est en pause.

Le décompte du **TTL d’inactivité** repart de zéro chaque fois que :

- une commande démarre ou se termine,
- un fichier est lu ou écrit,
- le bac à sable reprend son exécution.

Tant qu’une commande s’exécute, le bac à sable n’est pas considéré comme inactif, même si la commande n’affiche rien. Un processus laissé en arrière-plan ne compte plus comme une activité une fois sa commande terminée. Le décompte du TTL d’inactivité est suspendu lorsque le bac à sable est en pause.

### Bacs à sable sans TTL maximal {#no-maximum-ttl}

Pour créer un bac à sable sans durée de vie maximale, omettez `--max-ttl` dans la CLI ou sélectionnez **Aucun TTL maximal** dans la console. Le bac à sable prend fin lorsque vous le supprimez, lorsque son TTL d’inactivité expire, lorsque son appareil est retiré ou son organisation supprimée, ou en cas d’échec. La console affiche **Aucune limite** pour son TTL maximal.

- Un TTL d’inactivité est obligatoire et ne peut pas dépasser 7 jours.
- La CLI refuse une valeur vide ou nulle pour `--max-ttl`. Ainsi, l’absence d’une variable d’environnement du shell ne supprime pas la limite.
- Un tel bac à sable peut retarder une [mise à jour de l’agent](/fr/guide/ownsand/manage-devices#updates), car l’agent n’installe les mises à jour que lorsqu’il n’y a plus aucun bac à sable.

L’appareil fait respecter toutes les limites de durée, même lorsqu’il n’est pas connecté à OwnSand. Vous ne pouvez pas les prolonger. Pour conserver votre travail plus longtemps, copiez les fichiers hors du bac à sable ou créez un [instantané](/fr/guide/ownsand/snapshots-and-templates) avant que le bac à sable ne prenne fin.

## Mettre en pause et reprendre {#pause}

La mise en pause arrête les processeurs de la machine virtuelle. Le contenu de la mémoire et tous les processus sont conservés. Les processus se poursuivent lorsque vous relancez l’exécution du bac à sable.

```sh
delino ownsand sandbox pause <sandbox-id>
delino ownsand sandbox resume <sandbox-id>
```

Dans la console, ouvrez le bac à sable et sélectionnez **Mettre en pause** ou **Reprendre**.

- Par défaut, un bac à sable en pause conserve ses vCPU, sa mémoire et son disque. Il ne survit pas à un redémarrage de l’agent ou de l’appareil.
- Les opérations sur les fichiers échouent lorsque le bac à sable est en pause. Une commande que vous lancez avec [`sandbox exec`](/fr/guide/ownsand/commands-and-files#run-a-command) attend la reprise du bac à sable.
- Lors d’une mise en pause ou d’une reprise, le délai d’attente de la réponse de l’appareil est de 60 secondes au maximum. Après une erreur `unavailable`, vérifiez l’état du bac à sable avant de réessayer, car l’appareil peut encore terminer l’opération.

### Enregistrer la mémoire sur disque (expérimental)

Cette option n’a encore passé avec succès l’ensemble des vérifications sur aucun environnement d’exécution natif. Pour l’essayer, définissez [`OWNSAND_AGENT_MEMORY_STATE_PAUSE=true`](/fr/guide/ownsand/agent#environment-variables) et vérifiez que l’appareil réussit le test `memory-state-pause` pour l’environnement d’exécution concerné. Ce réglage ne garantit pas à lui seul l’enregistrement de l’état.

Lorsque l’agent enregistre l’état et arrête la machine virtuelle, le bac à sable libère ses vCPU et sa mémoire. Il réserve un espace disque supplémentaire égal à la taille de sa mémoire arrondie au Gio supérieur. Si l’espace disque est insuffisant, la mise en pause échoue avec l’erreur `resource_exhausted` et le bac à sable continue de s’exécuter.

Un état intégralement enregistré est conservé après un redémarrage de l’agent, une mise à jour de l’agent ou un redémarrage de l’appareil. Il ne s’agit pas d’une sauvegarde. Le TTL maximal reste en vigueur. Après un redémarrage, les processus peuvent continuer à la reprise, mais vous ne pouvez pas vous rattacher aux anciennes commandes et celles-ci n’empêchent plus l’expiration du TTL d’inactivité.

La reprise nécessite l’appareil d’origine ainsi que suffisamment de vCPU et de mémoire libres. Si l’appareil est hors ligne, occupé ou en train d’installer une mise à jour, patientez et réessayez. Si la machine virtuelle ne peut pas restaurer l’état enregistré, le bac à sable prend fin avec l’erreur `RESTORE_FAILED` au lieu de démarrer avec une mémoire vide.

## Supprimer un bac à sable {#delete}

```sh
delino ownsand sandbox delete <sandbox-id>
```

Dans la console, ouvrez le bac à sable, sélectionnez **Supprimer**, puis **Supprimer le bac à sable**. L’appareil supprime le disque. Les instantanés du bac à sable sont conservés.

Si l’appareil est hors ligne, OwnSand conserve la demande et supprime le bac à sable lorsque l’appareil se reconnecte. Supprimez les bacs à sable dont vous n’avez pas besoin, car un bac à sable inactif consomme des ressources jusqu’à l’expiration de son TTL d’inactivité.

## Étapes suivantes

- [Commandes et fichiers](/fr/guide/ownsand/commands-and-files) : travailler dans le bac à sable.
- [Instantanés et modèles](/fr/guide/ownsand/snapshots-and-templates) : démarrer à partir d’un disque préparé.
