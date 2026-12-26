# Ship your application

Your users do not need to know about `byoa`. Include the executable in your application as a Tauri sidecar, add its license files, and decide how the user gets an agent.

## Files for each platform {#files}

Download the files from the [release `byoa@0.2.3`](https://github.com/delinoio/mono/releases/tag/byoa%400.2.3). Tauri needs one executable for each Rust target that you build. Its name is the name of the sidecar, a hyphen and the target.

| File of the release      | Rust target                 | Name in `src-tauri/binaries/`             |
| ------------------------ | --------------------------- | ----------------------------------------- |
| `byoa-darwin-arm64`      | `aarch64-apple-darwin`      | `my-app-byoa-aarch64-apple-darwin`        |
| `byoa-darwin-amd64`      | `x86_64-apple-darwin`       | `my-app-byoa-x86_64-apple-darwin`         |
| `byoa-linux-amd64`       | `x86_64-unknown-linux-gnu`  | `my-app-byoa-x86_64-unknown-linux-gnu`    |
| `byoa-linux-arm64`       | `aarch64-unknown-linux-gnu` | `my-app-byoa-aarch64-unknown-linux-gnu`   |
| `byoa-windows-amd64.exe` | `x86_64-pc-windows-msvc`    | `my-app-byoa-x86_64-pc-windows-msvc.exe`  |
| `byoa-windows-arm64.exe` | `aarch64-pc-windows-msvc`   | `my-app-byoa-aarch64-pc-windows-msvc.exe` |

Use your own name, such as `my-app-byoa`, not `byoa`. Linux packages install the sidecar in `/usr/bin`, where the name `byoa` could replace a separate installation of the command.

## Download the files in your build

This script downloads the executable for one platform, checks it and puts it in the right place. It also gets the license files. Save it as `scripts/get-byoa.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

version=0.2.3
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

Run it before `tauri dev` and `tauri build`:

```sh
bash scripts/get-byoa.sh
bash scripts/get-byoa.sh x86_64-apple-darwin
```

The first command uses the target of your machine. Add `src-tauri/binaries` and `src-tauri/byoa-licenses` to `.gitignore`.

### Universal macOS applications

For the target `universal-apple-darwin`, Tauri needs three files: one for each architecture and one that contains both. Get the first two files with the script, and then combine them:

```sh
cd src-tauri/binaries
lipo -create -output my-app-byoa-universal-apple-darwin \
  my-app-byoa-aarch64-apple-darwin my-app-byoa-x86_64-apple-darwin
```

## Configure the bundle {#configure-the-bundle}

In `src-tauri/tauri.conf.json`, add the executable and the licenses to the `bundle` object:

```json
{
  "bundle": {
    "externalBin": ["binaries/my-app-byoa"],
    "resources": { "byoa-licenses/": "licenses/byoa/" }
  }
}
```

The license files are required. An application that contains `byoa` must also contain `LICENSE`, `NOTICE`, `GO-LICENSE` and `THIRD-PARTY-LICENSES.txt`.

`tauri build` and `cargo build` fail when the executable for the target is missing.

## Find the executable at run time

Tauri puts the sidecar next to the executable of your application and removes the target from its name. This applies to `tauri dev` and to the bundles:

| Place             | Path of the sidecar                             |
| ----------------- | ----------------------------------------------- |
| `tauri dev`       | `src-tauri/target/debug/my-app-byoa`            |
| macOS application | `My App.app/Contents/MacOS/my-app-byoa`         |
| Linux package     | `/usr/bin/my-app-byoa`                          |
| Windows           | `my-app-byoa.exe` in the installation directory |

Derive the path from your own executable's path and pass it to `command_path`, as in the [Tauri example](/guide/byoa/tauri#set-the-policy).

With the runtime `tauri-runtime-cef`, a Debian or RPM package puts your executable in `/usr/share/<product-name>`, but the sidecar in `/usr/bin`. In that case, also look for the sidecar in `/usr/bin` on Linux.

Install each bundle on a clean machine and check that the list of agents appears. If the path is wrong, the application shows **BYOA is not installed**.

## Sign the application

- The macOS executables in the release are signed and notarized by Delino. Sign and notarize your complete application as usual.
- The Windows executables are not signed. Sign them together with your application.

## Give the user an agent

BYOA does not contain an agent and does not install one. You have these options:

- **The user installs the agent.** The React component `AgentSetup` shows the official installation command with a copy button and a **Check again** button. You do not need to write any code.
- **Your application installs the agent.** Run the vendor's official installer from your own setup screen, and then request the agents again.
- **You know the path.** Pass the absolute path to `agent_path` in the policy. BYOA then uses no other installation of this agent.

Always use the vendor's unmodified program, and read [the vendor terms](/guide/byoa/agents#vendor-terms) first.

## Update byoa

1. Change the version in the download script and the `tag` in `Cargo.toml` to the new release.
2. Update the three npm packages together. They always have the same version.
3. Build your application, and test the list of agents, a login, a run with a permission request and a cancelled run.

The command, the plugin and the npm packages can have different versions. They work together if they use the same major version of the protocol. If they do not, the application shows **BYOA needs an update**.

## Next steps

- [Security and data](/guide/byoa/security) has a checklist for your release.
- [Troubleshooting](/guide/byoa/troubleshooting) lists the errors that your users can see.
