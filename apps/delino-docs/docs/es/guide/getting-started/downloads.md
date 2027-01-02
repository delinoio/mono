# Descargas

Las herramientas de línea de comandos y el agente de dispositivo de OwnSand se distribuyen como archivos ejecutables individuales en GitHub Releases. En esta página se explica cómo seleccionarlos, verificarlos, instalarlos, actualizarlos y desinstalarlos.

## Seleccionar un archivo

Para la aplicación de escritorio, consulte [Instalar DeliDev](/es/guide/delidev/installation). Para el comando `byoa`, consulte la [guía de BYOA](/es/guide/byoa/command-line). Puede usar [SandCrew](/es/guide/sandcrew) y [SandFlow](/es/guide/sandflow) en el navegador sin instalar la CLI.

Cada herramienta tiene sus propias versiones publicadas. El nombre de cada publicación se compone del nombre de la herramienta, el carácter `@` y la versión, por ejemplo, `delino-cli@<version>`. En GitHub, la etiqueta **Latest** solo identifica la publicación más reciente entre todas las herramientas, por lo que debe seleccionar la publicación de la herramienta que necesita.

| Herramienta                      | Publicaciones                                                                              | Licencia                                   |
| -------------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| Delino CLI                       | [delino-cli](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | Licencia Apache 2.0                        |
| Agente de dispositivo de OwnSand | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| Delino Gateway                   | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Licencia Apache 2.0                        |

Delino CLI se ejecuta con el comando `delino`. Incluye los comandos de OwnSand (`delino ownsand`), SandCrew (`delino sandcrew`), SandFlow (`delino sandflow`), SandRun (`delino sandrun`) y el servidor MCP de Delino (`delino mcp`). Sustituye a las herramientas independientes `ownsand` y `sandrun`, para las que ya no se publican nuevas versiones.

Use `amd64` para procesadores Intel y AMD. Use `arm64` para Apple silicon y otros procesadores ARM de 64 bits.

| Sistema          | Delino CLI                 | Agente de dispositivo de OwnSand  |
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

Cada publicación también contiene los archivos de licencia y `SHA256SUMS`, la lista de sumas de comprobación. Estas herramientas no están disponibles en Homebrew, WinGet ni en los repositorios de paquetes de Linux.

## Descargar el archivo y las sumas de comprobación

Descargue el archivo para su sistema y `SHA256SUMS` de la misma publicación y guárdelos en el mismo directorio. Puede usar un navegador o un comando. En este ejemplo se descarga Delino CLI para un Mac con Apple silicon. Sustituya `<version>` por la versión que figura en la página de la publicación:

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

La suma de comprobación permite verificar que el archivo está completo y coincide con el que figura en la publicación.

En Linux:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

En macOS:

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

El comando debe mostrar el nombre del archivo y `OK`, por ejemplo, `delino-darwin-arm64: OK`. Si muestra `FAILED`, elimine el archivo y vuelva a descargarlo.

En Windows, indique el nombre del archivo en la primera línea:

```powershell
$file = "delino-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

El último comando debe mostrar `True`.

## Instalar en Linux y macOS

Instale el archivo con un nombre corto en un directorio incluido en su `PATH`. Después de este paso, el nombre del archivo descargado ya no importa.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 delino-darwin-arm64 /usr/local/bin/delino
```

Use el mismo comando para los demás archivos:

| Archivo descargado       | Instalar como                  |
| ------------------------ | ------------------------------ |
| `delino-<system>`        | `/usr/local/bin/delino`        |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Para Delino Gateway, descomprima primero el archivo:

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

Los archivos para macOS están firmados con un Apple Developer ID y notarizados por Apple. Cuando descarga un archivo con un navegador, macOS lo marca como descargado y Gatekeeper lo verifica la primera vez que lo ejecuta. Los archivos superan esta verificación, por lo que no tiene que quitar la marca ni cambiar ninguna opción de seguridad. La primera ejecución puede requerir una conexión a Internet, ya que macOS solicita a Apple el registro de notarización.

Si macOS indica que no puede verificar el archivo, no seleccione **Abrir de todos modos**. Vuelva a comparar la suma de comprobación y asegúrese de que el archivo procede de la página de la publicación.

Si la terminal muestra `permission denied`, el archivo no tiene permisos de ejecución. Use el comando `install` indicado anteriormente o ejecute `chmod +x` sobre el archivo.

## Instalar en Windows

Estos comandos instalan Delino CLI para su cuenta de usuario y añaden su directorio a la variable `Path`:

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force delino-windows-amd64.exe "$dir\delino.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Abra una nueva terminal y ejecute `delino help`. Cuando actualice el archivo más adelante, no vuelva a añadir el directorio a `Path`.

Los archivos para Windows no tienen firma de código, por lo que Windows puede mostrar una advertencia al abrir un archivo que haya descargado con un navegador. Verifique primero la suma de comprobación. Para quitar la marca de descarga, ejecute `Unblock-File` sobre el archivo.

El agente de dispositivo se ejecuta como un servicio de Windows. Consulte la [guía de OwnSand](/es/guide/ownsand) para instalarlo.

## Conceder acceso a las herramientas {#access}

Delino CLI usa una clave de API para cada servicio:

- **OwnSand:** En la [consola de OwnSand](https://console.delino.io/products/ownsand), abra **Claves de API**. Cree una [clave personal o de organización](/es/guide/ownsand/organizations#api-keys) y asígnela a la variable `OWNSAND_API_KEY`.
- **SandRun:** Cree una clave personal en **Claves de API** en la [consola de SandRun](https://console.delino.io/products/sandrun) y asígnela a la variable `SANDRUN_API_KEY`. Esta clave solo funciona para las sesiones de desarrollo de SandRun y las operaciones MCP de SandRun.
- **SandCrew y SandFlow:** Delino Console no incluye una página de **Claves de API** para estos servicios. Cree claves personales desde la CLI tras iniciar sesión como usuario de Logto con `delino login` (requiere `DELINO_LOGTO_ENDPOINT` y `DELINO_LOGTO_APP_ID` para un inquilino y una aplicación de Logto registrados; las claves de API existentes no pueden administrar claves). Seleccione una organización con `--org`, `SANDCREW_ORG` o `SANDFLOW_ORG`, ejecute `delino sandcrew api-key create --name <name>` o `delino sandflow api-key create --name <name>`, y asigne el secreto devuelto a `SANDCREW_API_KEY` o `SANDFLOW_API_KEY`. Use `api-key list` y `api-key revoke <api-key-id>` dentro del mismo grupo de comandos para administrar claves. Como `SANDCREW_API_KEY` y `SANDFLOW_API_KEY` tienen prioridad sobre la sesión guardada de Logto, desactive temporalmente `SANDCREW_API_KEY` o `SANDFLOW_API_KEY` antes de ejecutar comandos `api-key`. Sin una aplicación CLI de Logto registrada, utilice SandCrew y SandFlow en [Delino Console](https://console.delino.io).

En Bash, este comando lee la clave sin mostrarla:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

La CLI también incluye el comando `delino login`, que permite iniciar sesión en todos los servicios a la vez. Los binarios publicados se distribuyen sin una configuración integrada de Logto, por lo que `delino login` se detiene con `logto: the tenant endpoint and the application ID are required` a menos que se configuren `DELINO_LOGTO_ENDPOINT` y `DELINO_LOGTO_APP_ID` para un inquilino y una aplicación registrados. De lo contrario, use una clave de API o realice la tarea en la consola.

## Actualizar {#update}

Las herramientas de línea de comandos no se actualizan automáticamente ni le notifican cuando hay nuevas versiones. Para actualizar una herramienta, descargue el archivo nuevo, verifíquelo e instálelo sobre el anterior.

Para actualizar el agente de dispositivo en Linux, instale el archivo nuevo y reinicie el servicio:

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Advertencia:** Al reiniciar el agente, se detienen todos los sandboxes que se estén ejecutando en el dispositivo. Espere hasta que no haya ningún sandbox en ejecución en el dispositivo. La **Política de versión del agente** de la configuración de la organización de OwnSand determina qué versión instalan sus dispositivos. Consulte la [guía de OwnSand](/es/guide/ownsand) para obtener más información sobre el agente.

Para actualizar Delino Gateway, lea primero la [guía de Delino Gateway](/es/guide/gateway).

## Desinstalar {#uninstall}

1. Revoque la clave que usaba la herramienta. Para OwnSand y SandRun, abra **Claves de API** en la consola. Para SandCrew y SandFlow, con sesión iniciada como usuario de Logto, desactive temporalmente `SANDCREW_API_KEY` o `SANDFLOW_API_KEY` y ejecute `delino sandcrew api-key revoke <api-key-id>` o `delino sandflow api-key revoke <api-key-id>` antes de eliminar el archivo ejecutable y el directorio de configuración.

2. Elimine el archivo ejecutable. En Linux y macOS:

   ```sh
   sudo rm /usr/local/bin/delino
   ```

   En Windows, elimine `delino.exe` de `%LOCALAPPDATA%\Programs\Delino`.

3. Elimine el directorio de configuración, si existe:

   | Sistema | Directorio                             |
   | ------- | -------------------------------------- |
   | Linux   | `~/.config/delino`                     |
   | macOS   | `~/Library/Application Support/delino` |
   | Windows | `%AppData%\delino`                     |

Antes de desinstalar el agente de dispositivo, elimine el dispositivo en la consola de OwnSand. Consulte la [guía de OwnSand](/es/guide/ownsand) para obtener más información sobre los dispositivos.

## Pasos siguientes

- [Configurar OwnSand](/es/guide/ownsand).
- [Configurar SandRun](/es/guide/sandrun).
- [Iniciar Delino Gateway](/es/guide/gateway).
