# Solución de problemas

Busca el mensaje o el síntoma y aplica la solución. Empieza con estos comandos:

- En el dispositivo: ejecuta `ownsand-agent status` como root o administrador. A continuación, consulta el [registro del agente](/es/guide/ownsand/agent#files).
- En tu equipo: vuelve a ejecutar el comando de la CLI con `--verbose`.

## Registro de dispositivos {#enrollment}

| Mensaje                                                       | Causa y solución                                                                                                                                                                                                    |
| ------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid enrollment token`                                    | El token es incorrecto, ha caducado, se ha revocado o ya se ha utilizado. Crea uno nuevo                                                                                                                            |
| `the enrollment token is empty`                               | Has pulsado Intro sin introducir un token o el archivo del token está vacío                                                                                                                                         |
| `this device is already enrolled; run ... reset first`        | El equipo pertenece a una organización. Elimínalo de esa organización y [restablece el dispositivo](/es/guide/ownsand/manage-devices#reset)                                                                         |
| `billing account required` o `billing blocked`                | La organización no puede añadir dispositivos en este momento. Consulta [Facturación](#billing)                                                                                                                      |
| `enrollment timed out`, `connection refused` o `no such host` | El dispositivo no puede conectarse a `ownsand-relay.api.delino.io` a través del puerto TCP 443. Comprueba el [cortafuegos](/es/guide/ownsand/networking#firewall) y vuelve a ejecutar el comando con el mismo token |
| `permission denied` para el directorio de estado              | Ejecuta el comando como root o administrador                                                                                                                                                                        |

## El dispositivo está sin conexión {#offline}

1. Comprueba que el servicio esté en ejecución. Usa los comandos para [Linux](/es/guide/ownsand/linux-devices#service), [macOS](/es/guide/ownsand/macos-devices#service) o [Windows](/es/guide/ownsand/windows-devices#service).
2. Consulta las últimas líneas del registro.

| Mensaje del registro o síntoma                             | Causa y solución                                                                                                                                                                        |
| ---------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is not enrolled`                               | El dispositivo no está registrado o se ha eliminado. El servicio se detiene con el código 3. Registra el dispositivo e inicia el servicio                                               |
| `open state directory failed`                              | El agente no puede usar su directorio de datos. Comprueba que esté en un disco disponible y que solo root o los administradores sean sus propietarios                                   |
| `sandbox runtime unavailable`                              | Consulta el campo `error` del mensaje. Si has definido `OWNSAND_AGENT_RUNTIME`, elimina la variable y vuelve a instalar el servicio                                                     |
| `config: invalid OWNSAND_AGENT_LOG_LEVEL`                  | Usa `debug`, `info`, `warn` o `error` y vuelve a instalar el servicio                                                                                                                   |
| Errores de conexión recurrentes                            | Un cortafuegos bloquea el puerto TCP 443 o un proxy no admite HTTP/2 de extremo a extremo                                                                                               |
| El dispositivo se conecta y se desconecta repetidamente    | Es posible que dos equipos tengan la misma identidad, por ejemplo, después de copiar un disco. [Restablece](/es/guide/ownsand/manage-devices#reset) uno de ellos y vuelve a registrarlo |
| El dispositivo es un portátil o un Mac que entra en reposo | Desactiva el modo de reposo                                                                                                                                                             |

## Comprobaciones del dispositivo {#device-checks}

`ownsand-agent status` muestra las comprobaciones del dispositivo. Una comprobación con el estado `failed` limita los entornos aislados que el dispositivo puede ejecutar.

| Comprobación                 | Dispositivo | Solución                                                                                                                                                                         |
| ---------------------------- | ----------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `kvm-access`                 | Linux       | `/dev/kvm` no existe o no es accesible. Habilita la virtualización en el firmware o la virtualización anidada en la nube. Asegúrate de que el módulo KVM del kernel esté cargado |
| `firecracker-binary`         | Linux       | Instala Firecracker `v1.17.0` en un directorio incluido en el `PATH` del servicio, como `/usr/local/bin`                                                                         |
| `outbound-network`           | Linux       | Instala los programas que se indican en los detalles (`ip` o `nft`) y ejecuta el servicio como root. Los entornos aislados con el modo de red `none` siguen funcionando          |
| `linux-base-image`           | Todos       | Copia `vmlinux` y `rootfs.ext4` en el [directorio de imágenes](/es/guide/ownsand/base-images#linux-image)                                                                        |
| `virtualization-framework`   | macOS       | El Mac no puede iniciar máquinas virtuales, por ejemplo, porque él mismo es una máquina virtual                                                                                  |
| `virtualization-entitlement` | macOS       | Falta la firma del agente o se ha modificado. Vuelve a instalar el archivo original de la versión publicada                                                                      |
| `macos-base-image`           | macOS       | Solo es necesario para los entornos aislados de macOS. [Crea la imagen](/es/guide/ownsand/macos-devices#macos-base-image)                                                        |
| `hyper-v`                    | Windows     | Habilita Hyper-V y reinicia el equipo. Ejecuta el agente como servicio o desde una consola con privilegios elevados                                                              |
| `windows-base-image`         | Windows     | Solo es necesario para los entornos aislados de Windows. [Crea la imagen](/es/guide/ownsand/windows-devices#windows-base-image)                                                  |

Si el estado muestra `Capabilities: unknown`, el agente en ejecución aún no se ha conectado.

## Ningún dispositivo puede ejecutar el entorno aislado {#placement-errors}

El mensaje empieza por `no device can run the sandbox:` y termina con un motivo. Si hay más de un dispositivo, el mensaje solo muestra un motivo.

Los siguientes motivos tienen el código `failed_precondition`. Modifica la solicitud o el dispositivo:

| Motivo                                                                                                                                                              | Solución                                                                                                                            |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| `no enrolled device`                                                                                                                                                | Añade un dispositivo                                                                                                                |
| `the request has more vCPUs than the device vCPU limit`, `the request needs more memory than the device limit`, `the request needs more disk than the device limit` | Solicita menos recursos o aumenta los [límites](/es/guide/ownsand/manage-devices#limits). Los límites de un dispositivo nuevo son 0 |
| `the device has not built the base image`                                                                                                                           | Instala la imagen base en el dispositivo                                                                                            |
| `the device does not support the guest OS`                                                                                                                          | Usa un dispositivo de la [lista de dispositivos compatibles](/es/guide/ownsand) o corrige una comprobación fallida                  |
| `the device cannot provide outbound networking`                                                                                                                     | Corrige la comprobación `outbound-network` o usa `--network none`                                                                   |
| `Windows guests require NONE networking`                                                                                                                            | Usa `--network none`                                                                                                                |
| `macOS guests need an Apple silicon Mac`                                                                                                                            | Usa un Mac                                                                                                                          |
| `host OS does not match`, `architecture does not match`                                                                                                             | Cambia `--os` o `--arch`                                                                                                            |
| `the snapshot is not on this device and is not exported`                                                                                                            | Exporta la instantánea o elimina `--device`                                                                                         |
| `the snapshot needs a device with the same OS and architecture`                                                                                                     | Usa un dispositivo con las mismas características que el original                                                                   |
| `the device does not support the snapshot's macOS hardware model`                                                                                                   | Usa el Mac original o crea la instantánea en el otro Mac                                                                            |
| `the device lacks the virtualization entitlement`                                                                                                                   | Vuelve a instalar el agente original para macOS                                                                                     |

Los siguientes motivos tienen el código `unavailable`. Vuelve a intentarlo más tarde:

| Motivo                                                                                                                              | Solución                                                                                                                        |
| ----------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `the device is offline`                                                                                                             | Consulta [El dispositivo está sin conexión](#offline)                                                                           |
| `running sandboxes hold the vCPU capacity` y los mensajes equivalentes para la memoria y el disco                                   | Espera o elimina entornos aislados. Los entornos aislados en pausa también consumen capacidad                                   |
| `the device has not enough free disk`                                                                                               | Elimina instantáneas o libera espacio en el disco del dispositivo                                                               |
| `the device runs two macOS guests`                                                                                                  | Espera o elimina un entorno aislado de macOS                                                                                    |
| `a running sandbox uses the macOS machine identifier of the snapshot`                                                               | Solo se puede ejecutar a la vez un entorno aislado de macOS derivado del mismo original. Espera o elimina el otro               |
| `the device has not reported its capabilities`                                                                                      | El agente se ha conectado hace poco. Vuelve a intentarlo en un minuto                                                           |
| `the device is draining for an agent update`, `the device is installing an agent update`, `the device runs a revoked agent version` | Espera a que finalicen los entornos aislados actuales y se instale la [actualización](/es/guide/ownsand/manage-devices#updates) |

El error `device not found` significa que `--device` especifica un dispositivo que no existe en esta organización.

## El entorno aislado finaliza con «Create failed» {#create-failed}

OwnSand no envía la causa a la consola ni a la CLI. Busca `sandbox create failed` y el ID del entorno aislado en el registro del agente. En un dispositivo Linux:

```sh
sudo journalctl -u ownsand-agent | grep 'sandbox create failed' | tail
```

Causas habituales:

- **El disco es demasiado pequeño.** El registro contiene `the Linux base image needs at least` o `the snapshot disk needs at least` y el tamaño. Solicita un disco más grande. Para un entorno aislado de macOS o Windows, compara el tamaño del disco con el de la imagen.
- **El sistema invitado no responde.** El entorno aislado permanece en estado de creación durante un tiempo prolongado y después falla. En tu propia imagen de Linux, comprueba que `/sbin/init` sea el programa auxiliar del sistema invitado, que dicho programa sea un ejecutable estático para la arquitectura del dispositivo y que la imagen no tenga tabla de particiones.
- **No se puede iniciar la red.** En Linux, una interfaz del dispositivo usa una dirección del intervalo `172.30.0.0/16` o `nft` ha notificado un error. Prueba con `--network none`.
- **El dispositivo no tiene espacio libre en disco** o se ha modificado un límite al mismo tiempo.
- **Ha fallado la descarga de una instantánea exportada.** Comprueba que el dispositivo pueda conectarse a `*.r2.cloudflarestorage.com`.

## El entorno aislado finaliza de forma inesperada {#ended}

| Motivo                               | Causa y solución                                                                                                                                                               |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **Ha vencido el TTL de inactividad** | No se ha ejecutado ningún comando ni se ha copiado ningún archivo. Un proceso en segundo plano no cuenta. Usa un TTL de inactividad más largo o mantén un comando en ejecución |
| **Ha vencido el TTL máximo**         | El entorno aislado ha alcanzado su límite de duración. El tiempo en pausa también cuenta                                                                                       |
| **Se ha perdido en el dispositivo**  | Se ha reiniciado el agente o el dispositivo, una actualización del sistema operativo ha reiniciado el equipo o el sistema del entorno aislado ha fallado o se ha apagado       |
| **Dispositivo eliminado**            | Un administrador ha eliminado el dispositivo                                                                                                                                   |

## Comandos y archivos {#operations}

| Mensaje                                                                                                       | Causa y solución                                                                                                                                                                         |
| ------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the command could not start (program-not-found)`                                                             | El programa no existe en el entorno aislado o no está en el `PATH`. La imagen pequeña de Linux solo incluye BusyBox                                                                      |
| `program interpreter is not available`                                                                        | El programa necesita bibliotecas compartidas o un intérprete que la imagen no incluye. Usa una [imagen más grande](/es/guide/ownsand/larger-linux-image)                                 |
| `the command could not start (permission-denied)`                                                             | El archivo no es ejecutable. Establece el modo con `file write --mode 0755`                                                                                                              |
| `sandbox is not in a state that allows this request`                                                          | El entorno aislado está en pausa o está finalizando. Reanúdalo                                                                                                                           |
| `operation expired, or the caller's clock may be behind`, `operation ID is more than 5 minutes in the future` | Los relojes de tu equipo y del dispositivo no están sincronizados. El reloj de tu equipo puede tener como máximo 15 minutos de retraso o 5 minutos de adelanto. Corrige la hora en ambos |
| `write: parent directory does not exist`                                                                      | Crea primero el directorio con un comando                                                                                                                                                |
| `write: target is a directory`                                                                                | Indica la ruta completa del archivo, no la del directorio                                                                                                                                |
| `read: path is not a regular file`                                                                            | Empaqueta el directorio con `tar` y lee el archivo resultante                                                                                                                            |
| `no space left on the guest disk`                                                                             | Elimina archivos o crea un entorno aislado con un disco más grande. Una lectura también necesita espacio para una copia                                                                  |
| `warning: output was lost`                                                                                    | El comando ha generado más datos de salida de los que la conexión podía transferir. Guarda la salida en un archivo                                                                       |
| `data path: ...` y código de salida 255                                                                       | Ha fallado la conexión. Antes de volver a ejecutar el comando, comprueba en el entorno aislado si ya se ha ejecutado                                                                     |
| Cada comando tarda unos 10 segundos en iniciarse                                                              | Primero falla la conexión directa y después se usa el relé. Permite el tráfico UDP o establece `OWNSAND_TRANSPORT=relay`                                                                 |

## Pausa, reanudación, instantáneas y plantillas {#snapshots}

| Mensaje                                                                              | Causa y solución                                                                                             |
| ------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------ |
| `the agent did not confirm the sandbox command`                                      | El dispositivo no ha respondido en 60 segundos. Consulta el estado del entorno aislado y vuelve a intentarlo |
| `the sandbox's device is offline`                                                    | Consulta [El dispositivo está sin conexión](#offline)                                                        |
| `PauseSandbox is not allowed in state ...` y mensajes similares                      | El entorno aislado no está en ejecución ni en pausa                                                          |
| `only a ready snapshot can be exported`, `only a ready snapshot can back a template` | Espera a que la instantánea esté lista. Si ha fallado, crea una nueva                                        |
| `a template references the snapshot`                                                 | Elimina primero la plantilla                                                                                 |
| `a template with this name exists`                                                   | Usa otro nombre                                                                                              |
| `no device that holds the snapshot has a live agent channel`                         | El dispositivo que contiene la instantánea está sin conexión                                                 |
| `invalid resources.disk_gib: must be at least the snapshot's disk size`              | Solicita un disco más grande                                                                                 |

## Acceso {#access}

| Mensaje                                                     | Causa y solución                                                                                    |
| ----------------------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| `not signed in: run 'ownsand login' or set OWNSAND_API_KEY` | Define [`OWNSAND_API_KEY`](/es/guide/ownsand/cli#sign-in)                                           |
| `this command needs an organization`                        | Define `OWNSAND_ORG` o usa `--org`                                                                  |
| `invalid organization_id: must be a canonical UUID v7`      | Copia el ID de la organización desde **Configuración**. El nombre de la organización no sirve       |
| `unauthenticated: invalid API key`                          | La clave es incorrecta o se ha revocado                                                             |
| `not_found: organization not found`                         | La clave pertenece a una organización distinta de la indicada en `OWNSAND_ORG`                      |
| `permission_denied: API keys cannot perform this action`    | El comando requiere que lo ejecute una persona. Usa la consola                                      |
| `rate limit exceeded`                                       | Se han enviado demasiadas solicitudes incorrectas o demasiado seguidas. Espera y comprueba la clave |

## Facturación {#billing}

| Mensaje                    | Causa                                                            | Efecto                                                                                                                               |
| -------------------------- | ---------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `billing account required` | No hay ninguna cuenta de facturación vinculada                   | No puedes crear ni reanudar entornos aislados, crear instantáneas, plantillas o tokens, exportar instantáneas ni añadir dispositivos |
| `billing blocked`          | La suscripción no está activa o el saldo es igual o inferior a 0 | El mismo efecto                                                                                                                      |
| `billing suspended`        | Una de estas causas ha persistido durante 3 días                 | OwnSand también pone en pausa los entornos aislados en ejecución y rechaza los comandos y las operaciones con archivos               |

Para solucionarlo, vincula una cuenta de facturación en **Configuración**, **Facturación y uso**, o renueva la suscripción y recarga el saldo en [Delino Accounts](https://accounts.delino.io). OwnSand detecta el cambio al cabo de un minuto aproximadamente. A continuación, reanuda los entornos aislados que puso en pausa, siempre que no hayan alcanzado su TTL máximo. Las lecturas y las eliminaciones siempre funcionan. No vuelvas a intentar una solicitud rechazada hasta que se haya solucionado el problema de facturación.

`ownsand billing status` muestra el estado actual.

## Obtener ayuda

Si no puedes solucionar el problema, abre una incidencia en [el repositorio de GitHub](https://github.com/delinoio/mono/issues). Incluye las versiones del agente y del sistema operativo, el mensaje y el ID del entorno aislado o del dispositivo. No incluyas claves de API ni tokens de registro.
