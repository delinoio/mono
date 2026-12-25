# Téléchargements

Les outils en ligne de commande et l’agent d’appareil OwnSand sont disponibles sous forme de fichiers exécutables uniques sur GitHub Releases. Cette page vous explique comment les choisir, les vérifier, les installer, les mettre à jour et les désinstaller.

## Choisir un fichier

Cette page ne couvre pas la commande `byoa`. Le [guide BYOA](/fr/guide/byoa/command-line) décrit son installation.

Chaque outil dispose de ses propres versions. Le nom d’une version se compose du nom de l’outil, du caractère `@` et du numéro de version, par exemple `ownsand-cli@<version>`. Sur GitHub, l’étiquette **Latest** indique uniquement la version la plus récente, tous outils confondus. Sélectionnez donc la version de l’outil dont vous avez besoin.

| Outil                    | Versions                                                                                   | Licence                                    |
| ------------------------ | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| CLI OwnSand              | [ownsand-cli](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)       | Licence Apache 2.0                         |
| Agent d’appareil OwnSand | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| CLI SandRun              | [sandrun-cli](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)       | Licence Apache 2.0                         |
| Delino Gateway           | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Licence Apache 2.0                         |

Utilisez `amd64` pour les processeurs Intel et AMD. Utilisez `arm64` pour les puces Apple et les autres processeurs ARM 64 bits.

| Système          | CLI OwnSand                 | CLI SandRun                 | Agent d’appareil OwnSand          |
| ---------------- | --------------------------- | --------------------------- | --------------------------------- |
| Linux, `amd64`   | `ownsand-linux-amd64`       | `sandrun-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `ownsand-linux-arm64`       | `sandrun-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `ownsand-darwin-amd64`      | `sandrun-darwin-amd64`      | Non disponible                    |
| macOS, `arm64`   | `ownsand-darwin-arm64`      | `sandrun-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `ownsand-windows-amd64.exe` | `sandrun-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `ownsand-windows-arm64.exe` | `sandrun-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway est disponible uniquement sous Linux :

- **Archive :** `delino-gateway-v<version>-linux-amd64.tar.gz` ou `delino-gateway-v<version>-linux-arm64.tar.gz`. L’archive contient l’exécutable `delino-gateway` et les fichiers de licence.
- **Image de conteneur :** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. Docker sélectionne l’architecture.

Chaque version contient également les fichiers de licence et `SHA256SUMS`, la liste des sommes de contrôle. Ces outils ne sont disponibles ni via Homebrew ou WinGet, ni dans un dépôt de paquets Linux.

## Télécharger le fichier et les sommes de contrôle

Téléchargez le fichier correspondant à votre système et `SHA256SUMS` à partir de la même version et enregistrez-les dans le même répertoire. Vous pouvez utiliser le navigateur ou une commande. Cet exemple télécharge la CLI OwnSand pour un Mac équipé d’une puce Apple. Remplacez `<version>` par le numéro de version indiqué sur la page de la version :

```sh
release="https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
curl -fLO "$release/ownsand-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

Dans PowerShell sous Windows :

```powershell
$release = "https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
Invoke-WebRequest "$release/ownsand-windows-amd64.exe" -OutFile ownsand-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## Vérifier le téléchargement {#check}

La somme de contrôle permet de vérifier que le fichier est complet et qu’il correspond bien à celui indiqué dans la version publiée.

Sous Linux :

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

Sous macOS :

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

La commande doit afficher le nom de votre fichier suivi de `OK`, par exemple `ownsand-darwin-arm64: OK`. Si elle affiche `FAILED`, supprimez le fichier et téléchargez-le à nouveau.

Sous Windows, indiquez le nom de votre fichier sur la première ligne :

```powershell
$file = "ownsand-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

La dernière commande doit afficher `True`.

## Installer sous Linux et macOS

Installez le fichier sous un nom court dans un répertoire qui figure dans votre variable `PATH`. Le nom du fichier téléchargé n’a plus d’importance après cette étape.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 ownsand-darwin-arm64 /usr/local/bin/ownsand
```

Utilisez la même commande pour les autres fichiers :

| Fichier téléchargé       | Chemin d’installation          |
| ------------------------ | ------------------------------ |
| `ownsand-<system>`       | `/usr/local/bin/ownsand`       |
| `sandrun-<system>`       | `/usr/local/bin/sandrun`       |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Pour Delino Gateway, extrayez d’abord l’archive :

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

Pour vérifier l’installation, ouvrez un nouveau terminal et exécutez l’une des commandes suivantes :

```sh
ownsand help
sandrun version
ownsand-agent version
```

`ownsand help` affiche la liste des commandes. La CLI OwnSand ne dispose d’aucune commande permettant d’afficher sa version.

### macOS et Gatekeeper {#gatekeeper}

Les fichiers pour macOS sont signés avec un identifiant Apple Developer ID et notariés par Apple. Lorsqu’un navigateur télécharge un fichier, macOS le marque comme téléchargé et Gatekeeper le vérifie lors de sa première exécution. Les fichiers passent cette vérification. Vous n’avez donc pas besoin de supprimer cette marque ni de modifier un paramètre de sécurité. La première exécution peut nécessiter une connexion Internet, car macOS demande à Apple le certificat de notarisation.

Si macOS indique qu’il ne peut pas vérifier le fichier, ne sélectionnez pas **Ouvrir quand même**. Comparez à nouveau la somme de contrôle et assurez-vous que le fichier provient de la page de la version.

Si le terminal affiche `permission denied`, le fichier n’est pas exécutable. Utilisez la commande `install` ci-dessus ou exécutez `chmod +x` sur le fichier.

## Installer sous Windows

Ces commandes installent la CLI OwnSand pour votre compte utilisateur et ajoutent son répertoire à votre variable `Path` :

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force ownsand-windows-amd64.exe "$dir\ownsand.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Ouvrez un nouveau terminal et exécutez `ownsand help`. Pour la CLI SandRun, déplacez le fichier vers `$dir\sandrun.exe`. N’ajoutez pas une nouvelle fois le répertoire à la variable `Path`.

Les fichiers pour Windows ne comportent pas de signature de code. Windows peut donc afficher un avertissement lorsque vous ouvrez un fichier téléchargé par un navigateur. Vérifiez d’abord la somme de contrôle. Pour supprimer la marque de téléchargement, exécutez `Unblock-File` sur le fichier.

L’agent d’appareil s’exécute en tant que service Windows. Le [guide OwnSand](/fr/guide/ownsand) décrit son installation.

## Accorder l’accès aux outils {#access}

Les outils en ligne de commande utilisent une clé API :

- **CLI OwnSand :** créez une clé d’organisation dans la section **Clés API** de la [console OwnSand](https://ownsand.delino.io) et affectez-la à la variable `OWNSAND_API_KEY`.
- **CLI SandRun :** créez une clé personnelle dans la section **Clés API** de la [console SandRun](https://sandrun.delino.io) et affectez-la à la variable `SANDRUN_API_KEY`. Cette clé fonctionne uniquement pour les sessions de développement et le serveur MCP.

Dans Bash, cette commande permet de saisir la clé sans l’afficher :

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

Les outils proposent également les commandes `ownsand login` et `sandrun login`. Elles ne fonctionnent pas encore avec les fichiers publiés : leur exécution s’interrompt avec un message d’erreur qui commence par `logto: the tenant endpoint and the application ID are required`. Utilisez une clé API ou effectuez l’opération dans la console.

## Mettre à jour {#update}

Les outils en ligne de commande ne se mettent pas à jour automatiquement et ne vous avertissent pas de la disponibilité d’une nouvelle version. Pour mettre à jour un outil, téléchargez le nouveau fichier, vérifiez-le et installez-le à la place de l’ancien.

Pour mettre à jour l’agent d’appareil sous Linux, installez le nouveau fichier et redémarrez le service :

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Avertissement :** le redémarrage de l’agent met fin à tous les bacs à sable en cours d’exécution sur l’appareil. Attendez qu’aucun bac à sable ne soit en cours d’exécution sur l’appareil. La **Politique de version de l’agent**, dans les paramètres de l’organisation OwnSand, détermine la version que les appareils de l’organisation installent. Le [guide OwnSand](/fr/guide/ownsand) décrit l’agent.

Avant de mettre à jour Delino Gateway, consultez le [guide Delino Gateway](/fr/guide/gateway).

## Désinstaller {#uninstall}

1. Supprimez le fichier exécutable. Sous Linux et macOS :

   ```sh
   sudo rm /usr/local/bin/ownsand
   sudo rm /usr/local/bin/sandrun
   ```

   Sous Windows, supprimez `ownsand.exe` ou `sandrun.exe` du répertoire `%LOCALAPPDATA%\Programs\Delino`.

2. Supprimez le répertoire de configuration de l’outil, s’il existe :

   | Système | CLI OwnSand                             | CLI SandRun                             |
   | ------- | --------------------------------------- | --------------------------------------- |
   | Linux   | `~/.config/ownsand`                     | `~/.config/sandrun`                     |
   | macOS   | `~/Library/Application Support/ownsand` | `~/Library/Application Support/sandrun` |
   | Windows | `%AppData%\ownsand`                     | `%AppData%\sandrun`                     |

3. Dans la console, ouvrez la section **Clés API** et révoquez la clé utilisée par l’outil.

Avant de désinstaller l’agent d’appareil, supprimez l’appareil dans la console OwnSand. Le [guide OwnSand](/fr/guide/ownsand) décrit les appareils.

## Étapes suivantes

- [Configurer OwnSand](/fr/guide/ownsand).
- [Configurer SandRun](/fr/guide/sandrun).
- [Démarrer Delino Gateway](/fr/guide/gateway).
