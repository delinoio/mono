# Descargas

Las herramientas de línea de comandos y el agente de dispositivo de OwnSand se distribuyen como archivos ejecutables individuales en GitHub Releases. En esta página se explica cómo seleccionarlos, verificarlos, instalarlos, actualizarlos y desinstalarlos.

## Seleccionar un archivo

Cada herramienta tiene sus propias versiones publicadas. El nombre de cada publicación consta del nombre de la herramienta, el carácter `@` y la versión, por ejemplo, `ownsand-cli@<version>`. La etiqueta **Latest** de GitHub solo indica la publicación más reciente entre todas las herramientas, así que selecciona la publicación de la herramienta que necesites.

| Herramienta                      | Versiones publicadas                                                                       | Licencia                                   |
| -------------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| CLI de OwnSand                   | [ownsand-cli](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)       | Licencia Apache 2.0                        |
| Agente de dispositivo de OwnSand | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| CLI de SandRun                   | [sandrun-cli](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)       | Licencia Apache 2.0                        |
| Delino Gateway                   | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Licencia Apache 2.0                        |

Usa `amd64` para procesadores Intel y AMD. Usa `arm64` para Apple silicon y otros procesadores ARM de 64 bits.

| Sistema          | CLI de OwnSand              | CLI de SandRun              | Agente de dispositivo de OwnSand  |
| ---------------- | --------------------------- | --------------------------- | --------------------------------- |
| Linux, `amd64`   | `ownsand-linux-amd64`       | `sandrun-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `ownsand-linux-arm64`       | `sandrun-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `ownsand-darwin-amd64`      | `sandrun-darwin-amd64`      | No disponible                     |
| macOS, `arm64`   | `ownsand-darwin-arm64`      | `sandrun-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `ownsand-windows-amd64.exe` | `sandrun-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `ownsand-windows-arm64.exe` | `sandrun-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway solo está disponible para Linux:

- **Archivo comprimido:** `delino-gateway-v<version>-linux-amd64.tar.gz` o `delino-gateway-v<version>-linux-arm64.tar.gz`. El archivo comprimido contiene el ejecutable `delino-gateway` y los archivos de licencia.
- **Imagen de contenedor:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. Docker selecciona la arquitectura.

Cada publicación también contiene los archivos de licencia y `SHA256SUMS`, la lista de sumas de comprobación. Estas herramientas no están disponibles en Homebrew, WinGet ni en repositorios de paquetes de Linux.

## Descargar el archivo y las sumas de comprobación

Descarga el archivo para tu sistema y `SHA256SUMS` de la misma publicación y guárdalos en el mismo directorio. Puedes usar el navegador o un comando. En este ejemplo se descarga la CLI de OwnSand para un Mac con Apple silicon. Sustituye `<version>` por la versión que aparece en la página de la publicación:

```sh
release="https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
curl -fLO "$release/ownsand-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

En PowerShell en Windows:

```powershell
$release = "https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
Invoke-WebRequest "$release/ownsand-windows-amd64.exe" -OutFile ownsand-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## Verificar la descarga {#check}

La suma de comprobación indica que el archivo está completo y coincide con el que figura en la publicación.

En Linux:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

En macOS:

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

El comando debe mostrar el nombre del archivo y `OK`, por ejemplo, `ownsand-darwin-arm64: OK`. Si muestra `FAILED`, elimina el archivo y vuelve a descargarlo.

En Windows, especifica el nombre del archivo en la primera línea:

```powershell
$file = "ownsand-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

El último comando debe mostrar `True`.

## Instalar en Linux y macOS

Instala el archivo con un nombre corto en un directorio incluido en tu `PATH`. El nombre del archivo descargado deja de ser importante después de este paso.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 ownsand-darwin-arm64 /usr/local/bin/ownsand
```

Usa el mismo comando para los demás archivos:

| Archivo descargado       | Instalar como                  |
| ------------------------ | ------------------------------ |
| `ownsand-<system>`       | `/usr/local/bin/ownsand`       |
| `sandrun-<system>`       | `/usr/local/bin/sandrun`       |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Para Delino Gateway, extrae primero el archivo comprimido:

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

Para comprobar la instalación, abre una nueva terminal y ejecuta uno de estos comandos:

```sh
ownsand help
sandrun version
ownsand-agent version
```

`ownsand help` muestra la lista de comandos. La CLI de OwnSand no tiene ningún comando que muestre su versión.

### macOS y Gatekeeper {#gatekeeper}

Los archivos para macOS están firmados con un Developer ID de Apple y notarizados por Apple. Cuando un navegador descarga un archivo, macOS lo marca como descargado y Gatekeeper lo verifica la primera vez que lo ejecutas. Los archivos superan esta verificación, por lo que no necesitas quitar la marca ni cambiar ninguna opción de seguridad. La primera ejecución puede requerir una conexión a internet porque macOS solicita a Apple el registro de notarización.

Si macOS indica que no puede verificar el archivo, no selecciones **Abrir de todos modos**. Vuelve a comparar la suma de comprobación y asegúrate de que el archivo proceda de la página de la publicación.

Si la terminal muestra `permission denied`, el archivo no tiene permisos de ejecución. Usa el comando `install` anterior o ejecuta `chmod +x` en el archivo.

## Instalar en Windows

Estos comandos instalan la CLI de OwnSand para tu usuario y añaden su directorio a tu `Path`:

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force ownsand-windows-amd64.exe "$dir\ownsand.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Abre una nueva terminal y ejecuta `ownsand help`. Para la CLI de SandRun, mueve el archivo a `$dir\sandrun.exe`. No vuelvas a añadir el directorio a `Path`.

Los archivos para Windows no tienen firma de código, por lo que Windows puede mostrar una advertencia al abrir un archivo descargado con un navegador. Verifica primero la suma de comprobación. Para quitar la marca de descarga, ejecuta `Unblock-File` en el archivo.

El agente de dispositivo se ejecuta como un servicio de Windows. La [guía de OwnSand](/es/guide/ownsand) describe cómo instalarlo.

## Dar acceso a las herramientas {#access}

Las herramientas de línea de comandos usan una clave de API:

- **CLI de OwnSand:** Crea una clave de organización en **Claves de API** en la [consola de OwnSand](https://ownsand.delino.io) y asígnala a `OWNSAND_API_KEY`.
- **CLI de SandRun:** Crea una clave personal en **Claves de API** en la [consola de SandRun](https://sandrun.delino.io) y asígnala a `SANDRUN_API_KEY`. Esta clave solo funciona para las sesiones de desarrollo y el servidor MCP.

En Bash, este comando lee la clave sin mostrarla:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

Las herramientas también cuentan con los comandos `ownsand login` y `sandrun login`. Todavía no funcionan con los archivos publicados: se detienen con un error que empieza por `logto: the tenant endpoint and the application ID are required`. Usa una clave de API o realiza la tarea en la consola.

## Actualizar {#update}

Las herramientas de línea de comandos no se actualizan automáticamente ni te avisan cuando hay una nueva versión. Para actualizar una herramienta, descarga el nuevo archivo, verifícalo e instálalo sobre el anterior.

Para actualizar el agente de dispositivo en Linux, instala el nuevo archivo y reinicia el servicio:

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Advertencia:** Al reiniciar el agente, se cierran todos los entornos aislados que se estén ejecutando en el dispositivo. Espera hasta que no haya ningún entorno aislado en ejecución en el dispositivo. La **Política de versiones del agente** en la configuración de la organización de OwnSand determina qué versión instalan sus dispositivos. La [guía de OwnSand](/es/guide/ownsand) describe el agente.

Para actualizar Delino Gateway, lee primero la [guía de Delino Gateway](/es/guide/gateway).

## Desinstalar {#uninstall}

1. Elimina el archivo ejecutable. En Linux y macOS:

   ```sh
   sudo rm /usr/local/bin/ownsand
   sudo rm /usr/local/bin/sandrun
   ```

   En Windows, elimina `ownsand.exe` o `sandrun.exe` de `%LOCALAPPDATA%\Programs\Delino`.

2. Elimina el directorio de configuración de la herramienta, si existe:

   | Sistema | CLI de OwnSand                          | CLI de SandRun                          |
   | ------- | --------------------------------------- | --------------------------------------- |
   | Linux   | `~/.config/ownsand`                     | `~/.config/sandrun`                     |
   | macOS   | `~/Library/Application Support/ownsand` | `~/Library/Application Support/sandrun` |
   | Windows | `%AppData%\ownsand`                     | `%AppData%\sandrun`                     |

3. En la consola, abre **Claves de API** y revoca la clave que usaba la herramienta.

Antes de desinstalar el agente de dispositivo, elimina el dispositivo de la consola de OwnSand. La [guía de OwnSand](/es/guide/ownsand) describe los dispositivos.

## Próximos pasos

- [Configurar OwnSand](/es/guide/ownsand).
- [Configurar SandRun](/es/guide/sandrun).
- [Iniciar Delino Gateway](/es/guide/gateway).
