# Démarrage rapide

Ce guide vous explique comment configurer SandRun et exécuter une commande dans une session de développement. Une session de développement ne nécessite ni organisation GitHub ni fournisseur d’agents. C’est donc le moyen le plus rapide de vérifier le fonctionnement de bout en bout.

## Avant de commencer

Vous avez besoin des éléments suivants :

- Une organisation OwnSand disposant d’un appareil Linux en ligne. L’appareil doit disposer de l’image de base Linux et ses limites doivent autoriser 2 vCPU, 2048 Mio de mémoire et 10 Gio d’espace disque. Le [guide de démarrage rapide d’OwnSand](/fr/guide/ownsand/quickstart) explique comment ajouter un appareil et associer un compte de facturation.
- Le rôle de propriétaire ou d’administrateur dans l’organisation OwnSand pour créer une clé API.
- `git` sur votre ordinateur.

## 1. Créer une organisation

1. Ouvrez la [console SandRun](https://sandrun.delino.io) et sélectionnez **Se connecter avec Delino**.
2. Sélectionnez **Créer une organisation**, saisissez un nom et sélectionnez **Créer**.

Vous êtes propriétaire de la nouvelle organisation. La page **Vue d’ensemble** affiche la carte **Configurer SandRun** avec les étapes suivantes.

## 2. Associer OwnSand

1. Dans la [console OwnSand](https://ownsand.delino.io), ouvrez **Clés API**, sélectionnez **Créer une clé API** et copiez la clé. Elle commence par `osk_`.
2. Dans la console SandRun, ouvrez **Intégrations** et sélectionnez **Associer OwnSand**.
3. Saisissez l’**ID de l’organisation OwnSand** et la **Clé API OwnSand**, puis sélectionnez **Associer**. L’ID de l’organisation correspond à l’UUID qui figure dans l’adresse de la console OwnSand après `/orgs/`.

L’association affiche l’état **Active** et la page **Vue d’ensemble** répertorie vos appareils dans la section **Pool d’appareils**.

## 3. Créer un profil d’exécuteur

1. Ouvrez **Profils d’exécuteur** et sélectionnez **Créer un profil d’exécuteur**.
2. Saisissez les valeurs suivantes et conservez les autres valeurs par défaut :

   | Champ                             | Valeur                                                     |
   | --------------------------------- | ---------------------------------------------------------- |
   | **Nom**                           | `linux-dev`                                                |
   | **Type de charge de travail**     | **Session de développement**                               |
   | **Système d’exploitation invité** | **Linux**                                                  |
   | **Chemin de l’espace de travail** | `/root/work`                                               |
   | **Source**                        | **Image de base OwnSand du système d’exploitation invité** |
   | **vCPU**                          | `2`                                                        |
   | **Mémoire (Mio)**                 | `2048`                                                     |
   | **Disque (Gio)**                  | `10`                                                       |

3. Sélectionnez **Créer le profil**.

L’image de base Linux d’OwnSand contient uniquement les commandes de base de BusyBox. Cela suffit pour ce guide. Pour vos travaux réels, [créez une image plus complète](/fr/guide/sandrun/images).

## 4. Créer une clé API personnelle

1. Ouvrez **Clés API** et sélectionnez **Créer une clé API**.
2. Saisissez un nom, sélectionnez une durée dans **Expire après**, puis sélectionnez **Créer la clé**.
3. Copiez la clé. La console ne l’affiche qu’une seule fois. Elle commence par `sandrun_`.

## 5. Installer la CLI

Téléchargez le fichier correspondant à votre ordinateur depuis la page des [versions de la CLI SandRun](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true). Le nom du fichier est au format `sandrun-<system>-<architecture>`. Chaque version contient également le fichier `SHA256SUMS` pour vérifier le téléchargement.

Sous Linux et macOS, installez le fichier :

```sh
sudo install -m 0755 sandrun-<system>-<architecture> /usr/local/bin/sandrun
sandrun version
```

Sous Windows, renommez `sandrun-windows-<architecture>.exe` en `sandrun.exe`, puis déplacez-le dans un répertoire figurant dans votre `PATH`.

La commande `sandrun version` affiche le numéro de version.

## 6. Fournir la clé à la CLI

L’ID de l’organisation correspond à l’UUID qui figure dans l’adresse de la console SandRun après `/orgs/`.

Dans Bash :

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

Dans zsh, le shell par défaut de macOS, seule la première ligne diffère :

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

Dans PowerShell 7.1 ou version ultérieure :

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
sandrun org use <organization-id>
```

La commande `sandrun org use` enregistre l’ID de l’organisation comme valeur par défaut. La variable contenant la clé n’est disponible que dans le terminal actuel.

## 7. Exécuter une commande

1. Affichez la liste des profils de session de développement. La sortie contient `linux-dev`.

   ```sh
   sandrun session profiles
   ```

2. Créez une session de développement et attendez qu’elle soit en cours d’exécution :

   ```sh
   sandrun session create --wait 10m linux-dev
   ```

   La commande affiche les informations de la session. Son état est `REQUEST_STATE_RUNNING`. Copiez la valeur de `dev_session_id`.

3. Ouvrez un répertoire d’un dépôt Git et copiez ses fichiers dans la session :

   ```sh
   sandrun session sync <session-id>
   ```

   La dernière ligne de la sortie indique le nombre de fichiers, par exemple `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. Exécutez une commande. Elle démarre dans l’espace de travail et affiche donc la liste de vos fichiers.

   ```sh
   sandrun session exec <session-id> -- ls -l
   ```

5. Supprimez la session :

   ```sh
   sandrun session delete <session-id>
   ```

Si une étape ne donne pas le résultat attendu, consultez la section [Dépannage](/fr/guide/sandrun/troubleshooting).

## Étapes suivantes

- [Images d’exécuteur](/fr/guide/sandrun/images) explique comment ajouter vos outils à l’image.
- [GitHub Actions](/fr/guide/sandrun/github-actions) explique comment connecter une organisation GitHub.
- [Sessions d’agent](/fr/guide/sandrun/agent-sessions) explique comment connecter Cursor ou Devin.
- [Serveur MCP](/fr/guide/sandrun/mcp) permet à un agent de programmation d’utiliser des sessions de développement.
