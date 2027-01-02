# Solución de problemas

Busque el mensaje o el síntoma y aplique la solución. Empiece con estos comandos:

- En el dispositivo: ejecute `ownsand-agent status` como root o administrador. A continuación, consulte el [registro del agente](/es/guide/ownsand/agent#files).
- En su equipo: vuelva a ejecutar el comando de la CLI con `--verbose`.

## Registro de dispositivos {#enrollment}

| Mensaje                                                             | Causa y solución                                                                                                                                                                                                    |
| ------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid enrollment token`                                          | El token es incorrecto, ha caducado, se ha revocado o ya se ha utilizado. Cree uno nuevo                                                                                                                            |
| `the enrollment token is empty`                                     | Ha pulsado Intro sin introducir un token o el archivo del token está vacío                                                                                                                                          |
| `enrollment link expired or closed. Run ownsand-agent enroll again` | No se aprobó el enlace en un plazo de 10 minutos, o ya no está disponible. Vuelva a ejecutar el comando y apruebe el enlace nuevo                                                                                   |
| `this device is already enrolled; run ... reset first`              | El equipo pertenece a una organización. Elimínelo de esa organización y [restablezca el dispositivo](/es/guide/ownsand/manage-devices#reset)                                                                        |
| `billing account required` o `billing blocked`                      | La organización no puede añadir dispositivos en este momento. Consulte [Facturación](#billing)                                                                                                                      |
| `enrollment timed out`, `connection refused` o `no such host`       | El dispositivo no puede conectarse a `ownsand-relay.api.delino.io` a través del puerto TCP 443. Compruebe el [cortafuegos](/es/guide/ownsand/networking#firewall) y vuelva a ejecutar el comando con el mismo token |
| `permission denied` para el directorio de estado                    | Ejecute el comando como root o administrador                                                                                                                                                                        |

## El dispositivo está sin conexión {#offline}

1. Compruebe que el servicio esté en ejecución. Use los comandos para [Linux](/es/guide/ownsand/linux-devices#service), [macOS](/es/guide/ownsand/macos-devices#service) o [Windows](/es/guide/ownsand/windows-devices#service).
2. Consulte las últimas líneas del registro.

| Mensaje del registro o síntoma                             | Causa y solución                                                                                                                                                                         |
| ---------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is not enrolled`                               | El dispositivo no está registrado o se ha eliminado. El servicio se detiene con el código 3. Registre el dispositivo e inicie el servicio                                                |
| `open state directory failed`                              | El agente no puede usar su directorio de datos. Compruebe que esté en un disco disponible y que solo root o los administradores sean sus propietarios                                    |
| `sandbox runtime unavailable`                              | Consulte el campo `error` del mensaje. Si ha definido `OWNSAND_AGENT_RUNTIME`, elimine la variable y vuelva a instalar el servicio                                                       |
| `invalid OWNSAND_AGENT_LOG_LEVEL`                          | Use `debug`, `info`, `warn` o `error` y vuelva a instalar el servicio                                                                                                                    |
| Errores de conexión recurrentes                            | Un cortafuegos bloquea el puerto TCP 443 o un proxy no admite HTTP/2 de extremo a extremo                                                                                                |
| El dispositivo se conecta y se desconecta repetidamente    | Es posible que dos equipos tengan la misma identidad, por ejemplo, después de copiar un disco. [Restablezca](/es/guide/ownsand/manage-devices#reset) uno de ellos y vuelva a registrarlo |
| El dispositivo es un portátil o un Mac que entra en reposo | Desactive el modo de reposo                                                                                                                                                              |

## Comprobaciones del dispositivo {#device-checks}

`ownsand-agent status` muestra las comprobaciones del dispositivo. Una comprobación con el estado `failed` limita los sandboxes que el dispositivo puede ejecutar.

| Comprobación                 | Dispositivo | Solución                                                                                                                                                                                     |
| ---------------------------- | ----------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `kvm-access`                 | Linux       | `/dev/kvm` no existe o no es accesible. Habilite la virtualización en el firmware o la virtualización anidada en la nube. Asegúrese de que el módulo KVM del kernel esté cargado             |
| `firecracker-binary`         | Linux       | Instale Firecracker `v1.17.0` en un directorio incluido en el `PATH` del servicio, como `/usr/local/bin`                                                                                     |
| `firecracker-jail`           | Linux       | El agente no puede aislar Firecracker. Ejecute el servicio como root con todas sus capacidades, como hace la [definición de servicio proporcionada](/es/guide/ownsand/linux-devices#service) |
| `outbound-network`           | Linux       | Instale los programas que se indican en los detalles (`ip` o `nft`) y ejecute el servicio como root. Los sandboxes con el modo de red `none` siguen funcionando                              |
| `linux-base-image`           | Todos       | Ejecute `ownsand-agent image install` o copie sus propios `vmlinux` y `rootfs.ext4` en el [directorio de imágenes](/es/guide/ownsand/base-images#linux-image)                                |
| `virtualization-framework`   | macOS       | El Mac no puede iniciar máquinas virtuales, por ejemplo, porque él mismo es una máquina virtual                                                                                              |
| `virtualization-entitlement` | macOS       | Falta la firma del agente o se ha modificado. Vuelva a instalar el archivo original de la versión publicada                                                                                  |
| `macos-base-image`           | macOS       | Solo es necesario para los sandboxes de macOS. [Cree la imagen](/es/guide/ownsand/macos-devices#macos-base-image)                                                                            |
| `hyper-v`                    | Windows     | Habilite Hyper-V y reinicie el equipo. Ejecute el agente como servicio o desde una consola con privilegios elevados                                                                          |
| `windows-base-image`         | Windows     | Solo es necesario para los sandboxes de Windows. [Cree la imagen](/es/guide/ownsand/windows-devices#windows-base-image)                                                                      |

Si el estado muestra `Capabilities: unknown`, el agente en ejecución aún no se ha conectado.

## Ningún dispositivo puede ejecutar el sandbox {#placement-errors}

El mensaje empieza por `no device can run the sandbox:` y termina con un motivo. Si hay más de un dispositivo, el mensaje solo muestra un motivo.

Los siguientes motivos tienen el código `failed_precondition`. Modifique la solicitud o el dispositivo:

| Motivo                                                                                                                                                              | Solución                                                                                                                            |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| `no enrolled device`                                                                                                                                                | Añada un dispositivo                                                                                                                |
| `the request has more vCPUs than the device vCPU limit`, `the request needs more memory than the device limit`, `the request needs more disk than the device limit` | Solicite menos recursos o aumente los [límites](/es/guide/ownsand/manage-devices#limits). Los límites de un dispositivo nuevo son 0 |
| `the device has not built the base image`                                                                                                                           | Instale la imagen base en el dispositivo                                                                                            |
| `the device does not support the guest OS`, `the device does not support macOS guests`                                                                              | Use un dispositivo de la [lista de dispositivos compatibles](/es/guide/ownsand) o corrija una comprobación fallida                  |
| `the request needs more disk than a Hyper-V Linux guest supports`, `the request needs more disk than a Hyper-V Windows guest supports`                              | Solicite un disco más pequeño. En un dispositivo Windows, el disco de un sandbox de Linux puede tener como máximo 2040 GiB          |
| `the device cannot provide outbound networking`                                                                                                                     | Corrija la comprobación `outbound-network` o use `--network none`                                                                   |
| `Windows guests require NONE networking`                                                                                                                            | Use `--network none`                                                                                                                |
| `macOS guests need an Apple silicon Mac`                                                                                                                            | Use un dispositivo Mac                                                                                                              |
| `host OS does not match`, `architecture does not match`                                                                                                             | Cambie `--os` o `--arch`                                                                                                            |
| `the snapshot is not on this device and is not exported`                                                                                                            | Exporte la instantánea o elimine `--device`                                                                                         |
| `the snapshot needs a device with the same OS and architecture`                                                                                                     | Use un dispositivo como el original                                                                                                 |
| `the device does not support the snapshot's macOS hardware model`                                                                                                   | Use el Mac original o cree la instantánea en el otro Mac                                                                            |
| `the device lacks the virtualization entitlement`                                                                                                                   | Vuelva a instalar el agente original para macOS                                                                                     |

Los siguientes motivos tienen el código `unavailable`. Vuelva a intentarlo más tarde:

| Motivo                                                                                                                               | Solución                                                                                                                                                                                                    |
| ------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is offline`                                                                                                              | Consulte [El dispositivo está sin conexión](#offline)                                                                                                                                                       |
| `the device paused new work`                                                                                                         | El dispositivo ha pausado localmente los trabajos nuevos (por ejemplo, desde una aplicación de escritorio local como Lino). Reanúdelo en ese dispositivo cuando vuelva a estar listo para aceptar sandboxes |
| `running sandboxes hold the vCPU capacity`, `running sandboxes hold the memory capacity`, `running sandboxes hold the disk capacity` | Espere o elimine sandboxes. Los sandboxes en pausa también consumen capacidad                                                                                                                               |
| `the device does not have enough free disk space`                                                                                    | Elimine instantáneas o libere espacio en el disco del dispositivo                                                                                                                                           |
| `the host has insufficient available memory`                                                                                         | El equipo tiene menos memoria libre de la que necesita el sandbox. Cierre programas en el dispositivo o solicite menos memoria                                                                              |
| `the device already runs two macOS guests`                                                                                           | Espere o elimine un sandbox de macOS                                                                                                                                                                        |
| `a running sandbox uses the macOS machine identifier of the snapshot`                                                                | Solo se puede ejecutar a la vez un sandbox de macOS derivado del mismo original. Espere o elimine el otro                                                                                                   |
| `the device has not reported its capabilities`                                                                                       | El agente se ha conectado hace poco. Vuelva a intentarlo en un minuto                                                                                                                                       |
| `the device is draining for an agent update`, `the device is installing an agent update`, `the device runs a revoked agent version`  | Espere a que finalicen los sandboxes actuales y se instale la [actualización](/es/guide/ownsand/manage-devices#updates)                                                                                     |

El error `device not found` significa que `--device` especifica un dispositivo que no existe en esta organización.

## El sandbox finaliza con «Error de creación» {#create-failed}

OwnSand no envía la causa a la consola ni a la CLI. Busque `sandbox create failed` y el ID del sandbox en el registro del agente. En un dispositivo Linux:

```sh
sudo journalctl -u ownsand-agent | grep 'sandbox create failed' | tail
```

Causas habituales:

- **El disco es demasiado pequeño.** El registro contiene `the Linux base image needs at least` o `the snapshot disk needs at least` y el tamaño. Solicite un disco más grande. Para un sandbox de macOS o Windows, compare el tamaño del disco con el de la imagen.
- **El sistema invitado no responde.** El sandbox permanece un tiempo en estado de creación y después falla. En su propia imagen de Linux, compruebe que `/sbin/init` sea el programa auxiliar del sistema invitado, que dicho programa sea un ejecutable estático para la arquitectura del dispositivo y que la imagen no tenga tabla de particiones.
- **No se puede preparar la jail.** En Linux, el directorio de estado está en un sistema de archivos montado con `noexec` o `nodev`, o Firecracker no es un ejecutable estático. Consulte [Jail de Firecracker](/es/guide/ownsand/linux-devices#jail).
- **No se puede iniciar la red.** En Linux, una interfaz del dispositivo usa una dirección del intervalo `172.30.0.0/16` o `nft` ha notificado un error. Pruebe con `--network none`.
- **El dispositivo no tiene espacio libre en disco o se ha modificado un límite.** Compruebe el espacio libre en disco y los límites del dispositivo.
- **Ha fallado la descarga de una instantánea exportada.** Compruebe que el dispositivo pueda conectarse a `*.r2.cloudflarestorage.com`.

## El sandbox finaliza de forma inesperada {#ended}

| Motivo                         | Causa y solución                                                                                                                                                                 |
| ------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **TTL de inactividad agotado** | No se ha ejecutado ningún comando ni se ha copiado ningún archivo. Un proceso en segundo plano no cuenta. Use un TTL de inactividad más largo o mantenga un comando en ejecución |
| **TTL máximo agotado**         | El sandbox ha alcanzado su límite de duración. El tiempo en pausa también cuenta                                                                                                 |
| **Perdido en el dispositivo**  | Se ha reiniciado el agente o el dispositivo, una actualización del sistema operativo ha reiniciado el equipo o el sistema del sandbox ha fallado o se ha apagado                 |
| **Dispositivo retirado**       | Un administrador ha eliminado el dispositivo                                                                                                                                     |

## Comandos y archivos {#operations}

| Mensaje                                                                                                       | Causa y solución                                                                                                                                                                         |
| ------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the command could not start (program-not-found)`                                                             | El programa no existe en el sandbox o no está en el `PATH`. La imagen pequeña de Linux solo incluye BusyBox                                                                              |
| `program interpreter is not available`                                                                        | El programa necesita bibliotecas compartidas o un intérprete que la imagen no incluye. Use una [imagen más grande](/es/guide/ownsand/larger-linux-image)                                 |
| `the command could not start (permission-denied)`                                                             | El archivo no es ejecutable. Establezca el modo con `file write --mode 0755`                                                                                                             |
| `sandbox is not in a state that allows this request`                                                          | El sandbox está en pausa o está finalizando. Si está en pausa, reanúdelo                                                                                                                 |
| `Sandbox <id> is paused; waiting until it resumes. ...`                                                       | `sandbox exec` está esperando a un sandbox en pausa. Reanude el sandbox o pulse Ctrl+C                                                                                                   |
| `operation expired, or the caller's clock may be behind`, `operation ID is more than 5 minutes in the future` | Los relojes de su equipo y del dispositivo no están sincronizados. El reloj de su equipo puede tener como máximo 15 minutos de retraso o 5 minutos de adelanto. Corrija la hora en ambos |
| `write: parent directory does not exist`                                                                      | Cree primero el directorio con un comando                                                                                                                                                |
| `write: target is a directory`                                                                                | Indique la ruta completa del archivo, no la del directorio                                                                                                                               |
| `read: path is not a regular file`                                                                            | Empaquete el directorio con `tar` y lea el archivo resultante                                                                                                                            |
| `no space left on the guest disk`                                                                             | Elimine archivos o cree un sandbox con un disco más grande. Una lectura también necesita espacio para una copia                                                                          |
| `warning: output was lost`                                                                                    | El comando ha generado más datos de salida de los que la conexión podía transferir. Guarde la salida en un archivo                                                                       |
| `data path: ...` y código de salida 255                                                                       | Ha fallado la conexión. Antes de volver a ejecutar el comando, compruebe en el sandbox si ya se ha ejecutado                                                                             |
| Cada comando tarda unos 10 segundos en iniciarse                                                              | La conexión directa falla antes de que se use la retransmisión. Permita el tráfico UDP o establezca `OWNSAND_TRANSPORT=relay`                                                            |

## Pausa, reanudación, instantáneas y plantillas {#snapshots}

| Mensaje                                                                                                  | Causa y solución                                                                                     |
| -------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------- |
| `the agent did not confirm the sandbox command`, `the agent did not confirm the requested sandbox state` | El dispositivo no ha respondido en 60 segundos. Consulte el estado del sandbox y vuelva a intentarlo |
| `the sandbox's device is offline`, `the sandbox's device has no live agent channel`                      | Consulte [El dispositivo está sin conexión](#offline)                                                |
| `PauseSandbox is not allowed in state ...` y mensajes similares                                          | El sandbox no está en ejecución ni en pausa                                                          |
| `only a ready snapshot can be exported`, `only a ready snapshot can back a template`                     | Espere a que la instantánea esté lista. Si ha fallado, cree una nueva                                |
| `a template references the snapshot`                                                                     | Elimine primero la plantilla                                                                         |
| `a template with this name already exists`                                                               | Use otro nombre                                                                                      |
| `no device that holds the snapshot has a live agent channel`                                             | El dispositivo que contiene la instantánea está sin conexión                                         |
| `invalid resources.disk_gib: must be at least the snapshot's disk size`                                  | Solicite un disco más grande                                                                         |

## Acceso {#access}

| Mensaje                                                    | Causa y solución                                                                                                                                |
| ---------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'delino login' or set OWNSAND_API_KEY` | Defina [`OWNSAND_API_KEY`](/es/guide/ownsand/cli#sign-in)                                                                                       |
| `this command needs an organization`                       | Defina `OWNSAND_ORG` o use `--org`                                                                                                              |
| `invalid organization_id: must be a canonical UUID v7`     | Copie el ID de la organización desde **Configuración**. El nombre de la organización no sirve                                                   |
| `unauthenticated: invalid API key`                         | La clave es incorrecta o se ha revocado. OwnSand revoca una clave personal cuando su titular deja la organización                               |
| `not_found: organization not found`                        | La clave pertenece a una organización distinta de la indicada en `OWNSAND_ORG`, o el titular de una clave personal ya no tiene acceso a OwnSand |
| `permission_denied: API keys cannot perform this action`   | El comando requiere un usuario con la sesión iniciada. Use la consola                                                                           |
| `rate limit exceeded`                                      | Se han enviado demasiadas solicitudes no válidas o demasiado seguidas. Espere y compruebe la clave                                              |

## Facturación {#billing}

| Mensaje                    | Causa                                                                                                                                                               | Efecto                                                                                                                                                                                 |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `billing account required` | No hay ninguna cuenta de facturación vinculada                                                                                                                      | No puede crear ni reanudar sandboxes, crear grupos precalentados ni aumentar su número objetivo, crear instantáneas, plantillas o tokens, exportar instantáneas ni añadir dispositivos |
| `billing blocked`          | La suscripción no está activa o el saldo es igual o inferior a 0                                                                                                    | El mismo efecto                                                                                                                                                                        |
| `billing suspended`        | Una de estas causas ha persistido durante 3 días, o se volvió a desvincular una cuenta de facturación antes de que pasaran 30 días desde la desvinculación anterior | OwnSand también pone en pausa los sandboxes en ejecución y rechaza los comandos y las operaciones con archivos                                                                         |

En [Delino Accounts](https://accounts.delino.io), vincule la organización o renueve la suscripción y recargue el saldo. OwnSand detecta el cambio al cabo de un minuto aproximadamente. A continuación, reanuda los sandboxes que puso en pausa, siempre que no hayan alcanzado su TTL máximo. Las lecturas y las eliminaciones siempre funcionan. No vuelva a intentar una solicitud rechazada hasta que se haya solucionado el problema de facturación.

`delino ownsand billing status` muestra el estado actual.

## Obtener ayuda

Si no puede solucionar el problema, abra una incidencia en [el repositorio de GitHub](https://github.com/delinoio/mono/issues). Incluya las versiones del agente y del sistema operativo, el mensaje y el ID del sandbox o del dispositivo. No incluya claves de API ni tokens de registro.
