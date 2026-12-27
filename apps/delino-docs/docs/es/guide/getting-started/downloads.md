# Descargas

Las herramientas de línea de comandos y el agente de dispositivo de OwnSand se distribuyen como archivos ejecutables individuales en GitHub Releases. En esta página se explica cómo seleccionarlos, verificarlos, instalarlos, actualizarlos y eliminarlos.

## Seleccionar un archivo

Esta página no trata el comando `byoa`. Consulte la [guía de BYOA](/es/guide/byoa/command-line) para instalarlo.

Cada herramienta tiene sus propias versiones publicadas. El nombre de cada versión publicada se compone del nombre de la herramienta, el carácter `@` y el número de versión, por ejemplo, `delino-cli@<version>`. La etiqueta **Latest** de GitHub solo indica la versión más reciente de entre todas las herramientas, así que seleccione la versión de la herramienta que necesite.

| Herramienta                      | Publicaciones                                                                              | Licencia                                   |
| -------------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| CLI de Delino                    | [delino-cli](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | Licencia Apache 2.0                        |
| Agente de dispositivo de OwnSand | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| Delino Gateway                   | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Licencia Apache 2.0                        |

La CLI de Delino se ejecuta con el comando `delino`. Incluye los comandos de OwnSand (`delino ownsand`) y de SandRun (`delino sandrun`). Sustituye a las herramientas independientes `ownsand` y `sandrun`, que ya no reciben nuevas versiones.

Use `amd64` para procesadores Intel y AMD. Use `arm64` para los chips de Apple y otros procesadores ARM de 64 bits.

| Sistema          | CLI de Delino              | Agente de dispositivo de OwnSand  |
| ---------------- | -------------------------- | --------------------------------- |
| Linux, `amd64`   | `delino-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `delino-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `delino-darwin-amd64`      | No disponible                     |
| macOS, `arm64`   | `delino-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `delino-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `delino-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway solo está disponible para Linux:

- **Archivo comprimido:** `delino-gateway-v<version>-linux-amd64.tar.gz` o `delino-gateway-v<version>-linux-arm64.tar.gz`. El archivo comprimido contiene el ejecutable `delino-gateway` y los archivos de licencia.
- **Imagen de contenedor:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. Docker selecciona la arquitectura.

Cada publicación incluye también los archivos de licencia y `SHA256SUMS`, la lista de sumas de comprobación. Estas herramientas no están disponibles en Homebrew, WinGet ni en repositorios de paquetes de Linux.

## Descargar el archivo y las sumas de comprobación

Descargue el archivo para su sistema y `SHA256SUMS` de la misma publicación y guárdelos en el mismo directorio. Puede usar el navegador o un comando. En este ejemplo se descarga la CLI de Delino para un Mac con chip de Apple. Sustituya `<version>` por la versión que aparece en la página de la publicación:

```sh
release="https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
curl -fLO "$release/delino-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

En PowerShell en Windows:

```powershell
$release = "https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
Invoke-WebRequest "$release/delino-windows-amd64.exe" -OutFile delino-windows-amd64.exe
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

El comando debe mostrar el nombre de su archivo y `OK`, por ejemplo, `delino-darwin-arm64: OK`. Si muestra `FAILED`, elimine el archivo y vuelva a descargarlo.

En Windows, indique el nombre de su archivo en la primera línea:

```powershell
$file = "delino-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

El último comando debe mostrar `True`.

## Instalar en Linux y macOS

Instale el archivo con un nombre corto en un directorio incluido en su `PATH`. El nombre del archivo descargado deja de importar después de este paso.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 delino-darwin-arm64 /usr/local/bin/delino
```

Use el mismo comando para los demás archivos:

| Archivo descargado       | Instalar como                  |
| ------------------------ | ------------------------------ |
| `delino-<system>`        | `/usr/local/bin/delino`        |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Para Delino Gateway, primero descomprima el archivo:

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

Para verificar la instalación, abra una nueva terminal y ejecute uno de estos comandos:

```sh
delino version
ownsand-agent version
```

`delino help` muestra la lista de comandos y servicios.

### macOS y Gatekeeper {#gatekeeper}

Los archivos para macOS están firmados con un Developer ID de Apple y notarizados por Apple. Cuando un navegador descarga un archivo, macOS lo marca como descarga y Gatekeeper lo verifica la primera vez que usted lo ejecuta. Los archivos superan esta verificación, por lo que no tiene que quitar la marca ni cambiar ningún ajuste de seguridad. La primera ejecución puede requerir una conexión a internet, ya que macOS solicita a Apple el registro de notarización.

Si macOS indica que no puede verificar el archivo, no seleccione **Abrir igualmente**. Vuelva a comparar la suma de comprobación y asegúrese de que el archivo proceda de la página de la publicación.

Si el terminal muestra `permission denied`, el archivo no tiene permisos de ejecución. Use el comando `install` anterior o ejecute `chmod +x` en el archivo.

## Instalar en Windows

Estos comandos instalan la CLI de Delino para su usuario y añaden el directorio de instalación a su `Path`:

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force delino-windows-amd64.exe "$dir\delino.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Abra una nueva terminal y ejecute `delino help`. Cuando actualice el archivo más adelante, no vuelva a añadir el directorio a `Path`.

Los archivos para Windows no tienen firma de código, por lo que Windows puede mostrar una advertencia al abrir un archivo descargado con un navegador. Verifique primero la suma de comprobación. Para quitar la marca de descarga, ejecute `Unblock-File` en el archivo.

El agente de dispositivos se ejecuta como un servicio de Windows. Consulte la [guía de OwnSand](/es/guide/ownsand) para instalarlo.

## Conceder acceso a las herramientas {#access}

La CLI de Delino utiliza una clave de API para cada servicio:

- **OwnSand:** Cree una clave de organización en **Claves de API** en la [consola de OwnSand](https://console.delino.io/products/ownsand) y asígnela a `OWNSAND_API_KEY`.
- **SandRun:** Cree una clave personal en **Claves de API** en la [consola de SandRun](https://console.delino.io/products/sandrun) y asígnela a `SANDRUN_API_KEY`. Esta clave solo funciona para las sesiones de desarrollo y el servidor MCP.

En Bash, este comando lee la clave sin mostrarla:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

La CLI también incluye el comando `delino login`, que inicia sesión en todos los servicios a la vez, pero todavía no funciona en los archivos publicados. Se detiene con un error que empieza por `logto: the tenant endpoint and the application ID are required`. Use una clave de API o realice la tarea en la consola.

## Actualizar {#update}

Las herramientas de línea de comandos no se actualizan automáticamente ni le avisan cuando hay una nueva versión. Para actualizar una herramienta, descargue el archivo nuevo, verifíquelo e instálelo sobre el anterior.

Para actualizar el agente de dispositivo en Linux, instale el archivo nuevo y reinicie el servicio:

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Advertencia:** Al reiniciar el agente se cierran todos los sandboxes en ejecución en el dispositivo. Espere hasta que no quede ninguno en ejecución. La **Política de versión del agente** en la configuración de la organización de OwnSand determina qué versión instalan sus dispositivos. Consulte la [guía de OwnSand](/es/guide/ownsand) para saber más sobre el agente.

Para actualizar Delino Gateway, lea primero la [guía de Delino Gateway](/es/guide/gateway).

## Desinstalar {#uninstall}

1. Elimine el archivo ejecutable. En Linux y macOS:

   ```sh
   sudo rm /usr/local/bin/delino
   ```

   En Windows, elimine `delino.exe` de `%LOCALAPPDATA%\Programs\Delino`.

2. Elimine el directorio de configuración, si existe:

   | Sistema | Directorio                             |
   | ------- | -------------------------------------- |
   | Linux   | `~/.config/delino`                     |
   | macOS   | `~/Library/Application Support/delino` |
   | Windows | `%AppData%\delino`                     |

3. En la consola, abra **Claves de API** y revoque la clave que utilizaba la herramienta.

Antes de eliminar el agente de dispositivo, elimine el dispositivo en la consola de OwnSand. Consulte la [guía de OwnSand](/es/guide/ownsand) para saber más sobre los dispositivos.

## Siguientes pasos

- [Configurar OwnSand](/es/guide/ownsand).
- [Configurar SandRun](/es/guide/sandrun).
- [Iniciar Delino Gateway](/es/guide/gateway).
