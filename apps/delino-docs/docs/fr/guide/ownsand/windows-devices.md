# Appareils Windows

Un appareil Windows exécute des bacs à sable Linux et Windows avec Hyper-V.

## Configuration requise

| Élément       | Configuration requise                                                                                                                   |
| ------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| Windows       | Windows Server ou Windows 11 Professionnel, Entreprise ou Éducation. Windows 11 Famille ne dispose pas d’Hyper-V                        |
| Processeur    | x64 ou Arm64 (`amd64` ou `arm64`). Les bacs à sable Windows et la création d’images Windows nécessitent x64                             |
| Hyper-V       | Activé                                                                                                                                  |
| Autorisations | Une invite de commandes avec élévation de privilèges pour toutes les commandes de l’agent. Le service s’exécute sous le compte `SYSTEM` |
| Réseau        | Connexions sortantes vers les hôtes du [tableau des règles de pare-feu](/fr/guide/ownsand/networking#firewall)                          |

Pour activer Hyper-V, ouvrez PowerShell en tant qu’administrateur, exécutez la commande correspondant à votre édition et redémarrez l’ordinateur.

Sous Windows 11 :

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

Sous Windows Server :

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## Installer l’agent

Effectuez toutes les étapes dans PowerShell en tant qu’administrateur.

1. Suivez [l’étape 1](/fr/guide/ownsand/quickstart#create-an-organization) et [l’étape 2](/fr/guide/ownsand/quickstart#link-billing) du guide de démarrage rapide pour sélectionner votre organisation et associer un compte de facturation.
2. Téléchargez `ownsand-agent-windows-amd64.exe` (ou `ownsand-agent-windows-arm64.exe` sous Windows sur Arm) et `SHA256SUMS` depuis la page de la dernière [version de l’agent pour appareils](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Comparez la valeur de hachage avec l’entrée correspondante dans `SHA256SUMS`. Sous Windows sur Arm, remplacez `ownsand-agent-windows-amd64.exe` par `ownsand-agent-windows-arm64.exe` dans cette étape et la suivante :

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. Renommez le fichier et déplacez-le dans un dossier que seuls les administrateurs peuvent modifier. Les étapes suivantes utilisent `ownsand-agent.exe` dans le dossier actif.

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. Exécutez cette commande et laissez le terminal ouvert. Ouvrez le lien sur votre téléphone ou votre ordinateur dans les 10 minutes. Connectez-vous, sélectionnez l’organisation, vérifiez le nom de l’appareil et saisissez le code affiché dans le terminal pour approuver l’inscription :

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. Installez au moins une des images de base décrites dans les sections suivantes.
7. Installez et démarrez le service :

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. Vérifiez l’état de l’appareil avec `.\ownsand-agent.exe status`. La connexion doit afficher `connected` et la vérification `hyper-v` doit afficher `passed`.
9. Dans la console, ouvrez **Appareils**, sélectionnez l’appareil et définissez ses limites.

La commande `service install` installe le lanceur de récupération (`ownsand-service.exe`) et une copie versionnée de l’agent dans `C:\Program Files\OwnSand Agent`. Le service démarre le lanceur, et les mises à jour remplacent la charge utile de l’agent.

## Ajouter l’image de base Linux

Pour utiliser [l’image fournie par Delino](/fr/guide/ownsand/base-images#download-the-linux-image), exécutez `.\ownsand-agent.exe image install`, puis passez à [l’image de base Windows](#windows-base-image) si vous en avez besoin.

Vous pouvez également créer une image de petite taille à l’aide d’un script shell. Exécutez-le sous Linux, sur un Mac ou dans WSL avec Docker, en utilisant l’architecture `amd64` (ou `arm64` sous Windows sur Arm) :

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

Copiez ensuite `vmlinux` et `rootfs.ext4` sur l’appareil. Dans PowerShell ouvert en tant qu’administrateur, accédez au dossier contenant les deux fichiers et exécutez les commandes suivantes :

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

Inscrivez l’appareil avant de créer ce dossier, car l’inscription crée le répertoire d’état avec les droits d’accès appropriés.

Pour utiliser une distribution Linux complète, créez une [image Linux de plus grande taille](/fr/guide/ownsand/larger-linux-image).

## Ajouter l’image de base Windows {#windows-base-image}

L’agent crée l’image à partir d’une image ISO d’installation de Windows pour x64. Vous devez fournir l’image ISO. Il incombe à votre organisation de respecter les conditions de licence de Windows. Delino ne fournit ni image ISO ni clé de produit.

1. Sur un ordinateur équipé de Git et de Go 1.26.1 ou version ultérieure, compilez l’utilitaire invité à partir du code source de votre version de l’agent. Dans un interpréteur de commandes `bash` :

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. Copiez `ownsand-guest.exe` dans le dossier de l’agent.
3. Créez l’image :

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

Une fois l’opération terminée, la commande affiche `Built the Windows base image`. L’agent en cours d’exécution signale la nouvelle image à OwnSand. Vous n’avez pas besoin de le redémarrer.

| Option           | Valeur par défaut                                                | Signification                                                                     |
| ---------------- | ---------------------------------------------------------------- | --------------------------------------------------------------------------------- |
| `--os`           | `windows` sur un appareil Windows                                | Système d’exploitation invité                                                     |
| `--iso`          | Aucune, obligatoire                                              | Image ISO d’installation                                                          |
| `--edition`      | `1`                                                              | Index ou nom de l’édition de Windows dans l’image ISO                             |
| `--guest-binary` | `ownsand-guest.exe` dans le dossier de l’agent, puis dans `PATH` | Utilitaire invité pour Windows x64                                                |
| `--disk-gib`     | `32`, au moins `16`                                              | Taille du disque de l’image                                                       |
| `--cpus`         | `2`                                                              | Processeurs virtuels de la machine virtuelle utilisée pour la création de l’image |
| `--memory-mib`   | `4096`                                                           | Mémoire de la machine virtuelle utilisée pour la création de l’image              |

Une même image ISO peut contenir plusieurs éditions, par exemple une avec un environnement de bureau et une autre sans. Pour afficher la liste des index, montez l’image ISO et exécutez cette commande en indiquant la lettre du lecteur correspondant :

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Un bac à sable Windows exécute les commandes sous le compte `LocalSystem`. Un bac à sable créé à partir d’une image d’une édition cliente de Windows nécessite au moins 2 processeurs virtuels et 4096 Mio de mémoire.

**Avertissement :** les bacs à sable Windows n’ont pas accès au réseau dans cette version. Dans la console, le formulaire **Créer un bac à sable** sélectionne **Aucun accès réseau** pour l’image de base Windows et les instantanés Windows. Pour un modèle issu d’un bac à sable Windows, sélectionnez vous-même **Aucun accès réseau**. Dans l’interface en ligne de commande, utilisez `--network none`. OwnSand refuse les bacs à sable Windows avec accès réseau sortant.

## Service {#service}

| Tâche                       | Commande                                                     |
| --------------------------- | ------------------------------------------------------------ |
| Démarrer                    | `sc.exe start ownsand-agent`                                 |
| Arrêter                     | `sc.exe stop ownsand-agent`                                  |
| Consulter le journal        | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| Consulter l’état de l’agent | `.\ownsand-agent.exe status`                                 |

Le service démarre avec Windows et redémarre 5 secondes après une défaillance. S’il ne peut pas ouvrir son journal, il consigne une erreur dans le journal des événements Application de Windows avec `ownsand-agent` comme source.

**Avertissement :** par défaut, l’arrêt ou le redémarrage du service met fin à tous les bacs à sable de l’appareil, y compris les [bacs à sable en pause](/fr/guide/ownsand/sandboxes#pause). Avant toute intervention planifiée, [videz l’appareil](/fr/guide/ownsand/manage-devices#drain).

## Limites

- La taille du disque d’un bac à sable Linux ne peut pas dépasser 2040 Gio.
- Hyper-V exige une taille de mémoire correspondant à un nombre pair de Mio. Si vous demandez un nombre impair de Mio, OwnSand comptabilise 1 Mio supplémentaire dans le calcul de la limite de l’appareil.
- Les instantanés des bacs à sable sur les appareils Windows contiennent uniquement le disque, pas la mémoire.

## Étapes suivantes

- [Gérer les appareils](/fr/guide/ownsand/manage-devices) : limites, mises à jour et suppression.
- [Instantanés et modèles](/fr/guide/ownsand/snapshots-and-templates) : conserver un disque préparé.
