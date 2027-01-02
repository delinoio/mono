# Téléchargements

Les outils en ligne de commande et l’agent OwnSand pour appareils sont chacun distribués sous forme d’un fichier exécutable unique sur GitHub Releases. Cette page explique comment les choisir, les vérifier, les installer, les mettre à jour et les désinstaller.

## Choisir un fichier

Pour l’application de bureau, consultez la page [Installer DeliDev](/fr/guide/delidev/installation). Pour la commande `byoa`, consultez le [guide BYOA](/fr/guide/byoa/command-line). Vous pouvez utiliser [SandCrew](/fr/guide/sandcrew) et [SandFlow](/fr/guide/sandflow) dans le navigateur sans installer l’interface en ligne de commande.

Chaque outil a ses propres versions. Le nom d’une version se compose du nom de l’outil, du caractère `@` et du numéro de version, par exemple `delino-cli@<version>`. Sur GitHub, la mention **Latest** désigne uniquement la version la plus récente, tous outils confondus. Sélectionnez donc la version de l’outil dont vous avez besoin.

| Outil                        | Versions                                                                                   | Licence                                    |
| ---------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| Delino CLI                   | [delino-cli](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | Licence Apache 2.0                         |
| Agent OwnSand pour appareils | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| Delino Gateway               | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Licence Apache 2.0                         |

Delino CLI s’utilise avec la commande `delino`. Il regroupe les commandes d’OwnSand (`delino ownsand`), de SandCrew (`delino sandcrew`), de SandFlow (`delino sandflow`), de SandRun (`delino sandrun`) ainsi que le serveur MCP Delino (`delino mcp`). Il remplace les outils distincts `ownsand` et `sandrun`, qui ne recevront plus de nouvelles versions.

Choisissez `amd64` pour les processeurs Intel et AMD. Choisissez `arm64` pour les puces Apple et les autres processeurs ARM 64 bits.

| Système          | Delino CLI                 | Agent OwnSand pour appareils      |
| ---------------- | -------------------------- | --------------------------------- |
| Linux, `amd64`   | `delino-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `delino-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `delino-darwin-amd64`      | Non disponible                    |
| macOS, `arm64`   | `delino-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `delino-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `delino-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway est disponible uniquement sous Linux :

- **Archive :** `delino-gateway-v<version>-linux-amd64.tar.gz` ou `delino-gateway-v<version>-linux-arm64.tar.gz`. L’archive contient l’exécutable `delino-gateway` et les fichiers de licence.
- **Image de conteneur :** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. Docker sélectionne l’architecture.

Chaque version contient également les fichiers de licence et `SHA256SUMS`, la liste des sommes de contrôle. Ces outils ne sont disponibles ni via Homebrew ou WinGet, ni dans un dépôt de paquets Linux.

## Télécharger le fichier et les sommes de contrôle

Téléchargez le fichier correspondant à votre système et le fichier `SHA256SUMS` depuis la même version et enregistrez-les dans le même répertoire. Vous pouvez utiliser un navigateur ou une commande. Cet exemple télécharge Delino CLI pour un Mac équipé d’une puce Apple. Remplacez `<version>` par le numéro indiqué sur la page de la version :

```sh
release="https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
curl -fLO "$release/delino-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

Dans PowerShell sous Windows :

```powershell
$release = "https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
Invoke-WebRequest "$release/delino-windows-amd64.exe" -OutFile delino-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## Vérifier le téléchargement {#check}

La somme de contrôle permet de vérifier que le fichier est complet et correspond à celui indiqué sur la page de la version.

Sous Linux :

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

Sous macOS :

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

La commande doit afficher le nom de votre fichier suivi de `OK`, par exemple `delino-darwin-arm64: OK`. Si elle affiche `FAILED`, supprimez le fichier et téléchargez-le à nouveau.

Sous Windows, indiquez le nom de votre fichier à la première ligne :

```powershell
$file = "delino-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

La dernière commande doit afficher `True`.

## Installer sous Linux et macOS

Installez le fichier sous un nom court dans un répertoire figurant dans votre variable `PATH`. Après cette étape, le nom du fichier téléchargé n’a plus d’importance.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 delino-darwin-arm64 /usr/local/bin/delino
```

Utilisez la même commande pour les autres fichiers :

| Fichier téléchargé       | Chemin d’installation          |
| ------------------------ | ------------------------------ |
| `delino-<system>`        | `/usr/local/bin/delino`        |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Pour Delino Gateway, extrayez d’abord l’archive :

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

Pour vérifier l’installation, ouvrez un nouveau terminal et exécutez l’une des commandes suivantes :

```sh
delino version
ownsand-agent version
```

La commande `delino help` affiche la liste des commandes et des services.

### macOS et Gatekeeper {#gatekeeper}

Les fichiers pour macOS sont signés avec un identifiant de développeur Apple (Developer ID) et notariés par Apple. Lorsqu’un navigateur télécharge un fichier, macOS le marque comme provenant d’un téléchargement et Gatekeeper le vérifie lors de sa première exécution. Les fichiers passent cette vérification : vous n’avez donc pas besoin de supprimer cette marque ni de modifier un réglage de sécurité. La première exécution peut nécessiter une connexion Internet, car macOS demande à Apple le justificatif de notarisation.

Si macOS indique qu’il ne peut pas vérifier le fichier, ne sélectionnez pas **Ouvrir quand même**. Comparez à nouveau la somme de contrôle et assurez-vous que le fichier provient de la page de la version.

Si le terminal affiche `permission denied`, le fichier n’est pas exécutable. Utilisez la commande `install` ci-dessus ou exécutez `chmod +x` sur le fichier.

## Installer sous Windows

Ces commandes installent Delino CLI pour votre compte utilisateur et ajoutent son répertoire à votre variable `Path` :

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force delino-windows-amd64.exe "$dir\delino.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Ouvrez un nouveau terminal et exécutez `delino help`. Lorsque vous mettrez le fichier à jour, n’ajoutez pas à nouveau le répertoire à la variable `Path`.

Les fichiers pour Windows ne disposent pas de signature de code. Windows peut donc afficher un avertissement lorsque vous ouvrez un fichier téléchargé avec un navigateur. Vérifiez d’abord la somme de contrôle. Pour supprimer la marque de téléchargement, exécutez `Unblock-File` sur le fichier.

L’agent pour appareils s’exécute en tant que service Windows. Consultez le [guide OwnSand](/fr/guide/ownsand) pour l’installer.

## Accorder l’accès aux outils {#access}

Delino CLI utilise une clé API pour chaque service :

- **OwnSand :** dans la [console OwnSand](https://console.delino.io/products/ownsand), ouvrez **Clés API**. Créez une [clé personnelle ou d’organisation](/fr/guide/ownsand/organizations#api-keys) et attribuez sa valeur à la variable `OWNSAND_API_KEY`.
- **SandRun :** créez une clé personnelle dans la section **Clés API** de la [console SandRun](https://console.delino.io/products/sandrun) et attribuez sa valeur à la variable `SANDRUN_API_KEY`. Cette clé fonctionne uniquement pour les sessions de développement SandRun et les opérations MCP SandRun.
- **SandCrew et SandFlow :** Delino Console ne propose pas de page **Clés API** pour ces services. Créez des clés personnelles depuis la CLI après vous être connecté en tant qu’utilisateur Logto avec `delino login` (nécessite `DELINO_LOGTO_ENDPOINT` et `DELINO_LOGTO_APP_ID` pour un locataire et une application Logto enregistrés ; les clés API existantes ne peuvent pas gérer les clés). Sélectionnez une organisation avec `--org`, `SANDCREW_ORG` ou `SANDFLOW_ORG`, exécutez `delino sandcrew api-key create --name <name>` ou `delino sandflow api-key create --name <name>`, puis attribuez le secret renvoyé à `SANDCREW_API_KEY` ou `SANDFLOW_API_KEY`. Utilisez `api-key list` et `api-key revoke <api-key-id>` dans le même groupe de commandes pour gérer les clés. Comme `SANDCREW_API_KEY` et `SANDFLOW_API_KEY` prévalent sur la connexion Logto enregistrée, désactivez temporairement `SANDCREW_API_KEY` ou `SANDFLOW_API_KEY` avant d’exécuter des commandes `api-key`. Sans application CLI Logto enregistrée, utilisez SandCrew et SandFlow dans [Delino Console](https://console.delino.io).

Dans Bash, cette commande permet de saisir la clé sans l’afficher :

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

L’interface en ligne de commande propose également la commande `delino login`, qui vous permet de vous connecter à tous les services à la fois. Les binaires publiés sont fournis sans paramètres Logto intégrés ; `delino login` s’interrompt donc avec `logto: the tenant endpoint and the application ID are required`, sauf si `DELINO_LOGTO_ENDPOINT` et `DELINO_LOGTO_APP_ID` sont définis pour un locataire et une application enregistrés. Sinon, utilisez une clé API ou effectuez l’opération dans la console.

## Mettre à jour {#update}

Les outils en ligne de commande ne se mettent pas à jour automatiquement et ne vous avertissent pas de la disponibilité de nouvelles versions. Pour mettre à jour un outil, téléchargez le nouveau fichier, vérifiez-le et installez-le à la place de l’ancien.

Pour mettre à jour l’agent pour appareils sous Linux, installez le nouveau fichier et redémarrez le service :

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Avertissement :** le redémarrage de l’agent met fin à l’exécution de tous les bacs à sable actifs sur l’appareil. Attendez qu’aucun bac à sable ne soit en cours d’exécution sur l’appareil. La **Politique de version de l’agent** dans les paramètres de l’organisation OwnSand détermine la version que ses appareils installent. Consultez le [guide OwnSand](/fr/guide/ownsand) pour en savoir plus sur l’agent.

Pour mettre à jour Delino Gateway, lisez d’abord le [guide Delino Gateway](/fr/guide/gateway).

## Désinstaller {#uninstall}

1. Révoquez la clé qu’utilisait l’outil. Pour OwnSand et SandRun, ouvrez **Clés API** dans la console. Pour SandCrew et SandFlow, en étant connecté en tant qu’utilisateur Logto, désactivez temporairement `SANDCREW_API_KEY` ou `SANDFLOW_API_KEY` puis exécutez `delino sandcrew api-key revoke <api-key-id>` ou `delino sandflow api-key revoke <api-key-id>` avant de supprimer le fichier exécutable et le répertoire des paramètres.

2. Supprimez le fichier exécutable. Sous Linux et macOS :

   ```sh
   sudo rm /usr/local/bin/delino
   ```

   Sous Windows, supprimez `delino.exe` du répertoire `%LOCALAPPDATA%\Programs\Delino`.

3. Supprimez le répertoire des paramètres, s’il existe :

   | Système | Répertoire                             |
   | ------- | -------------------------------------- |
   | Linux   | `~/.config/delino`                     |
   | macOS   | `~/Library/Application Support/delino` |
   | Windows | `%AppData%\delino`                     |

Avant de désinstaller l’agent pour appareils, supprimez l’appareil dans la console OwnSand. Consultez le [guide OwnSand](/fr/guide/ownsand) pour en savoir plus sur les appareils.

## Étapes suivantes

- [Configurer OwnSand](/fr/guide/ownsand).
- [Configurer SandRun](/fr/guide/sandrun).
- [Démarrer Delino Gateway](/fr/guide/gateway).
