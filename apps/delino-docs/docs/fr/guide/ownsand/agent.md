# Agent de l’appareil

Cette page répertorie les commandes, les paramètres, les fichiers et les codes de sortie de `ownsand-agent`. Exécutez les commandes en tant que root sous Linux et macOS, et dans une invite de commandes avec des droits d’administrateur sous Windows.

## Commandes

| Commande                        | Fonction                                                                                                                     |
| ------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `ownsand-agent enroll`          | Ajouter l’appareil avec une approbation dans le navigateur ou un jeton à usage unique                                        |
| `ownsand-agent run`             | Exécuter l’agent. Le service utilise cette commande                                                                          |
| `ownsand-agent status`          | Afficher l’état de l’inscription, de la connexion, des vérifications, des bacs à sable, des instantanés et de la mise à jour |
| `ownsand-agent impact`          | Répertorier au format JSON les bacs à sable et les données locales concernés par une suppression                             |
| `ownsand-agent image install`   | Télécharger l’image Linux signée ou conserver celle déjà présente si elle est complète                                       |
| `ownsand-agent image build`     | Créer l’image de base macOS ou Windows                                                                                       |
| `ownsand-agent reset --yes`     | Supprimer toutes les données locales et la clé de l’appareil                                                                 |
| `ownsand-agent service print`   | Afficher la définition du service sans rien modifier                                                                         |
| `ownsand-agent service install` | Installer la définition du service                                                                                           |
| `ownsand-agent version`         | Afficher la version                                                                                                          |

Toutes les commandes acceptent `--state-dir <directory>` et `--no-color`. La variable `NO_COLOR` désactive également les couleurs.

### enroll

Exécutez `ownsand-agent enroll` dans un terminal. Sans option de jeton, une session dans un terminal lance l’approbation dans le navigateur, tandis qu’une entrée redirigée lit une ligne comme jeton d’inscription. Ouvrez le lien sur un appareil de confiance, connectez-vous et choisissez l’organisation. Vérifiez le nom de l’appareil et la plateforme. Saisissez le code affiché dans le terminal et approuvez la demande dans les 10 minutes. N’approuvez que les demandes que vous avez vous-même lancées. Seuls le propriétaire et les [administrateurs](/fr/guide/ownsand/organizations#roles) d’OwnSand peuvent approuver un appareil. Si le lien expire, relancez la commande.

Pour une connexion SSH sans terminal, utilisez `--browser` pour afficher le lien. Pour automatiser l’inscription, créez un jeton à usage unique dans **Jetons d’inscription** et transmettez-le à la commande via un tube, ou utilisez `--token-file`. Pour coller un jeton dans un terminal, utilisez `--token-stdin`.

| Option          | Valeur par défaut                     | Signification                                               |
| --------------- | ------------------------------------- | ----------------------------------------------------------- |
| `--browser`     | désactivé                             | Forcer l’approbation dans le navigateur et afficher le lien |
| `--token-stdin` | désactivé                             | Lire le jeton d’inscription depuis l’entrée standard        |
| `--token-file`  | aucun                                 | Fichier contenant le jeton                                  |
| `--name`        | Nom d’hôte de la machine              | Nom de l’appareil dans OwnSand                              |
| `--api-url`     | `https://ownsand-relay.api.delino.io` | Adresse du plan de contrôle                                 |

Vous ne pouvez pas passer le jeton en argument, car les autres utilisateurs locaux peuvent lire les arguments d’un processus. En cas de panne réseau pendant l’inscription, relancez la commande avec le même jeton. Un jeton permet d’ajouter un seul appareil.

Vous ne pouvez pas modifier le nom d’un appareil après son inscription.

### image build

Les options sont répertoriées dans les pages [Appareils macOS](/fr/guide/ownsand/macos-devices#macos-base-image) et [Appareils Windows](/fr/guide/ownsand/windows-devices#windows-base-image).

### status

La commande `status` lit les fichiers locaux. Elle fonctionne donc même lorsque le service est à l’arrêt. La ligne `Connection` indique quand les données correspondantes ont été enregistrées. Voici un exemple de sortie sur un appareil Linux :

```text
Enrollment: enrolled (device <device-id>, organization <organization-id>)
Control plane: https://ownsand-relay.api.delino.io
Connection: connected (as of 2026-01-15 09:30:12)
Agent: 0.4.0, runtime firecracker
Update: up to date
Capabilities: guest OSes linux; base images linux (reported 2026-01-15 09:30:10)
  kvm-access: passed (/dev/kvm is readable and writable)
  firecracker-binary: passed (Firecracker v1.17.0)
  firecracker-jail: passed (Linux capabilities for per-VM chroot, namespaces and identity are present)
  linux-base-image: passed (kernel and root file system are present)
  outbound-network: passed (CAP_NET_ADMIN, ip and nft for tap devices and nftables)
Sandboxes: 2 records
Snapshots: 1
```

La page [Dépannage](/fr/guide/ownsand/troubleshooting#device-checks) explique chaque vérification.

## Variables d’environnement {#environment-variables}

Définissez les variables lorsque vous exécutez `service install`. La commande copie dans la définition du service toutes les variables auxquelles une valeur est attribuée. Si vous modifiez une variable par la suite, exécutez de nouveau `service install`, puis redémarrez le service. Sous Windows, la présence d’un service déjà installé empêche une deuxième exécution de `service install`. Vous devez donc d’abord supprimer le service.

| Variable                             | Valeur par défaut                                                            | Signification                                                                                                                         |
| ------------------------------------ | ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| `OWNSAND_AGENT_STATE_DIR`            | Voir [Fichiers](#files)                                                      | Répertoire contenant toutes les données de l’agent                                                                                    |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                       | `debug`, `info`, `warn` ou `error`                                                                                                    |
| `OWNSAND_AGENT_MEMORY_STATE_PAUSE`   | `false`                                                                      | Tenter d’[enregistrer le contenu de la mémoire sur disque lors de la mise en pause](/fr/guide/ownsand/sandboxes#pause) (expérimental) |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `firecracker` dans le `PATH`                                                 | Exécutable Firecracker (Linux)                                                                                                        |
| `OWNSAND_AGENT_LINUX_KERNEL`         | `images/linux/vmlinux` dans le répertoire d’état                             | Noyau de l’image Linux                                                                                                                |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | `images/linux/rootfs.ext4` dans le répertoire d’état                         | Système de fichiers racine de l’image Linux                                                                                           |
| `OWNSAND_AGENT_API_URL`              | Adresse utilisée lors de l’inscription                                       | Adresse du plan de contrôle                                                                                                           |
| `OWNSAND_AGENT_RUNTIME`              | `firecracker` sous Linux, `virtualization` sous macOS, `hyperv` sous Windows | Programme qui exécute les machines virtuelles                                                                                         |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`                     | Liste des versions pour les mises à jour                                                                                              |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | Aucune                                                                       | Clés publiques supplémentaires pour les mises à jour, séparées par des virgules                                                       |

Vous n’avez pas besoin de modifier les quatre dernières variables. La valeur `process` de `OWNSAND_AGENT_RUNTIME` est réservée aux tests d’OwnSand lui-même. Seules les versions de développement de l’agent l’acceptent, car elle exécute les commandes directement sur l’hôte, sans isolation. Un agent publié ne démarre pas avec cette valeur.

## Fichiers {#files}

| Contenu            | Linux                                       | macOS                                                  | Windows                                               |
| ------------------ | ------------------------------------------- | ------------------------------------------------------ | ----------------------------------------------------- |
| Données de l’agent | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent`                        |
| Journal de l’agent | Journal systemd                             | `/Library/Logs/ownsand-agent.log`                      | `agent.log` dans le répertoire des données de l’agent |
| Service            | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | Service `ownsand-agent`                               |

Les données de l’agent comprennent la clé de l’appareil, les disques des bacs à sable, les instantanés et les images de base. Seul root ou, sous Windows, seuls `SYSTEM` et les administrateurs peuvent les lire. Ne sauvegardez pas `identity.json` pour le restaurer sur une autre machine, car deux machines ne peuvent pas partager la même identité d’appareil.

Le journal est au format JSON. Il ne contient ni commandes, ni sorties de commandes, ni contenus de fichiers, ni identifiants.

## Codes de sortie

| Code | Signification                                                           |
| ---- | ----------------------------------------------------------------------- |
| `0`  | Réussite                                                                |
| `1`  | Erreur                                                                  |
| `2`  | Commande, option ou paramètre non valide                                |
| `3`  | L’appareil n’est pas inscrit. Le service ne redémarre pas après ce code |
