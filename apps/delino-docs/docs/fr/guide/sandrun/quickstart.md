# Démarrage rapide

Ce guide explique comment configurer SandRun et exécuter une commande dans une session de développement.

## Avant de commencer

Vous avez besoin des éléments suivants :

- Une organisation OwnSand disposant d’un appareil Linux en ligne. L’appareil doit disposer de l’image de base Linux et ses limites doivent autoriser 2 vCPU, 2048 Mio de mémoire et 10 Gio d’espace disque. Le [guide de démarrage rapide d’OwnSand](/fr/guide/ownsand/quickstart) explique comment ajouter un appareil et associer un compte de facturation.
- Un accès administrateur à SandRun dans cette organisation.
- `git` sur votre ordinateur.

## 1. Sélection de votre organisation

Connectez-vous à [Delino Console](https://console.delino.io). Votre organisation personnelle est créée automatiquement. Sélectionnez l’organisation propriétaire des appareils.

Le propriétaire administre tous les produits. Dans **Paramètres** → **Autorisations**, il accorde aux autres membres, y compris aux administrateurs de l’organisation, un accès par produit.

## 2. Vérification du parc d’appareils

SandRun utilise les appareils OwnSand de la même organisation. Vous n’avez pas à fournir de clé API OwnSand à SandRun.

Ouvrez **SandRun** → **Vue d’ensemble** et vérifiez dans **Parc d’appareils** que l’appareil Linux est en ligne.

## 3. Créer un profil d’exécuteur

1. Ouvrez **Profils d’exécuteur** et sélectionnez **Créer un profil d’exécuteur**.
2. Saisissez les valeurs suivantes et conservez les autres valeurs par défaut :

   | Champ                             | Valeur                                                     |
   | --------------------------------- | ---------------------------------------------------------- |
   | **Nom**                           | `linux-dev`                                                |
   | **Type de charge de travail**     | **Session de développement**                               |
   | **Système invité**                | **Linux**                                                  |
   | **Chemin de l’espace de travail** | `/root/work`                                               |
   | **Source**                        | **Image de base OwnSand du système d’exploitation invité** |
   | **vCPU**                          | `2`                                                        |
   | **Mémoire (Mio)**                 | `2048`                                                     |
   | **Disque (Gio)**                  | `10`                                                       |

3. Sélectionnez **Créer le profil**.

L’image de base Linux d’OwnSand ne contient que les commandes de base de BusyBox. Cela suffit pour ce guide. Pour vos travaux courants, [créez une image plus complète](/fr/guide/sandrun/images).

## 4. Créer une clé API personnelle

1. Ouvrez **Clés API** et sélectionnez **Créer une clé API**.
2. Saisissez un nom, sélectionnez une durée dans **Expire après**, puis sélectionnez **Créer la clé**.
3. Copiez la clé. La console ne l’affiche qu’une seule fois. Elle commence par `sandrun_`.

## 5. Installer la CLI

Téléchargez le fichier correspondant à votre ordinateur depuis la [page des versions de la CLI Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true). Le nom du fichier est au format `delino-<system>-<architecture>`. La version contient également le fichier `SHA256SUMS` pour vérifier le téléchargement.

Sous Linux et macOS, installez le fichier :

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
delino version
```

Sous Windows, renommez `delino-windows-<architecture>.exe` en `delino.exe`, puis déplacez-le dans un répertoire de votre `PATH`.

`delino version` affiche le numéro de version.

## 6. Fournir la clé à la CLI

Copiez l’ID de l’organisation dans **OwnSand** → **Paramètres**. SandRun utilise le même ID. Le nom dans l’URL ne correspond pas à l’ID.

Dans Bash :

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

Dans zsh, le shell par défaut de macOS, seule la première ligne diffère :

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

Dans PowerShell 7.1 ou version ultérieure :

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
delino sandrun org use <organization-id>
```

`delino sandrun org use` enregistre l’ID de l’organisation comme valeur par défaut. La variable contenant la clé n’est disponible que dans le terminal actuel.

## 7. Exécuter une commande

1. Affichez la liste des profils de sessions de développement. La sortie contient `linux-dev`.

   ```sh
   delino sandrun session profiles
   ```

2. Créez une session de développement et attendez qu’elle soit en cours d’exécution :

   ```sh
   delino sandrun session create --wait 10m linux-dev
   ```

   La commande affiche les informations de la session. Son état est `REQUEST_STATE_RUNNING`. Copiez la valeur de `dev_session_id`.

3. Ouvrez un répertoire d’un dépôt Git et copiez ses fichiers dans la session :

   ```sh
   delino sandrun session sync <session-id>
   ```

   La dernière ligne de la sortie indique le nombre de fichiers, par exemple `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. Exécutez une commande. Elle démarre dans l’espace de travail et affiche donc la liste de vos fichiers.

   ```sh
   delino sandrun session exec <session-id> -- ls -l
   ```

5. Supprimez la session :

   ```sh
   delino sandrun session delete <session-id>
   ```

Si une étape ne donne pas le résultat attendu, consultez la page [Dépannage](/fr/guide/sandrun/troubleshooting).

## Étapes suivantes

- [Images d’exécuteur](/fr/guide/sandrun/images) explique comment ajouter vos outils à l’image.
- [GitHub Actions](/fr/guide/sandrun/github-actions) permet de connecter une organisation GitHub.
- [Serveur MCP](/fr/guide/sandrun/mcp) permet à un agent de programmation d’utiliser des sessions de développement.
