# Instantanés et modèles

Un instantané enregistre le disque d’un bac à sable. Un modèle donne un nom à un instantané. Vous pouvez créer de nombreux bacs à sable à partir d’un même instantané ou modèle, et chacun dispose de sa propre copie du disque.

Utilisez-les pour installer vos outils une seule fois et les retrouver dans chaque nouveau bac à sable.

## Préparer un modèle {#prepare}

Cet exemple nécessite une [image Linux avec un gestionnaire de paquets](/fr/guide/ownsand/larger-linux-image).

1. Créez un bac à sable et installez vos outils :

   ```sh
   delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 4h
   delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y nodejs npm'
   ```

2. Supprimez les identifiants et les données auxquels les futurs utilisateurs ne doivent pas avoir accès. Un instantané contient tous les fichiers du disque.
3. Créez l’instantané :

   ```sh
   delino ownsand snapshot create <sandbox-id>
   ```

   La sortie contient un `snapshot_id` et l’état `SNAPSHOT_STATE_CREATING`.

4. Attendez que l’instantané soit prêt. Répétez cette commande jusqu’à ce que l’état soit `SNAPSHOT_STATE_READY` :

   ```sh
   delino ownsand snapshot get <snapshot-id>
   ```

5. Créez le modèle :

   ```sh
   delino ownsand template create --snapshot <snapshot-id> --name node-tools
   ```

6. Créez des bacs à sable à partir de ce modèle. La taille du disque doit être au moins égale à celle du disque de l’instantané.

   ```sh
   delino ownsand sandbox create --template <template-id> --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 8h
   ```

Vous pouvez ensuite supprimer le premier bac à sable. L’instantané est conservé.

Dans la console, ouvrez le bac à sable et sélectionnez **Créer un instantané**. Ouvrez ensuite **Instantanés**. Pour chaque instantané prêt, les actions **Exporter**, **Créer un modèle** et **Supprimer** sont disponibles. Le modèle apparaît dans la liste **Modèles** et figure parmi les sources du formulaire **Créer un bac à sable**.

## Contenu d’un instantané {#contents}

- Un instantané contient l’intégralité du disque. Un bac à sable créé à partir d’un instantané démarre depuis le disque, comme un ordinateur que vous allumez. Aucun programme n’y est donc encore en cours d’exécution.
- Dans un bac à sable Linux, les répertoires `/tmp`, `/run` et `/dev/shm` résident en mémoire. Leurs fichiers disparaissent donc lors d’un nouveau démarrage.
- Un bac à sable en cours d’exécution se met brièvement en pause pendant que l’appareil copie le disque, puis reprend son exécution. Sur les appareils Linux en mode `OUTBOUND`, les instantanés de disque seul effectuent une synchronisation au mieux et gèlent le système de fichiers racine de l’invité via `ownsand-guest`. Cela nécessite une image Linux dotée d’un utilitaire invité compatible ; sinon, la capture échoue avec `FAILED_PRECONDITION`. Les fichiers qu’un programme n’a pas encore écrits sur le disque peuvent toujours manquer. Pour garantir une cohérence applicative dans les bases de données, arrêtez d’abord le programme.
- Vous pouvez créer un instantané d’un bac à sable en cours d’exécution ou en pause.

### État de la mémoire

Pour un bac à sable en mode réseau `none` sur un appareil Linux ou un Mac, l’instantané peut également contenir la mémoire. Un nouveau bac à sable reprend alors avec les programmes qui étaient en cours d’exécution. Toutes les conditions suivantes doivent être remplies :

- Le nouveau bac à sable s’exécute sur l’appareil qui a créé l’instantané.
- Il dispose du même nombre de vCPU, de la même quantité de mémoire et de la même taille de disque que l’instantané, et son mode réseau est `none`.
- L’hyperviseur de l’appareil peut lire la mémoire enregistrée.

Si l’une de ces conditions n’est pas remplie, OwnSand démarre normalement le bac à sable à partir du disque. Le champ `restore_path` du bac à sable indique le mode de restauration utilisé : `SANDBOX_RESTORE_PATH_MEMORY_STATE` ou `SANDBOX_RESTORE_PATH_DISK_COLD_BOOT`.

**Avertissement :** la mémoire peut contenir des mots de passe et des clés des programmes qui étaient en cours d’exécution. Traitez un tel instantané comme un secret.

## Instantanés locaux et exportés {#export}

Un nouvel instantané reste sur l’appareil qui l’a créé. Seul cet appareil peut créer des bacs à sable à partir de cet instantané. Si vous en avez besoin sur d’autres appareils, exportez-le. OwnSand enregistre alors une copie dans le stockage cloud de Delino.

1. Dans la console, ouvrez **Instantanés** et sélectionnez **Exporter**. En ligne de commande :

   ```sh
   delino ownsand snapshot export <snapshot-id>
   ```

2. Attendez que la console affiche **Exporté**. En ligne de commande, `export_state` vaut `SNAPSHOT_EXPORT_STATE_EXPORTED`.
3. Créez un bac à sable à partir de l’instantané ou de son modèle. Si l’appareil sélectionné ne dispose pas d’une copie, il télécharge d’abord l’instantané. Le bac à sable reste à l’état de création pendant le téléchargement. Le téléchargement doit se terminer dans les 2 heures et avant l’expiration de la durée de vie maximale (TTL) du bac à sable, si elle est définie.

| État de l’exportation                   | Signification                                                                                                                                                      |
| --------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **Uniquement sur l’appareil d’origine** | L’instantané est local                                                                                                                                             |
| **Exportation en cours**                | L’appareil transfère l’instantané vers le cloud                                                                                                                    |
| **Exporté**                             | La copie est terminée                                                                                                                                              |
| **Échec de l’exportation**              | Le transfert s’est interrompu, par exemple parce que l’appareil était hors ligne ou que l’exportation est restée inachevée pendant 7 jours. Relancez l’exportation |

Avant d’exporter, tenez compte des points suivants :

- Un instantané exporté ne fonctionne que sur des appareils dotés du même système d’exploitation et de la même architecture que l’appareil d’origine. Un instantané macOS nécessite également un Mac compatible avec son modèle matériel.
- La taille de l’exportation correspond à la taille totale du disque, et non à celle de la seule partie utilisée. L’instantané d’un bac à sable doté d’un disque de 20 Gio occupe au moins 20 Gio. Le [stockage](/fr/guide/accounts-billing/prices) vous est facturé jusqu’à la suppression de l’instantané, et au minimum pendant 24 heures pour chaque exportation. Pour les modèles que vous exportez, utilisez un disque de petite taille.
- L’appareil doit disposer de suffisamment d’espace disque libre pour stocker une copie temporaire lors d’une exportation ou d’un téléchargement.
- Les exportations d’instantanés inachevées échouent automatiquement au bout de 7 jours, et OwnSand nettoie les parties transférées.
- Un instantané exporté est conservé lorsque son appareil est retiré. Un instantané local est perdu avec son appareil.

Vous ne pouvez pas supprimer uniquement la copie exportée. Supprimez plutôt l’instantané.

## Supprimer des instantanés et des modèles {#delete}

```sh
delino ownsand template delete <template-id>
delino ownsand snapshot delete <snapshot-id>
```

- Vous ne pouvez pas supprimer un instantané tant qu’un modèle l’utilise. Supprimez d’abord le modèle.
- Vous ne pouvez pas supprimer un instantané ou un modèle tant qu’un pool préchauffé actif l’utilise (`an active warm pool references this source`). Supprimez d’abord le pool préchauffé.
- Lorsque vous supprimez un modèle, son instantané est conservé.
- Les bacs à sable que vous avez créés à partir de l’instantané continuent de fonctionner.
- Si un appareil qui possède une copie est hors ligne, il supprime la copie lorsqu’il se reconnecte.

OwnSand ne supprime pas automatiquement les anciens instantanés. Ils occupent de l’espace sur le disque de l’appareil, mais ne sont pas comptabilisés dans sa limite d’espace disque.

## Mettre à jour un modèle

Vous ne pouvez pas modifier un modèle ni son nom. Créez plutôt un bac à sable à partir du modèle, modifiez le bac à sable, puis créez un nouvel instantané et un nouveau modèle. Le nom d’un modèle doit être unique au sein de l’organisation et ne pas dépasser 100 octets. Utilisez donc un nouveau nom, par exemple `node-tools-2`. Indiquez le nouvel identifiant aux programmes qui utilisent celui du modèle.

## Étapes suivantes

- [Bacs à sable](/fr/guide/ownsand/sandboxes) : toutes les options de création.
- [SandRun](/fr/guide/sandrun) : utiliser un modèle pour les exécuteurs.
