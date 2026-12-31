# Démarrage rapide

Ce guide vous explique comment ajouter un appareil Linux, y créer un bac à sable et y exécuter une commande. Pour un autre système d’exploitation, suivez les étapes 1 et 2 de ce guide, puis consultez la page consacrée aux [appareils macOS](/fr/guide/ownsand/macos-devices) ou aux [appareils Windows](/fr/guide/ownsand/windows-devices).

## Avant de commencer

Vous avez besoin des éléments suivants :

- Une machine Linux équipée d’un processeur `amd64` ou `arm64`, de `systemd`, d’un accès root et de la virtualisation matérielle. Une machine virtuelle dans le cloud ne convient que si elle prend en charge la virtualisation imbriquée.
- Git, Docker et Go 1.26.1 ou version ultérieure pour créer l’image de base. Vous pouvez créer l’image sur un autre ordinateur et la copier. Vous n’avez pas besoin de ces outils si vous [téléchargez l’image](/fr/guide/ownsand/base-images#download-the-linux-image) fournie par Delino.
- Un compte Delino. Vous pouvez le créer lors de votre connexion.

Vérifiez que la machine a accès à KVM :

```sh
test -r /dev/kvm && test -w /dev/kvm && echo "KVM is available"
```

Exécutez cette vérification en tant que root. Si rien ne s’affiche, activez la virtualisation dans le micrologiciel de la machine ou dans les paramètres de son hyperviseur.

## 1. Sélection de votre organisation {#create-an-organization}

1. Connectez-vous à [Delino Console](https://console.delino.io). Votre organisation personnelle est créée automatiquement.
2. Pour travailler en équipe, sélectionnez **Créer une organisation** et saisissez un nom et une URL. Vous devenez propriétaire.
3. Dans votre organisation, ouvrez **OwnSand**.
4. Ouvrez **Paramètres** et copiez l’**ID de l’organisation**. Vous en aurez besoin plus tard.

## 2. Associer un compte de facturation {#link-billing}

Toute nouvelle organisation est bloquée tant qu’aucun compte de facturation ne lui est associé. Tant qu’elle est bloquée, vous ne pouvez ni ajouter d’appareils ni créer de bacs à sable.

1. Préparez un [compte de facturation](/fr/guide/accounts-billing) disposant d’un abonnement actif et de crédit.
2. Dans Delino Accounts, ouvrez **Organisations** dans le compte de facturation. Saisissez le slug de l’organisation et sélectionnez **Associer les services**.

Le message de blocage en haut de la console disparaît.

## 3. Installer l’agent de l’appareil {#install-the-agent}

Effectuez ces étapes sur la machine Linux. Dans la console, **Ajouter un appareil** sur la page **Appareils** affiche également le lien de téléchargement et les commandes qui installent et inscrivent l’agent.

1. Installez `ip` et `nft`. La plupart des distributions les fournissent dans les paquets `iproute2` (ou `iproute`) et `nftables`.
2. Installez [Firecracker](https://github.com/firecracker-microvm/firecracker/releases/tag/v1.17.0) `v1.17.0`. Pour une machine `arm64`, remplacez `x86_64` par `aarch64`.

   ```sh
   curl -fLO https://github.com/firecracker-microvm/firecracker/releases/download/v1.17.0/firecracker-v1.17.0-x86_64.tgz
   tar -xzf firecracker-v1.17.0-x86_64.tgz
   sudo install -m 0755 release-v1.17.0-x86_64/firecracker-v1.17.0-x86_64 /usr/local/bin/firecracker
   ```

3. Téléchargez `ownsand-agent-linux-amd64` ou `ownsand-agent-linux-arm64`, ainsi que `SHA256SUMS`, depuis la page de la dernière [version de l’agent de l’appareil](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
4. Vérifiez le fichier, puis installez-le :

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

   La première commande affiche `ownsand-agent-linux-amd64: OK`.

## 4. Créer l’image de base {#build-the-base-image}

Delino fournit également une image Linux signée contenant Debian, `apt-get`, Git et `curl`. Pour l’utiliser, ignorez cette étape. À l’étape 5, exécutez `sudo ownsand-agent image install` à la place des deux commandes qui créent le répertoire des images et copient les fichiers.

La création de l’image nécessite le téléchargement et la compilation d’un noyau Linux, ce qui peut prendre beaucoup de temps sur une machine peu puissante.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

Pour un appareil `arm64`, utilisez `arm64` comme premier argument. La dernière ligne de la sortie commence par `wrote` et indique les noms des fichiers `vmlinux`, `vmlinux.config` et `rootfs.ext4`.

Cette petite image contient un interpréteur de commandes et les commandes de base de BusyBox, mais aucun gestionnaire de paquets. Elle suffit pour ce guide. Pour un usage réel, créez une [image Linux plus volumineuse](/fr/guide/ownsand/larger-linux-image).

## 5. Inscrire l’appareil {#enroll-the-device}

1. Ouvrez un terminal sur l’appareil. Vous pouvez utiliser SSH.
2. Lancez l’inscription et laissez le terminal ouvert :

   ```sh
   sudo ownsand-agent enroll
   ```

3. Ouvrez le lien sur votre téléphone ou votre ordinateur dans les 10 minutes. Connectez-vous, sélectionnez l’organisation et vérifiez le nom de l’appareil. Saisissez le code affiché dans le terminal et approuvez l’appareil. N’approuvez que les demandes dont vous êtes à l’origine. La commande affiche `Enrolled device <device-id> in organization <organization-id>`.
4. Installez l’image de base et le service :

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

5. Vérifiez l’état de l’appareil :

   ```sh
   sudo ownsand-agent status
   ```

   L’état de la connexion est `connected`, le champ `base images` affiche `linux` et chaque vérification indique `passed`. Si une vérification échoue, consultez la page [Dépannage](/fr/guide/ownsand/troubleshooting#device-checks).

## 6. Définir les limites de l’appareil {#set-the-limits}

Dans la liste des appareils, la mention **Limites requises** s’affiche pour tout nouvel appareil, qui ne peut pas encore exécuter de bacs à sable.

1. Dans la console, ouvrez **Appareils**, puis sélectionnez l’appareil.
2. Dans **Limites**, saisissez le nombre de vCPU, la quantité de mémoire en Mio et l’espace disque en Gio que l’ensemble des bacs à sable peuvent utiliser. Réservez une partie des ressources au système d’exploitation de l’appareil.
3. Sélectionnez **Enregistrer les limites**.

## 7. Exécuter une commande dans un bac à sable {#run-a-command}

Effectuez ces étapes sur votre propre ordinateur. Les commandes utilisent `bash`.

1. Téléchargez la [CLI Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true) pour votre système et placez-la dans un répertoire de votre `PATH` sous le nom `delino`. La page consacrée à l’[outil en ligne de commande](/fr/guide/ownsand/cli#install) détaille la procédure.
2. Dans la console, ouvrez **Clés API**, sélectionnez **Créer une clé API**, saisissez un nom, puis sélectionnez **Créer la clé**. Copiez la clé. La console ne l’affiche qu’une seule fois.
3. Indiquez la clé et l’identifiant de l’organisation à la CLI :

   ```bash
   read -rs -p 'API key: ' OWNSAND_API_KEY
   export OWNSAND_API_KEY
   export OWNSAND_ORG=<organization-id>
   ```

4. Créez un bac à sable. La mémoire est exprimée en Mio et l’espace disque en Gio.

   ```sh
   delino ownsand sandbox create --image linux --vcpu 1 --memory 512 --disk 2 --idle-ttl 30m --max-ttl 2h
   ```

   La commande attend que le bac à sable soit prêt. La sortie contient une ligne avec `sandbox_id` et la ligne `state: SANDBOX_STATE_RUNNING`.

5. Exécutez une commande :

   ```sh
   delino ownsand sandbox exec <sandbox-id> -- uname -a
   ```

6. Copiez un fichier dans le bac à sable, puis lisez son contenu :

   ```sh
   echo 'hello from my computer' | delino ownsand file write <sandbox-id> /root/hello.txt
   delino ownsand file read <sandbox-id> /root/hello.txt
   ```

7. Supprimez le bac à sable :

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

   L’état est `SANDBOX_STATE_DELETED`.

## Étapes suivantes

- [Images Linux plus volumineuses](/fr/guide/ownsand/larger-linux-image) : des bacs à sable avec un gestionnaire de paquets et vos outils.
- [Bacs à sable](/fr/guide/ownsand/sandboxes) : toutes les options de création et les limites de durée.
- [Organisations et accès](/fr/guide/ownsand/organizations) : invitez votre équipe.
