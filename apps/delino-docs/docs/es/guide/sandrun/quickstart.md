# Inicio rápido

Esta guía le muestra cómo configurar SandRun y ejecutar un comando en una sesión de desarrollo.

## Antes de empezar

Necesita:

- Una organización de OwnSand con un dispositivo Linux en línea. El dispositivo debe tener la imagen base de Linux y sus límites deben permitir 2 vCPU, 2048 MiB de memoria y 10 GiB de disco. La [guía de inicio rápido de OwnSand](/es/guide/ownsand/quickstart) explica cómo añadir un dispositivo y vincular una cuenta de facturación.
- Acceso de administrador a SandRun en esa organización.
- `git` en su equipo.

## 1. Seleccione su organización

Inicie sesión en [Delino Console](https://console.delino.io). Su organización personal se crea automáticamente. Seleccione la organización propietaria de los dispositivos.

El propietario administra todos los productos. En **Configuración** → **Permisos**, el propietario concede acceso a cada producto a los demás miembros, incluidos los administradores de la organización.

## 2. Compruebe el grupo de dispositivos

SandRun utiliza los dispositivos de OwnSand de la misma organización. No necesita compartir una clave de API de OwnSand con SandRun.

Abra **SandRun** → **Vista general** y compruebe en **Grupo de dispositivos** que el dispositivo Linux esté en línea.

## 3. Crear un perfil de ejecutor

1. Abra **Perfiles de ejecutor** y seleccione **Crear perfil de ejecutor**.
2. Introduzca estos valores y conserve los demás valores predeterminados:

   | Campo                           | Valor                                                         |
   | ------------------------------- | ------------------------------------------------------------- |
   | **Nombre**                      | `linux-dev`                                                   |
   | **Tipo de carga de trabajo**    | **Sesión de desarrollo**                                      |
   | **SO invitado**                 | **Linux**                                                     |
   | **Ruta del espacio de trabajo** | `/root/work`                                                  |
   | **Origen**                      | **Imagen base de OwnSand para el sistema operativo invitado** |
   | **vCPU**                        | `2`                                                           |
   | **Memoria (MiB)**               | `2048`                                                        |
   | **Disco (GiB)**                 | `10`                                                          |

3. Seleccione **Crear perfil**.

La imagen base de Linux de OwnSand solo contiene los comandos básicos de BusyBox. Es suficiente para esta guía. Para trabajar en proyectos reales, [cree una imagen más completa](/es/guide/sandrun/images).

## 4. Crear una clave de API personal

1. Abra **Claves de API** y seleccione **Crear clave de API**.
2. Introduzca un nombre, seleccione un plazo en **Caduca después de** y seleccione **Crear clave**.
3. Copie la clave. La consola solo la muestra una vez. Empieza por `sandrun_`.

## 5. Instalar la CLI

Descargue el archivo correspondiente a su equipo desde las [versiones de la CLI de Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true). El nombre del archivo tiene el formato `delino-<system>-<architecture>`. La versión también incluye `SHA256SUMS` para verificar la descarga.

En Linux y macOS, instale el archivo:

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
delino version
```

En Windows, cambie el nombre de `delino-windows-<architecture>.exe` a `delino.exe` y muévalo a un directorio incluido en su `PATH`.

`delino version` muestra el número de versión.

## 6. Proporcionar la clave a la CLI

Copie el ID de la organización en **OwnSand** → **Configuración**. SandRun usa el mismo ID. El nombre de la URL no es el ID.

En Bash:

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

En zsh, el intérprete de comandos predeterminado de macOS, solo cambia la primera línea:

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

En PowerShell 7.1 o posterior:

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
delino sandrun org use <organization-id>
```

`delino sandrun org use` guarda el ID de la organización como predeterminado. La variable con la clave solo está disponible en la terminal actual.

## 7. Ejecutar un comando

1. Enumere los perfiles para sesiones de desarrollo. La salida incluye `linux-dev`.

   ```sh
   delino sandrun session profiles
   ```

2. Cree una sesión de desarrollo y espere hasta que esté en ejecución:

   ```sh
   delino sandrun session create --wait 10m linux-dev
   ```

   El comando muestra la sesión. El estado es `REQUEST_STATE_RUNNING`. Copie el valor de `dev_session_id`.

3. Abra un directorio de un repositorio de Git y copie sus archivos en la sesión:

   ```sh
   delino sandrun session sync <session-id>
   ```

   La última línea de la salida muestra el número de archivos, por ejemplo `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. Ejecute un comando. Se inicia en el espacio de trabajo, por lo que muestra una lista de sus archivos.

   ```sh
   delino sandrun session exec <session-id> -- ls -l
   ```

5. Elimine la sesión:

   ```sh
   delino sandrun session delete <session-id>
   ```

Si algún paso no da el resultado esperado, consulte [Solución de problemas](/es/guide/sandrun/troubleshooting).

## Siguientes pasos

- [Imágenes de ejecutor](/es/guide/sandrun/images) explica cómo añadir sus herramientas a la imagen.
- [GitHub Actions](/es/guide/sandrun/github-actions) permite conectar una organización de GitHub.
- [Servidor MCP](/es/guide/sandrun/mcp) permite que un agente de programación use sesiones de desarrollo.
