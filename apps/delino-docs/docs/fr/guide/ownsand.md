# OwnSand

OwnSand transforme les appareils de votre équipe en un cloud privé de sandboxes. Les personnes et les programmes créent, utilisent et suppriment des sandboxes isolées sur ces appareils.

## Fonctionnement d’OwnSand

- Un **appareil** est une machine qui exécute l’agent d’appareil OwnSand. Il appartient à une seule organisation.
- Une **sandbox** est une machine virtuelle sur un appareil. Elle reste sur cet appareil jusqu’à sa fin.
- Chaque sandbox a une limite d’inactivité et une durée de vie maximale de 7 jours au plus. OwnSand supprime la sandbox lorsqu’elle atteint l’une de ces limites.
- Un **snapshot** enregistre l’état d’une sandbox. Un **modèle** donne un nom à un snapshot, afin que vous puissiez créer des sandboxes à partir de celui-ci.

## Appareils compatibles

| Appareil | Sandboxes      | Prérequis                                                                                |
| -------- | -------------- | ---------------------------------------------------------------------------------------- |
| Linux    | Linux          | `amd64` ou `arm64` avec accès à `/dev/kvm`                                               |
| macOS    | Linux, macOS   | Puce Apple                                                                               |
| Windows  | Linux, Windows | Windows Server ou Windows 11 Professionnel, Entreprise ou Éducation, avec Hyper-V activé |

- Une sandbox a la même architecture de processeur que son appareil.
- Un Mac exécute au maximum deux sandboxes macOS en même temps.
- Les sandboxes Windows n’ont pas d’accès réseau dans cette version.

## Configurer une organisation

1. Connectez-vous à la [console OwnSand](https://ownsand.delino.io) et créez une organisation.
2. Préparez un [compte de facturation](/fr/guide/accounts-billing) avec un abonnement actif et du crédit.
3. Dans la console, ouvrez **Paramètres**, puis **Facturation et consommation**. Associez le compte de facturation. Seul le propriétaire de l’organisation peut l’associer.

## Ajouter un appareil Linux

1. Installez [Firecracker](https://github.com/firecracker-microvm/firecracker/releases) `v1.17.0` et vérifiez que `firecracker`, `ip` et `nft` se trouvent dans le `PATH` du système.
2. Téléchargez l’[agent d’appareil](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) pour votre architecture et installez-le :

   ```sh
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

3. Compilez l’image de base Linux. La compilation nécessite Git, Go et Docker. Pour un appareil `arm64`, utilisez `arm64` dans la commande de compilation.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
   ```

4. Dans la console, ouvrez **Jetons d’inscription** et sélectionnez **Créer un jeton**. Un jeton ajoute un seul appareil et expire dans les 24 heures.
5. Inscrivez l’appareil. Collez le jeton lorsque la commande attend une saisie, puis appuyez sur Entrée.

   ```sh
   sudo ownsand-agent enroll
   ```

6. Installez l’image de base et démarrez le service :

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

7. Dans la console, ouvrez **Appareils**, sélectionnez l’appareil et définissez ses limites. Un nouvel appareil n’exécute aucune sandbox tant qu’un administrateur n’a pas défini les limites.

Pour vérifier l’appareil, exécutez `sudo ownsand-agent status`.

L’image de base Linux de l’étape 3 ne contient qu’un shell et les commandes de base de BusyBox. Elle n’a ni Bash, ni gestionnaire de paquets, ni bibliothèques partagées. Pour exécuter d’autres logiciels, remplacez `rootfs.ext4` par une image ext4 d’une distribution Linux dans laquelle le programme auxiliaire `ownsand-guest` sert de `/sbin/init`. Delino ne fournit pas d’image de ce type.

Sous macOS et Windows, vous compilez aussi l’image de base macOS ou Windows sur l’appareil, avec `ownsand-agent image build`. Votre organisation est responsable du respect des conditions de licence de ces systèmes d’exploitation.

## Créer une sandbox

Vous pouvez créer une sandbox dans la console. Pour utiliser la [CLI OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true), créez d’abord une clé dans **Clés API** dans la console. Fournissez ensuite la clé à la CLI :

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
```

Créez une sandbox. La mémoire est exprimée en Mio (MiB) et le disque en Gio (GiB).

```sh
ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 8h
```

Utilisez l’ID de sandbox affiché dans la sortie pour copier un fichier, exécuter une commande et supprimer la sandbox :

```sh
ownsand file write <sandbox-id> /tmp/notes.txt --from notes.txt
ownsand sandbox exec <sandbox-id> -- cat /tmp/notes.txt
ownsand sandbox delete <sandbox-id>
```

Par défaut, une sandbox peut se connecter à Internet, mais pas à l’appareil ni à son réseau local. Pour supprimer tout accès réseau, ajoutez `--network none`.

## Étapes suivantes

- [Comptes et facturation](/fr/guide/accounts-billing) indique les tarifs d’OwnSand.
- [SandRun](/fr/guide/sandrun) exécute des tâches de CI et des agents de programmation sur les mêmes appareils.
