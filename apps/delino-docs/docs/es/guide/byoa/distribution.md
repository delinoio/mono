# Distribuye tu aplicación

Tus usuarios no tienen por qué conocer `byoa`. Incluye el ejecutable en tu aplicación como un sidecar de Tauri, añade sus archivos de licencia y decide cómo obtendrá el usuario un agente.

## Archivos para cada plataforma {#files}

Descarga los archivos de la [versión `byoa@0.1.0`](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0). Tauri necesita un ejecutable para cada destino de Rust para el que compiles. Su nombre se compone del nombre del sidecar, un guion y el destino.

| Archivo de la versión    | Destino de Rust             | Nombre en `src-tauri/binaries/`           |
| ------------------------ | --------------------------- | ----------------------------------------- |
| `byoa-darwin-arm64`      | `aarch64-apple-darwin`      | `my-app-byoa-aarch64-apple-darwin`        |
| `byoa-darwin-amd64`      | `x86_64-apple-darwin`       | `my-app-byoa-x86_64-apple-darwin`         |
| `byoa-linux-amd64`       | `x86_64-unknown-linux-gnu`  | `my-app-byoa-x86_64-unknown-linux-gnu`    |
| `byoa-linux-arm64`       | `aarch64-unknown-linux-gnu` | `my-app-byoa-aarch64-unknown-linux-gnu`   |
| `byoa-windows-amd64.exe` | `x86_64-pc-windows-msvc`    | `my-app-byoa-x86_64-pc-windows-msvc.exe`  |
| `byoa-windows-arm64.exe` | `aarch64-pc-windows-msvc`   | `my-app-byoa-aarch64-pc-windows-msvc.exe` |

Usa un nombre propio, como `my-app-byoa`, en lugar de `byoa`. Los paquetes de Linux instalan el sidecar en `/usr/bin`, donde el nombre `byoa` podría sobrescribir una instalación independiente del comando.

## Descarga los archivos durante la compilación

Este script descarga el ejecutable para una plataforma, lo verifica y lo coloca en la ubicación correcta. También obtiene los archivos de licencia. Guárdalo como `scripts/get-byoa.sh`:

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

Ejecútalo antes de `tauri dev` y `tauri build`:

```sh
bash scripts/get-byoa.sh
bash scripts/get-byoa.sh x86_64-apple-darwin
```

El primer comando usa el destino de tu equipo. Añade `src-tauri/binaries` y `src-tauri/byoa-licenses` a `.gitignore`.

### Aplicaciones universales de macOS

Para el destino `universal-apple-darwin`, Tauri necesita tres archivos: uno para cada arquitectura y otro que contenga ambas. Obtén los dos archivos con el script y combínalos:

```sh
cd src-tauri/binaries
lipo -create -output my-app-byoa-universal-apple-darwin \
  my-app-byoa-aarch64-apple-darwin my-app-byoa-x86_64-apple-darwin
```

## Configura el paquete {#configure-the-bundle}

En `src-tauri/tauri.conf.json`, añade el ejecutable y las licencias al objeto `bundle`:

```json
{
  "bundle": {
    "externalBin": ["binaries/my-app-byoa"],
    "resources": { "byoa-licenses/": "licenses/byoa/" }
  }
}
```

Los archivos de licencia son obligatorios. Una aplicación que incluya `byoa` también debe incluir `LICENSE`, `NOTICE`, `GO-LICENSE` y `THIRD-PARTY-LICENSES.txt`.

`tauri build` y `cargo build` fallan si falta el ejecutable para el destino.

## Localiza el ejecutable en tiempo de ejecución

Tauri coloca el sidecar junto al ejecutable de tu aplicación y elimina el destino de su nombre. Esto se aplica tanto a `tauri dev` como a los paquetes:

| Ubicación           | Ruta del sidecar                                  |
| ------------------- | ------------------------------------------------- |
| `tauri dev`         | `src-tauri/target/debug/my-app-byoa`              |
| Aplicación de macOS | `My App.app/Contents/MacOS/my-app-byoa`           |
| Paquete de Linux    | `/usr/bin/my-app-byoa`                            |
| Windows             | `my-app-byoa.exe` en el directorio de instalación |

Construye la ruta a partir de la de tu propio ejecutable y pásasela a `command_path`, como en el [ejemplo de Tauri](/es/guide/byoa/tauri#set-the-policy).

Con el entorno de ejecución `tauri-runtime-cef`, los paquetes de Debian o RPM colocan tu ejecutable en `/usr/share/<product-name>`, pero el sidecar en `/usr/bin`. En ese caso, en Linux busca también el sidecar en `/usr/bin`.

Instala cada paquete en un equipo con una instalación limpia y comprueba que aparezca la lista de agentes. Si la ruta es incorrecta, la aplicación muestra **BYOA no está instalado**.

## Firma la aplicación

- Los ejecutables de macOS de la versión están firmados y notarizados por Delino. Firma y notariza tu aplicación completa como de costumbre.
- Los ejecutables de Windows no están firmados. Fírmalos junto con tu aplicación.

## Proporciona un agente al usuario

BYOA no incluye ni instala ningún agente. Tienes estas opciones:

- **El usuario instala el agente.** El componente de React `AgentSetup` muestra el comando de instalación oficial con un botón para copiarlo y otro para **Volver a comprobar**. No necesitas escribir código.
- **Tu aplicación instala el agente.** Ejecuta el instalador oficial del proveedor desde tu propia pantalla de configuración. Después, vuelve a consultar la lista de agentes.
- **Conoces la ruta.** Especifica la ruta absoluta en `agent_path` dentro de la política. De este modo, BYOA no usará ninguna otra instalación de este agente.

Usa siempre el programa del proveedor sin modificar y lee primero [las condiciones del proveedor](/es/guide/byoa/agents#vendor-terms).

## Actualiza byoa

1. Cambia la versión en el script de descarga y el valor de `tag` en `Cargo.toml` para que correspondan a la nueva versión.
2. Actualiza los tres paquetes de npm a la vez. Siempre tienen la misma versión.
3. Compila tu aplicación y prueba la lista de agentes, un inicio de sesión, una ejecución con una solicitud de permiso y una ejecución cancelada.

El comando, el complemento y los paquetes de npm pueden tener versiones distintas. Son compatibles entre sí cuando usan la misma versión principal del protocolo. De lo contrario, la aplicación muestra **Es necesario actualizar BYOA**.

## Próximos pasos

- [Seguridad y datos](/es/guide/byoa/security) incluye una lista de comprobación para la publicación de tu aplicación.
- [Solución de problemas](/es/guide/byoa/troubleshooting) enumera los errores que pueden ver tus usuarios.
