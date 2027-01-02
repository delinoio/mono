# Agente del dispositivo

En esta página se enumeran los comandos, los ajustes, los archivos y los códigos de salida de `ownsand-agent`. Ejecute los comandos como root en Linux y macOS, y en una consola con privilegios de administrador en Windows.

## Comandos

| Comando                         | Finalidad                                                                                                |
| ------------------------------- | -------------------------------------------------------------------------------------------------------- |
| `ownsand-agent enroll`          | Añadir el dispositivo mediante aprobación en el navegador o un token de un solo uso                      |
| `ownsand-agent run`             | Ejecutar el agente. El servicio utiliza este comando                                                     |
| `ownsand-agent status`          | Mostrar el registro, la conexión, las comprobaciones, los sandboxes, las instantáneas y la actualización |
| `ownsand-agent impact`          | Enumerar en formato JSON los sandboxes y los datos locales afectados por una eliminación                 |
| `ownsand-agent image install`   | Descargar la imagen firmada de Linux o conservar la existente si está completa                           |
| `ownsand-agent image build`     | Crear la imagen base de macOS o Windows                                                                  |
| `ownsand-agent reset --yes`     | Eliminar todos los datos locales y la clave del dispositivo                                              |
| `ownsand-agent service print`   | Mostrar la definición del servicio sin realizar cambios                                                  |
| `ownsand-agent service install` | Instalar la definición del servicio                                                                      |
| `ownsand-agent version`         | Mostrar la versión                                                                                       |

Todos los comandos admiten `--state-dir <directory>` y `--no-color`. La variable `NO_COLOR` también desactiva el color.

### enroll

Ejecute `ownsand-agent enroll` en un terminal. Sin una opción de token, una sesión de terminal inicia la aprobación en el navegador, mientras que una entrada redirigida lee una línea como token de registro. Abra el enlace en un dispositivo de confianza, inicie sesión y elija la organización. Compruebe el nombre y la plataforma del dispositivo. Introduzca el código del terminal y apruebe la solicitud en un plazo de 10 minutos. Apruebe únicamente las solicitudes que haya iniciado usted. Solo el propietario y los [administradores](/es/guide/ownsand/organizations#roles) de OwnSand pueden aprobar un dispositivo. Si el enlace caduca, vuelva a ejecutar el comando.

Para usar SSH sin terminal, utilice `--browser` para mostrar el enlace. Para automatizar el proceso, cree un token de un solo uso en **Tokens de registro** y páselo al comando mediante una canalización, o utilice `--token-file`. Para pegar un token en un terminal, utilice `--token-stdin`.

| Opción          | Valor predeterminado                  | Significado                                              |
| --------------- | ------------------------------------- | -------------------------------------------------------- |
| `--browser`     | desactivado                           | Forzar la aprobación en el navegador y mostrar el enlace |
| `--token-stdin` | desactivado                           | Leer el token de registro de la entrada estándar         |
| `--token-file`  | ninguno                               | Archivo que contiene el token                            |
| `--name`        | Nombre de host del equipo             | Nombre del dispositivo en OwnSand                        |
| `--api-url`     | `https://ownsand-relay.api.delino.io` | Dirección del plano de control                           |

No puede pasar el token como argumento, ya que otros usuarios locales pueden leer los argumentos de un proceso. Si la red falla durante el registro, vuelva a ejecutar el comando con el mismo token. Cada token permite añadir un dispositivo.

No puede cambiar el nombre de un dispositivo después de registrarlo.

### image build

Las opciones se enumeran en [Dispositivos macOS](/es/guide/ownsand/macos-devices#macos-base-image) y [Dispositivos Windows](/es/guide/ownsand/windows-devices#windows-base-image).

### status

`status` lee archivos locales, por lo que funciona incluso cuando el servicio no está en ejecución. La línea `Connection` indica cuándo se registraron los datos de conexión. En un dispositivo Linux, la salida tiene este aspecto:

```text
Enrollment: enrolled (device <device-id>, organization <organization-id>)
Control plane: https://ownsand-relay.api.delino.io
Connection: connected (as of 2026-01-15 09:30:12)
Agent: 0.4.0, runtime firecracker
Update: up to date
Capabilities: guest OSes linux; base images linux (reported 2026-01-15 09:30:10)
  kvm-access: passed (/dev/kvm is readable and writable)
  firecracker-binary: passed (Firecracker v1.17.0)
  firecracker-jail: passed (Linux capabilities for per-VM chroot, namespaces and identity are present)
  linux-base-image: passed (kernel and root file system are present)
  outbound-network: passed (CAP_NET_ADMIN, ip and nft for tap devices and nftables)
Sandboxes: 2 records
Snapshots: 1
```

En [Solución de problemas](/es/guide/ownsand/troubleshooting#device-checks) se explica cada comprobación.

## Variables de entorno {#environment-variables}

Defina las variables al ejecutar `service install`. El comando copia en la definición del servicio todas las variables que tengan un valor. Si cambia alguna variable más adelante, vuelva a ejecutar `service install` y reinicie el servicio. En Windows, si el servicio ya está instalado, no se puede volver a ejecutar `service install`, por lo que primero debe eliminar el servicio.

| Variable                             | Valor predeterminado                                                   | Significado                                                                                        |
| ------------------------------------ | ---------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------- |
| `OWNSAND_AGENT_STATE_DIR`            | Consulte [Archivos](#files)                                            | Directorio de todos los datos del agente                                                           |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                 | `debug`, `info`, `warn` o `error`                                                                  |
| `OWNSAND_AGENT_MEMORY_STATE_PAUSE`   | `false`                                                                | Intentar [guardar la memoria en disco al pausar](/es/guide/ownsand/sandboxes#pause) (experimental) |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `firecracker` en `PATH`                                                | Ejecutable de Firecracker (Linux)                                                                  |
| `OWNSAND_AGENT_LINUX_KERNEL`         | `images/linux/vmlinux` en el directorio de estado                      | Kernel de la imagen de Linux                                                                       |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | `images/linux/rootfs.ext4` en el directorio de estado                  | Sistema de archivos raíz de la imagen de Linux                                                     |
| `OWNSAND_AGENT_API_URL`              | La dirección utilizada durante el registro                             | Dirección del plano de control                                                                     |
| `OWNSAND_AGENT_RUNTIME`              | `firecracker` en Linux, `virtualization` en macOS, `hyperv` en Windows | Programa que ejecuta las máquinas virtuales                                                        |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`               | Lista de versiones para las actualizaciones                                                        |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | Ninguna                                                                | Claves públicas adicionales para las actualizaciones, separadas por comas                          |

No es necesario cambiar las últimas cuatro variables. El valor `process` de `OWNSAND_AGENT_RUNTIME` se utiliza para probar el propio OwnSand. Solo lo aceptan las compilaciones de desarrollo del agente, porque ejecuta los comandos directamente en el host, sin aislamiento. Un agente publicado no se inicia con este valor.

## Archivos {#files}

| Contenido           | Linux                                       | macOS                                                  | Windows                             |
| ------------------- | ------------------------------------------- | ------------------------------------------------------ | ----------------------------------- |
| Datos del agente    | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent`      |
| Registro del agente | Registro de systemd                         | `/Library/Logs/ownsand-agent.log`                      | `agent.log` en los datos del agente |
| Servicio            | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | Servicio `ownsand-agent`            |

Los datos del agente incluyen la clave del dispositivo, los discos de los sandboxes, las instantáneas y las imágenes base. Solo root o, en Windows, `SYSTEM` y los administradores pueden leerlos. No haga una copia de seguridad de `identity.json` para restaurarla en otro equipo, ya que dos equipos no pueden compartir una misma identidad de dispositivo.

El registro está en formato JSON. No contiene comandos, salidas de comandos, contenidos de archivos ni credenciales.

## Códigos de salida

| Código | Significado                                                                            |
| ------ | -------------------------------------------------------------------------------------- |
| `0`    | Operación correcta                                                                     |
| `1`    | Error                                                                                  |
| `2`    | Comando, opción o ajuste no válido                                                     |
| `3`    | El dispositivo no está registrado. El servicio no se reinicia tras recibir este código |
