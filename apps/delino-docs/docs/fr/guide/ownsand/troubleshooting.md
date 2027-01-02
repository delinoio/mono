# Dépannage

Recherchez le message ou le symptôme et appliquez la solution indiquée. Commencez par ces commandes :

- Sur l’appareil : exécutez `ownsand-agent status` en tant que root ou administrateur. Consultez ensuite le [journal de l’agent](/fr/guide/ownsand/agent#files).
- Sur votre ordinateur : exécutez à nouveau la commande de la CLI avec `--verbose`.

## Inscription {#enrollment}

| Message                                                             | Cause et solution                                                                                                                                                                                    |
| ------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid enrollment token`                                          | Le jeton est incorrect, a expiré, a été révoqué ou a déjà été utilisé. Créez-en un autre                                                                                                             |
| `the enrollment token is empty`                                     | Vous avez appuyé sur Entrée sans saisir de jeton, ou le fichier du jeton est vide                                                                                                                    |
| `enrollment link expired or closed. Run ownsand-agent enroll again` | Le lien n’a pas été approuvé dans les 10 minutes, ou il n’est plus disponible. Relancez la commande et approuvez le nouveau lien                                                                     |
| `this device is already enrolled; run ... reset first`              | La machine appartient à une organisation. Retirez-la de cette organisation et [réinitialisez l’appareil](/fr/guide/ownsand/manage-devices#reset)                                                     |
| `billing account required` ou `billing blocked`                     | L’organisation ne peut pas ajouter d’appareils pour le moment. Consultez la section [Facturation](#billing)                                                                                          |
| `enrollment timed out`, `connection refused` ou `no such host`      | L’appareil ne peut pas joindre `ownsand-relay.api.delino.io` sur le port TCP 443. Vérifiez le [pare-feu](/fr/guide/ownsand/networking#firewall) et exécutez à nouveau la commande avec le même jeton |
| `permission denied` pour le répertoire d’état                       | Exécutez la commande en tant que root ou administrateur                                                                                                                                              |

## L’appareil est hors ligne {#offline}

1. Vérifiez que le service est en cours d’exécution. Utilisez les commandes pour [Linux](/fr/guide/ownsand/linux-devices#service), [macOS](/fr/guide/ownsand/macos-devices#service) ou [Windows](/fr/guide/ownsand/windows-devices#service).
2. Consultez les dernières lignes du journal.

| Message du journal ou symptôme                                       | Cause et solution                                                                                                                                                                     |
| -------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is not enrolled`                                         | L’appareil n’est pas inscrit ou a été retiré. Le service s’arrête avec le code 3. Inscrivez l’appareil et démarrez le service                                                         |
| `open state directory failed`                                        | L’agent ne peut pas utiliser son répertoire de données. Vérifiez que celui-ci se trouve sur un disque disponible et que seuls root ou les administrateurs en sont propriétaires       |
| `sandbox runtime unavailable`                                        | Consultez le champ `error` du message. Si vous avez défini `OWNSAND_AGENT_RUNTIME`, supprimez cette variable et réinstallez le service                                                |
| `invalid OWNSAND_AGENT_LOG_LEVEL`                                    | Utilisez `debug`, `info`, `warn` ou `error` et réinstallez le service                                                                                                                 |
| Erreurs de connexion répétées                                        | Un pare-feu bloque le port TCP 443, ou un proxy ne prend pas en charge HTTP/2 de bout en bout                                                                                         |
| L’appareil se connecte et se déconnecte sans cesse                   | Deux machines peuvent avoir la même identité, par exemple après la copie d’un disque. [Réinitialisez](/fr/guide/ownsand/manage-devices#reset) l’une d’elles et inscrivez-la à nouveau |
| L’appareil est un ordinateur portable ou un Mac qui se met en veille | Désactivez la mise en veille                                                                                                                                                          |

## Vérifications de l’appareil {#device-checks}

`ownsand-agent status` affiche la liste des vérifications de l’appareil. Une vérification dont l’état est `failed` limite les bacs à sable que l’appareil peut exécuter.

| Vérification                 | Appareil | Solution                                                                                                                                                                                          |
| ---------------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `kvm-access`                 | Linux    | `/dev/kvm` n’existe pas ou n’est pas accessible. Activez la virtualisation dans le micrologiciel ou la virtualisation imbriquée dans le cloud. Assurez-vous que le module KVM du noyau est chargé |
| `firecracker-binary`         | Linux    | Installez Firecracker `v1.17.0` dans un répertoire figurant dans le `PATH` du service, par exemple `/usr/local/bin`                                                                               |
| `firecracker-jail`           | Linux    | L’agent ne peut pas isoler Firecracker. Exécutez le service en tant que root avec toutes ses capacités, comme le fait la [définition de service fournie](/fr/guide/ownsand/linux-devices#service) |
| `outbound-network`           | Linux    | Installez les programmes indiqués dans les détails (`ip` ou `nft`) et exécutez le service en tant que root. Les bacs à sable utilisant le mode réseau `none` fonctionnent toujours                |
| `linux-base-image`           | Tous     | Exécutez `ownsand-agent image install` ou copiez vos propres fichiers `vmlinux` et `rootfs.ext4` dans le [répertoire des images](/fr/guide/ownsand/base-images#linux-image)                       |
| `virtualization-framework`   | macOS    | Le Mac ne peut pas démarrer de machines virtuelles, par exemple parce qu’il est lui-même une machine virtuelle                                                                                    |
| `virtualization-entitlement` | macOS    | La signature de l’agent est absente ou a été modifiée. Réinstallez le fichier d’origine de la version publiée                                                                                     |
| `macos-base-image`           | macOS    | Nécessaire uniquement pour les bacs à sable macOS. [Créez l’image](/fr/guide/ownsand/macos-devices#macos-base-image)                                                                              |
| `hyper-v`                    | Windows  | Activez Hyper-V et redémarrez l’ordinateur. Exécutez l’agent en tant que service ou dans une invite de commandes avec élévation de privilèges                                                     |
| `windows-base-image`         | Windows  | Nécessaire uniquement pour les bacs à sable Windows. [Créez l’image](/fr/guide/ownsand/windows-devices#windows-base-image)                                                                        |

Si l’état indique `Capabilities: unknown`, l’agent en cours d’exécution ne s’est pas encore connecté.

## Aucun appareil ne peut exécuter le bac à sable {#placement-errors}

Le message commence par `no device can run the sandbox:` et se termine par un motif. Même si vous avez plusieurs appareils, le message n’affiche qu’un seul motif.

Les motifs suivants correspondent au code `failed_precondition`. Modifiez la requête ou l’appareil :

| Motif                                                                                                                                                               | Solution                                                                                                                                           |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| `no enrolled device`                                                                                                                                                | Ajoutez un appareil                                                                                                                                |
| `the request has more vCPUs than the device vCPU limit`, `the request needs more memory than the device limit`, `the request needs more disk than the device limit` | Demandez moins de ressources ou augmentez les [limites](/fr/guide/ownsand/manage-devices#limits). Les limites d’un nouvel appareil sont fixées à 0 |
| `the device has not built the base image`                                                                                                                           | Installez l’image de base sur l’appareil                                                                                                           |
| `the device does not support the guest OS`, `the device does not support macOS guests`                                                                              | Utilisez un appareil figurant dans la [liste des appareils pris en charge](/fr/guide/ownsand) ou corrigez une vérification en échec                |
| `the request needs more disk than a Hyper-V Linux guest supports`, `the request needs more disk than a Hyper-V Windows guest supports`                              | Demandez un disque plus petit. Sur un appareil Windows, le disque d’un bac à sable Linux ne peut pas dépasser 2040 Gio                             |
| `the device cannot provide outbound networking`                                                                                                                     | Corrigez la vérification `outbound-network` ou utilisez `--network none`                                                                           |
| `Windows guests require NONE networking`                                                                                                                            | Utilisez `--network none`                                                                                                                          |
| `macOS guests need an Apple silicon Mac`                                                                                                                            | Utilisez un Mac                                                                                                                                    |
| `host OS does not match`, `architecture does not match`                                                                                                             | Modifiez `--os` ou `--arch`                                                                                                                        |
| `the snapshot is not on this device and is not exported`                                                                                                            | Exportez l’instantané ou supprimez `--device`                                                                                                      |
| `the snapshot needs a device with the same OS and architecture`                                                                                                     | Utilisez un appareil semblable à celui d’origine                                                                                                   |
| `the device does not support the snapshot's macOS hardware model`                                                                                                   | Utilisez le Mac d’origine ou créez l’instantané sur l’autre Mac                                                                                    |
| `the device lacks the virtualization entitlement`                                                                                                                   | Réinstallez l’agent d’origine pour macOS                                                                                                           |

Les motifs suivants correspondent au code `unavailable`. Réessayez plus tard :

| Motif                                                                                                                                | Solution                                                                                                                                                                                                                                      |
| ------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is offline`                                                                                                              | Consultez la section [L’appareil est hors ligne](#offline)                                                                                                                                                                                    |
| `the device paused new work`                                                                                                         | Les nouvelles tâches ont été mises en pause localement sur l’appareil (par exemple, depuis une application de bureau locale telle que Lino). Reprenez son activité sur cet appareil lorsqu’il est de nouveau prêt à accepter des bacs à sable |
| `running sandboxes hold the vCPU capacity`, `running sandboxes hold the memory capacity`, `running sandboxes hold the disk capacity` | Patientez ou supprimez des bacs à sable. Les bacs à sable en pause occupent également des ressources                                                                                                                                          |
| `the device does not have enough free disk space`                                                                                    | Supprimez des instantanés ou libérez de l’espace disque sur l’appareil                                                                                                                                                                        |
| `the host has insufficient available memory`                                                                                         | L’ordinateur dispose de moins de mémoire libre que ce dont le bac à sable a besoin. Fermez des programmes sur l’appareil ou demandez moins de mémoire                                                                                         |
| `the device already runs two macOS guests`                                                                                           | Patientez ou supprimez un bac à sable macOS                                                                                                                                                                                                   |
| `a running sandbox uses the macOS machine identifier of the snapshot`                                                                | Un seul bac à sable macOS issu de la même machine d’origine peut s’exécuter à la fois. Patientez ou supprimez l’autre bac à sable                                                                                                             |
| `the device has not reported its capabilities`                                                                                       | L’agent vient de se connecter. Réessayez dans une minute                                                                                                                                                                                      |
| `the device is draining for an agent update`, `the device is installing an agent update`, `the device runs a revoked agent version`  | Attendez que les bacs à sable en cours d’exécution se terminent et que la [mise à jour](/fr/guide/ownsand/manage-devices#updates) soit installée                                                                                              |

L’erreur `device not found` signifie que `--device` désigne un appareil qui n’existe pas dans cette organisation.

## Le bac à sable se termine avec « Échec de la création » {#create-failed}

OwnSand ne transmet pas la cause à la console ni à la CLI. Recherchez `sandbox create failed` et l’ID du bac à sable dans le journal de l’agent. Sur un appareil Linux :

```sh
sudo journalctl -u ownsand-agent | grep 'sandbox create failed' | tail
```

Causes courantes :

- **Le disque est trop petit.** Le journal contient `the Linux base image needs at least` ou `the snapshot disk needs at least` ainsi que la taille requise. Demandez un disque plus grand. Pour un bac à sable macOS ou Windows, comparez la taille du disque à celle de l’image.
- **Le système invité ne répond pas.** Le bac à sable reste un certain temps en cours de création, puis échoue. Dans votre propre image Linux, vérifiez que `/sbin/init` est l’utilitaire invité, que cet utilitaire est un exécutable statique adapté à l’architecture de l’appareil et que l’image ne contient pas de table de partitions.
- **La jail ne peut pas être mise en place.** Sous Linux, le répertoire d’état se trouve sur un système de fichiers monté avec `noexec` ou `nodev`, ou Firecracker n’est pas un exécutable statique. Consultez [Jail Firecracker](/fr/guide/ownsand/linux-devices#jail).
- **Le réseau ne peut pas démarrer.** Sous Linux, une interface de l’appareil utilise une adresse dans la plage `172.30.0.0/16`, ou `nft` a signalé une erreur. Faites un essai avec `--network none`.
- **L’appareil n’a plus d’espace disque disponible ou une limite a changé.** Vérifiez l’espace disque libre et les limites de l’appareil.
- **Le téléchargement d’un instantané exporté a échoué.** Vérifiez que l’appareil peut joindre `*.r2.cloudflarestorage.com`.

## Le bac à sable se termine de manière inattendue {#ended}

| Motif                             | Cause et solution                                                                                                                                                                        |
| --------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Délai d’inactivité expiré**     | Aucune commande n’a été exécutée et aucun fichier n’a été copié. Un processus en arrière-plan ne compte pas. Allongez le délai d’inactivité ou laissez une commande en cours d’exécution |
| **Durée de vie maximale écoulée** | Le bac à sable a atteint sa durée de vie maximale. Le temps passé en pause est comptabilisé                                                                                              |
| **Perdu sur l’appareil**          | L’agent ou l’appareil a redémarré, une mise à jour du système d’exploitation a redémarré l’ordinateur, ou le système du bac à sable a planté ou s’est arrêté                             |
| **Appareil retiré**               | Un administrateur a retiré l’appareil                                                                                                                                                    |

## Commandes et fichiers {#operations}

| Message                                                                                                       | Cause et solution                                                                                                                                                                                                 |
| ------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the command could not start (program-not-found)`                                                             | Le programme n’existe pas dans le bac à sable ou ne figure pas dans le `PATH`. La petite image Linux contient uniquement BusyBox                                                                                  |
| `program interpreter is not available`                                                                        | Le programme nécessite des bibliothèques partagées ou un interpréteur absents de l’image. Utilisez une [image plus volumineuse](/fr/guide/ownsand/larger-linux-image)                                             |
| `the command could not start (permission-denied)`                                                             | Le fichier n’est pas exécutable. Définissez son mode avec `file write --mode 0755`                                                                                                                                |
| `sandbox is not in a state that allows this request`                                                          | Le bac à sable est en pause ou en cours d’arrêt. S’il est en pause, reprenez-le                                                                                                                                   |
| `Sandbox <id> is paused; waiting until it resumes. ...`                                                       | `sandbox exec` attend un bac à sable en pause. Reprenez le bac à sable ou appuyez sur Ctrl+C                                                                                                                      |
| `operation expired, or the caller's clock may be behind`, `operation ID is more than 5 minutes in the future` | Les horloges de votre ordinateur et de l’appareil ne sont pas synchronisées. L’horloge de votre ordinateur peut avoir au maximum 15 minutes de retard ou 5 minutes d’avance. Réglez l’heure sur les deux machines |
| `write: parent directory does not exist`                                                                      | Créez d’abord le répertoire à l’aide d’une commande                                                                                                                                                               |
| `write: target is a directory`                                                                                | Indiquez le chemin complet du fichier, et non celui du répertoire                                                                                                                                                 |
| `read: path is not a regular file`                                                                            | Créez une archive du répertoire avec `tar`, puis lisez l’archive                                                                                                                                                  |
| `no space left on the guest disk`                                                                             | Supprimez des fichiers ou créez un bac à sable avec un disque plus grand. Une lecture nécessite également de l’espace pour une copie                                                                              |
| `warning: output was lost`                                                                                    | La commande a produit plus de données en sortie que la connexion ne pouvait en transférer. Redirigez la sortie vers un fichier                                                                                    |
| `data path: ...` et code de sortie 255                                                                        | La connexion a échoué. Avant de relancer la commande, vérifiez dans le bac à sable si elle a déjà été exécutée                                                                                                    |
| Chaque commande démarre après environ 10 secondes                                                             | Le relais n’est utilisé qu’après l’échec de la connexion directe. Autorisez le trafic UDP ou définissez `OWNSAND_TRANSPORT=relay`                                                                                 |

## Mise en pause, reprise, instantanés et modèles {#snapshots}

| Message                                                                                                  | Cause et solution                                                                             |
| -------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| `the agent did not confirm the sandbox command`, `the agent did not confirm the requested sandbox state` | L’appareil n’a pas répondu dans les 60 secondes. Consultez l’état du bac à sable et réessayez |
| `the sandbox's device is offline`, `the sandbox's device has no live agent channel`                      | Consultez la section [L’appareil est hors ligne](#offline)                                    |
| `PauseSandbox is not allowed in state ...` et messages similaires                                        | Le bac à sable n’est ni en cours d’exécution ni en pause                                      |
| `only a ready snapshot can be exported`, `only a ready snapshot can back a template`                     | Attendez que l’instantané soit prêt. Si sa création a échoué, créez-en un autre               |
| `a template references the snapshot`                                                                     | Supprimez d’abord le modèle                                                                   |
| `a template with this name already exists`                                                               | Utilisez un autre nom                                                                         |
| `no device that holds the snapshot has a live agent channel`                                             | L’appareil qui contient l’instantané est hors ligne                                           |
| `invalid resources.disk_gib: must be at least the snapshot's disk size`                                  | Demandez un disque plus grand                                                                 |

## Accès {#access}

| Message                                                    | Cause et solution                                                                                                                               |
| ---------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'delino login' or set OWNSAND_API_KEY` | Définissez [`OWNSAND_API_KEY`](/fr/guide/ownsand/cli#sign-in)                                                                                   |
| `this command needs an organization`                       | Définissez `OWNSAND_ORG` ou utilisez `--org`                                                                                                    |
| `invalid organization_id: must be a canonical UUID v7`     | Copiez l’ID de l’organisation depuis les **Paramètres**. Le nom de l’organisation ne fonctionne pas                                             |
| `unauthenticated: invalid API key`                         | La clé est incorrecte ou a été révoquée. OwnSand révoque une clé personnelle lorsque son titulaire quitte l’organisation                        |
| `not_found: organization not found`                        | La clé appartient à une autre organisation que celle indiquée par `OWNSAND_ORG`, ou le titulaire d’une clé personnelle n’a plus accès à OwnSand |
| `permission_denied: API keys cannot perform this action`   | La commande nécessite un utilisateur connecté. Utilisez la console                                                                              |
| `rate limit exceeded`                                      | Trop de requêtes non valides, ou requêtes trop rapprochées. Patientez et vérifiez la clé                                                        |

## Facturation {#billing}

| Message                    | Cause                                                                                                                                                        | Effet                                                                                                                                                                                                                                 |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `billing account required` | Aucun compte de facturation n’est associé                                                                                                                    | Vous ne pouvez pas créer de bacs à sable ni reprendre leur exécution, créer des pools préchauffés ou augmenter leur nombre cible, créer des instantanés, des modèles ou des jetons, exporter des instantanés ou ajouter des appareils |
| `billing blocked`          | L’abonnement n’est pas actif ou le solde est inférieur ou égal à 0                                                                                           | Même effet                                                                                                                                                                                                                            |
| `billing suspended`        | L’une de ces situations a persisté pendant 3 jours, ou un compte de facturation a été de nouveau dissocié moins de 30 jours après la dissociation précédente | OwnSand met également en pause les bacs à sable en cours d’exécution et refuse les commandes et les opérations sur les fichiers                                                                                                       |

Dans [Delino Accounts](https://accounts.delino.io), associez l’organisation ou renouvelez votre abonnement et rechargez votre crédit. OwnSand prend en compte la modification au bout d’une minute environ. Il reprend alors l’exécution des bacs à sable qu’il a mis en pause, à condition qu’ils n’aient pas atteint leur durée de vie maximale (TTL). Les lectures et les suppressions restent toujours possibles. Ne renvoyez pas une requête refusée tant que le problème de facturation n’est pas résolu.

`delino ownsand billing status` affiche l’état actuel.

## Obtenir de l’aide

Si vous ne parvenez pas à résoudre le problème, ouvrez un ticket dans [le dépôt GitHub](https://github.com/delinoio/mono/issues). Indiquez les versions de l’agent et du système d’exploitation, le message et l’ID du bac à sable ou de l’appareil. N’incluez pas de clés API ni de jetons d’inscription.
