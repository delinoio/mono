# Distribuer votre application

Vos utilisateurs n’ont pas besoin de connaître `byoa`. Intégrez l’exécutable à votre application en tant que sidecar Tauri, ajoutez ses fichiers de licence et décidez comment l’utilisateur se procurera un agent.

## Fichiers pour chaque plateforme {#files}

Téléchargez les fichiers de la [version `byoa@0.1.0`](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0). Tauri a besoin d’un exécutable pour chaque cible Rust pour laquelle vous compilez votre application. Son nom se compose du nom du sidecar, d’un trait d’union et de la cible.

| Fichier de la version    | Cible Rust                  | Nom dans `src-tauri/binaries/`            |
| ------------------------ | --------------------------- | ----------------------------------------- |
| `byoa-darwin-arm64`      | `aarch64-apple-darwin`      | `my-app-byoa-aarch64-apple-darwin`        |
| `byoa-darwin-amd64`      | `x86_64-apple-darwin`       | `my-app-byoa-x86_64-apple-darwin`         |
| `byoa-linux-amd64`       | `x86_64-unknown-linux-gnu`  | `my-app-byoa-x86_64-unknown-linux-gnu`    |
| `byoa-linux-arm64`       | `aarch64-unknown-linux-gnu` | `my-app-byoa-aarch64-unknown-linux-gnu`   |
| `byoa-windows-amd64.exe` | `x86_64-pc-windows-msvc`    | `my-app-byoa-x86_64-pc-windows-msvc.exe`  |
| `byoa-windows-arm64.exe` | `aarch64-pc-windows-msvc`   | `my-app-byoa-aarch64-pc-windows-msvc.exe` |

Choisissez un nom propre à votre application, comme `my-app-byoa`, plutôt que `byoa`. Les paquets Linux installent le sidecar dans `/usr/bin`, où le nom `byoa` risquerait d’écraser une installation distincte de la commande.

## Télécharger les fichiers lors de la compilation

Ce script télécharge l’exécutable pour une plateforme, le vérifie et le place au bon endroit. Il récupère également les fichiers de licence. Enregistrez-le sous `scripts/get-byoa.sh` :

```bash
#!/usr/bin/env bash
set -euo pipefail

version=0.1.0
name=my-app-byoa
target=${1:-$(rustc --print host-tuple)}

case "$target" in
  aarch64-apple-darwin) file=byoa-darwin-arm64 ;;
  x86_64-apple-darwin) file=byoa-darwin-amd64 ;;
  x86_64-unknown-linux-gnu) file=byoa-linux-amd64 ;;
  aarch64-unknown-linux-gnu) file=byoa-linux-arm64 ;;
  x86_64-pc-windows-msvc) file=byoa-windows-amd64.exe ;;
  aarch64-pc-windows-msvc) file=byoa-windows-arm64.exe ;;
  *) echo "no byoa for $target" >&2; exit 1 ;;
esac
extension=
[[ "$file" == *.exe ]] && extension=.exe

url="https://github.com/delinoio/mono/releases/download/byoa%40$version"
licenses="LICENSE NOTICE GO-LICENSE THIRD-PARTY-LICENSES.txt"
download=$(mktemp -d)
trap 'rm -rf "$download"' EXIT
for name_in_release in "$file" SHA256SUMS $licenses; do
  curl -fsSL -o "$download/$name_in_release" "$url/$name_in_release"
done
if command -v sha256sum >/dev/null; then
  (cd "$download" && sha256sum --check --ignore-missing SHA256SUMS)
else
  (cd "$download" && shasum -a 256 --check --ignore-missing SHA256SUMS)
fi

mkdir -p src-tauri/binaries src-tauri/byoa-licenses
install -m 0755 "$download/$file" "src-tauri/binaries/$name-$target$extension"
for license in $licenses; do
  install -m 0644 "$download/$license" "src-tauri/byoa-licenses/$license"
done
```

Exécutez-le avant `tauri dev` et `tauri build` :

```sh
bash scripts/get-byoa.sh
bash scripts/get-byoa.sh x86_64-apple-darwin
```

La première commande utilise la cible de votre machine. Ajoutez `src-tauri/binaries` et `src-tauri/byoa-licenses` à `.gitignore`.

### Applications macOS universelles

Pour la cible `universal-apple-darwin`, Tauri a besoin de trois fichiers : un pour chaque architecture et un qui regroupe les deux. Récupérez les deux fichiers à l’aide du script, puis fusionnez-les :

```sh
cd src-tauri/binaries
lipo -create -output my-app-byoa-universal-apple-darwin \
  my-app-byoa-aarch64-apple-darwin my-app-byoa-x86_64-apple-darwin
```

## Configurer le bundle {#configure-the-bundle}

Dans `src-tauri/tauri.conf.json`, ajoutez l’exécutable et les licences à l’objet `bundle` :

```json
{
  "bundle": {
    "externalBin": ["binaries/my-app-byoa"],
    "resources": { "byoa-licenses/": "licenses/byoa/" }
  }
}
```

Les fichiers de licence sont obligatoires. Toute application qui contient `byoa` doit également contenir `LICENSE`, `NOTICE`, `GO-LICENSE` et `THIRD-PARTY-LICENSES.txt`.

Les commandes `tauri build` et `cargo build` échouent si l’exécutable correspondant à la cible est absent.

## Localiser l’exécutable à l’exécution

Tauri place le sidecar dans le même répertoire que l’exécutable de votre application et retire la cible de son nom. Cela vaut aussi bien pour `tauri dev` que pour les bundles :

| Emplacement       | Chemin du sidecar                                   |
| ----------------- | --------------------------------------------------- |
| `tauri dev`       | `src-tauri/target/debug/my-app-byoa`                |
| Application macOS | `My App.app/Contents/MacOS/my-app-byoa`             |
| Paquet Linux      | `/usr/bin/my-app-byoa`                              |
| Windows           | `my-app-byoa.exe` dans le répertoire d’installation |

Construisez le chemin à partir de celui de votre propre exécutable et passez-le à `command_path`, comme dans l’[exemple Tauri](/fr/guide/byoa/tauri#set-the-policy).

Avec l’environnement d’exécution `tauri-runtime-cef`, un paquet Debian ou RPM place votre exécutable dans `/usr/share/<product-name>`, mais le sidecar dans `/usr/bin`. Sous Linux, recherchez alors également le sidecar dans `/usr/bin`.

Installez chaque bundle sur une machine vierge et vérifiez que la liste des agents s’affiche. Si le chemin est incorrect, l’application affiche **BYOA n’est pas installé**.

## Signer l’application

- Les exécutables macOS de la version publiée sont signés et notariés par Delino. Signez et faites notarier votre application complète comme d’habitude.
- Les exécutables Windows ne sont pas signés. Signez-les en même temps que votre application.

## Fournir un agent à l’utilisateur

BYOA ne contient aucun agent et n’en installe aucun. Plusieurs possibilités s’offrent à vous :

- **L’utilisateur installe l’agent.** Le composant React `AgentSetup` affiche la commande d’installation officielle avec un bouton de copie et un bouton **Vérifier à nouveau**. Vous n’avez aucun code à écrire.
- **Votre application installe l’agent.** Lancez le programme d’installation officiel de l’éditeur depuis votre propre écran de configuration. Demandez ensuite à nouveau la liste des agents.
- **Vous connaissez le chemin.** Indiquez le chemin absolu dans le champ `agent_path` de la politique. BYOA n’utilisera alors aucune autre installation de cet agent.

Utilisez toujours le programme de l’éditeur sans le modifier et consultez d’abord [les conditions de l’éditeur](/fr/guide/byoa/agents#vendor-terms).

## Mettre à jour byoa

1. Modifiez la version dans le script de téléchargement et le champ `tag` dans `Cargo.toml` pour qu’ils correspondent à la nouvelle version.
2. Mettez à jour les trois paquets npm ensemble. Ils ont toujours la même version.
3. Compilez votre application, puis testez l’affichage de la liste des agents, une connexion, une exécution avec une demande d’autorisation et une exécution annulée.

La commande, le plugin et les paquets npm peuvent avoir des versions différentes. Ils fonctionnent ensemble s’ils utilisent la même version majeure du protocole. Dans le cas contraire, l’application affiche **BYOA doit être mis à jour**.

## Étapes suivantes

- [Sécurité et données](/fr/guide/byoa/security) propose une liste de vérifications à effectuer avant la publication.
- [Dépannage](/fr/guide/byoa/troubleshooting) répertorie les erreurs que vos utilisateurs peuvent rencontrer.
