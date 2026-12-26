# Inicio rápido

Esta guía le muestra cómo configurar SandRun y ejecutar un comando en una sesión de desarrollo. Una sesión de desarrollo no requiere una organización de GitHub ni un proveedor de agentes, por lo que es la forma más rápida de comprobar todo el proceso.

## Antes de empezar

Necesita:

- Una organización de OwnSand con un dispositivo Linux en línea. El dispositivo debe tener la imagen base de Linux y sus límites deben permitir 2 vCPU, 2048 MiB de memoria y 10 GiB de disco. La [guía de inicio rápido de OwnSand](/es/guide/ownsand/quickstart) explica cómo añadir un dispositivo y vincular una cuenta de facturación.
- El rol de propietario o administrador en la organización de OwnSand para crear una clave de API.
- `git` en su equipo.

## 1. Crear una organización

1. Abra la [consola de SandRun](https://sandrun.delino.io) y seleccione **Iniciar sesión con Delino**.
2. Seleccione **Crear organización**, introduzca un nombre y seleccione **Crear**.

Usted es el propietario de la nueva organización. La página **Vista general** muestra la tarjeta **Configurar SandRun** con los siguientes pasos.

## 2. Vincular OwnSand

1. En la [consola de OwnSand](https://ownsand.delino.io), abra **Claves de API**, seleccione **Crear clave de API** y copie la clave. Empieza por `osk_`.
2. En la consola de SandRun, abra **Integraciones** y seleccione **Vincular OwnSand**.
3. Introduzca el **ID de la organización de OwnSand** y la **Clave de API de OwnSand**, y seleccione **Vincular**. El ID de la organización es el UUID que aparece en la dirección de la consola de OwnSand después de `/orgs/`.

El vínculo muestra el estado **Activo** y la página **Vista general** muestra sus dispositivos en **Grupo de dispositivos**.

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

Descargue el archivo correspondiente a su equipo desde las [versiones de la CLI de SandRun](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true). El nombre del archivo tiene el formato `sandrun-<system>-<architecture>`. La versión también incluye `SHA256SUMS` para verificar la descarga.

En Linux y macOS, instale el archivo:

```sh
sudo install -m 0755 sandrun-<system>-<architecture> /usr/local/bin/sandrun
sandrun version
```

En Windows, cambie el nombre de `sandrun-windows-<architecture>.exe` a `sandrun.exe` y muévalo a un directorio incluido en su `PATH`.

`sandrun version` muestra el número de versión.

## 6. Proporcionar la clave a la CLI

El ID de la organización es el UUID que aparece en la dirección de la consola de SandRun después de `/orgs/`.

En Bash:

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

En zsh, el intérprete de comandos predeterminado de macOS, solo cambia la primera línea:

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

En PowerShell 7.1 o posterior:

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
sandrun org use <organization-id>
```

`sandrun org use` guarda el ID de la organización como predeterminado. La variable con la clave solo está disponible en la terminal actual.

## 7. Ejecutar un comando

1. Enumere los perfiles para sesiones de desarrollo. La salida incluye `linux-dev`.

   ```sh
   sandrun session profiles
   ```

2. Cree una sesión de desarrollo y espere hasta que esté en ejecución:

   ```sh
   sandrun session create --wait 10m linux-dev
   ```

   El comando muestra la sesión. El estado es `REQUEST_STATE_RUNNING`. Copie el valor de `dev_session_id`.

3. Abra un directorio de un repositorio de Git y copie sus archivos en la sesión:

   ```sh
   sandrun session sync <session-id>
   ```

   La última línea de la salida muestra el número de archivos, por ejemplo `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. Ejecute un comando. Se inicia en el espacio de trabajo, por lo que muestra una lista de sus archivos.

   ```sh
   sandrun session exec <session-id> -- ls -l
   ```

5. Elimine la sesión:

   ```sh
   sandrun session delete <session-id>
   ```

Si algún paso no da el resultado esperado, consulte [Solución de problemas](/es/guide/sandrun/troubleshooting).

## Siguientes pasos

- [Imágenes de ejecutor](/es/guide/sandrun/images) explica cómo añadir sus herramientas a la imagen.
- [GitHub Actions](/es/guide/sandrun/github-actions) permite conectar una organización de GitHub.
- [Sesiones de agentes](/es/guide/sandrun/agent-sessions) permite conectar Claude Code, Cursor o Devin.
- [Servidor MCP](/es/guide/sandrun/mcp) permite que un agente de programación use sesiones de desarrollo.
