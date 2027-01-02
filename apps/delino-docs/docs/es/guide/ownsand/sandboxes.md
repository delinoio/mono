# Sandboxes

Un sandbox es una máquina virtual en uno de sus dispositivos. Todas las personas con [acceso a OwnSand](/es/guide/ownsand/organizations#roles) y todas las claves de API de la organización pueden crear sandboxes, así como usar y eliminar los sandboxes de la organización. Los sandboxes que crea [SandRun](/es/guide/sandrun) no son visibles para ellas, pero consumen capacidad en los mismos dispositivos.

## Crear un sandbox {#create}

Necesita un dispositivo que esté en línea, tenga los límites configurados y disponga de la imagen base, la instantánea o la plantilla que desee usar.

### En la consola

1. Abra **Sandboxes** y seleccione **Crear sandbox**.
2. Elija el **Origen**: una imagen base, una plantilla o una instantánea.
3. Cambie los recursos, los límites de tiempo, la red y el dispositivo según sea necesario. Los valores iniciales del formulario son 2 vCPU, 4096 MiB de memoria, 20 GiB de disco, un TTL de inactividad de 60 minutos, un TTL máximo de 24 horas y acceso de red saliente.
4. Seleccione **Crear**. El nuevo sandbox muestra el estado **En creación** y, a continuación, **En ejecución**.

### Con la CLI

```sh
delino ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

El comando espera hasta que el sandbox esté en ejecución. Si el sandbox falla, el comando termina con el código de salida 1. Para que el comando termine sin esperar, use `--wait=false`.

En un script, use la salida JSON:

```bash
sandbox_id="$(delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --output json | jq -r .sandbox_id)"
```

## Opciones de creación {#options}

| Opción                  | Parámetros de la CLI                   | Obligatoria | Reglas                                                                                                                    |
| ----------------------- | -------------------------------------- | ----------- | ------------------------------------------------------------------------------------------------------------------------- |
| Origen                  | `--image`, `--template` o `--snapshot` | sí          | Exactamente uno. `--image` admite `linux`, `macos` o `windows`                                                            |
| vCPU                    | `--vcpu`                               | sí          | Como mínimo 1 y como máximo el límite de vCPU del dispositivo                                                             |
| Memoria                 | `--memory`                             | sí          | En MiB                                                                                                                    |
| Disco                   | `--disk`                               | sí          | En GiB. Como mínimo, el tamaño de la imagen base o del disco de la instantánea                                            |
| TTL de inactividad      | `--idle-ttl`                           | sí          | No puede superar el TTL máximo. Sin un TTL máximo, no puede superar los 7 días                                            |
| TTL máximo              | `--max-ttl`                            | no          | Como máximo 7 días (`7d` o `168h`). Si se omite, el sandbox [no tiene una duración máxima](#no-maximum-ttl)               |
| Prioridad               | `--priority`                           | no          | `high`, `normal` (predeterminado) o `low`. Las solicitudes en cola con mayor prioridad se inician primero. Solo CLI y SDK |
| Espera en cola          | `--max-queue-wait`                     | no          | Tiempo de espera de capacidad, como máximo `24h`. Si se omite, solo se intenta la colocación inmediata. Solo CLI y SDK    |
| Red                     | `--network`                            | no          | `outbound` (predeterminado) o `none`. Los sandboxes de Windows requieren `none`                                           |
| Dispositivo             | `--device`                             | no          | ID del dispositivo que se usará                                                                                           |
| Filtros de dispositivos | `--os`, `--arch`                       | no          | `linux`, `macos` o `windows`, y `amd64` o `arm64`                                                                         |
| Etiquetas               | `--label <key>=<value>`                | no          | Como máximo 32. Cada clave ocupa de 1 a 63 bytes y cada valor, como máximo 255 bytes                                      |

La CLI admite duraciones como `90s`, `30m`, `8h` y `7d`. La prioridad (`--priority`) y la espera en cola (`--max-queue-wait`) son opciones exclusivas de la CLI y del SDK, y no se muestran en el cuadro de diálogo **Crear un sandbox** de la consola.

**Advertencia:** No incluya secretos en las etiquetas. Todos los miembros y todas las claves de API pueden leerlas.

Una vez creado un sandbox, no podrá cambiar sus recursos, límites de tiempo, red ni etiquetas. La CLI no permite filtrar por etiqueta. En la consola, la búsqueda de la página **Sandboxes** también incluye las etiquetas.

## Cómo selecciona OwnSand un dispositivo {#placement}

Antes de la colocación en frío, `CreateSandbox` comprueba primero si existe una máquina virtual en ejecución coincidente en un grupo precalentado de la organización. Si no coincide ninguna, OwnSand selecciona un dispositivo para la colocación en frío.

Si no se especifica `--device`, OwnSand tiene en cuenta todos los dispositivos que:

- estén en línea y cumplan los filtros,
- puedan ejecutar el sistema operativo del sandbox y dispongan del origen,
- admitan el acceso saliente, si el sandbox lo necesita,
- tengan suficientes vCPU, memoria y disco libres dentro de sus límites, así como suficiente espacio libre en disco y memoria disponible en el equipo.

Entre estos dispositivos, OwnSand selecciona el que tiene menos carga. Para cada dispositivo, toma el mayor de los siguientes valores: la proporción utilizada de cada límite y los porcentajes de uso de CPU y memoria del equipo. Selecciona el dispositivo en el que este valor es más bajo. En el caso de una instantánea con estado de memoria, tiene prioridad el dispositivo que pueda restaurar la memoria. Si se especifica `--device`, OwnSand aplica las mismas reglas únicamente a ese dispositivo.

Si ningún dispositivo cumple los requisitos en este momento, pero alguno podría cumplirlos más adelante, la colocación inmediata devuelve el código de error `unavailable`. Si ningún dispositivo puede llegar a cumplirlos, el código es `failed_precondition`. El mensaje indica el motivo y en [Solución de problemas](/es/guide/ownsand/troubleshooting#placement-errors) se enumeran todos los motivos.

Con un tiempo de espera máximo en la cola, una falta temporal de capacidad pone el sandbox en el estado **En cola** en lugar de devolver `unavailable`. Un sandbox en cola no ocupa capacidad de ningún dispositivo. OwnSand inicia los sandboxes en cola por orden de prioridad (`high`, `normal` o `low`; el valor predeterminado es `normal`) y, dentro de la misma prioridad, del más antiguo al más reciente. Termina el sandbox con **Tiempo de espera en cola agotado** (`queue-expired`) cuando termina el tiempo de espera máximo en la cola. Si el TTL máximo termina antes, termina el sandbox con **TTL máximo agotado** (`max-ttl-expired`). Eliminar un sandbox en cola lo termina con **Cancelado** (`canceled`).

## Estados {#states}

| Consola            | CLI                         | Significado                                                                                                                        |
| ------------------ | --------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| **En cola**        | `SANDBOX_STATE_QUEUED`      | El sandbox espera un dispositivo. No ocupa capacidad de ningún dispositivo.                                                        |
| **En creación**    | `SANDBOX_STATE_CREATING`    | El dispositivo está preparando el disco e iniciando la máquina virtual                                                             |
| **En ejecución**   | `SANDBOX_STATE_RUNNING`     | El sandbox acepta comandos y operaciones con archivos                                                                              |
| **En pausa**       | `SANDBOX_STATE_PAUSED`      | La máquina virtual está detenida y se conserva su memoria                                                                          |
| **En eliminación** | `SANDBOX_STATE_DELETING`    | El dispositivo está eliminando el sandbox                                                                                          |
| **Eliminado**      | `SANDBOX_STATE_DELETED`     | El sandbox ha finalizado. Se ha eliminado su disco                                                                                 |
| **Fallido**        | `SANDBOX_STATE_FAILED`      | El sandbox no se inició o el dispositivo lo perdió. Se ha eliminado su disco                                                       |
| **Inaccesible**    | `SANDBOX_STATE_UNREACHABLE` | El dispositivo está fuera de línea. OwnSand también muestra el último estado conocido. Es posible que el sandbox siga en ejecución |

La consola y `delino ownsand sandbox list` ocultan los sandboxes eliminados y fallidos. Para verlos, seleccione **Mostrar sandboxes finalizados** o use `--include-ended`. OwnSand conserva el registro de un sandbox finalizado durante 30 días.

Un sandbox eliminado o fallido tiene uno de los siguientes motivos de finalización:

| Consola                              | CLI                    | Causa                                                                          |
| ------------------------------------ | ---------------------- | ------------------------------------------------------------------------------ |
| **Eliminado por el solicitante**     | `deleted-by-caller`    | Una persona o un programa lo eliminó                                           |
| **TTL de inactividad agotado**       | `idle-ttl-expired`     | No hubo actividad durante el período definido por el TTL de inactividad        |
| **TTL máximo agotado**               | `max-ttl-expired`      | Alcanzó su duración máxima                                                     |
| **Dispositivo retirado**             | `device-removed`       | Se eliminó el dispositivo de la organización                                   |
| **Organización eliminada**           | `organization-deleted` | Se eliminó la organización                                                     |
| **Error de creación**                | `create-failed`        | El dispositivo no pudo iniciarlo                                               |
| **Perdido en el dispositivo**        | `lost-on-device`       | El agente o el equipo se reinició, o la máquina virtual se detuvo              |
| **Error al restaurar**               | `restore-failed`       | No se pudo restaurar el estado de memoria guardado al reanudarlo               |
| **Tiempo de espera en cola agotado** | `queue-expired`        | La solicitud esperó más que su tiempo máximo de espera en la cola.             |
| **Cancelado**                        | `canceled`             | Una persona o un programa eliminó el sandbox en cola antes de que se iniciara. |

`sandbox list` muestra los nombres abreviados de la tabla. `sandbox get` y la salida JSON muestran los nombres completos, como `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`.

## Límites de tiempo {#time-limits}

El **TTL máximo** empieza a contar cuando se crea el sandbox y sigue contando mientras el sandbox está en pausa.

El **TTL de inactividad** se reinicia cada vez que:

- se inicia o finaliza un comando,
- se lee o se escribe un archivo,
- se reanuda el sandbox.

Mientras se ejecuta un comando, el sandbox no se considera inactivo, aunque el comando no genere ninguna salida. Un proceso que se deja en segundo plano no cuenta como actividad una vez que finaliza su comando. El TTL de inactividad no avanza mientras el sandbox está en pausa.

### Sandboxes sin TTL máximo {#no-maximum-ttl}

Para crear un sandbox sin una duración máxima, omita `--max-ttl` en la CLI o seleccione **Sin TTL máximo** en la consola. El sandbox finaliza cuando usted lo elimina, cuando vence su TTL de inactividad, cuando se elimina su dispositivo o su organización, o cuando falla. La consola muestra **Sin límite** como TTL máximo.

- El TTL de inactividad es obligatorio y no puede superar los 7 días.
- La CLI rechaza un valor vacío o igual a cero para `--max-ttl`, de modo que la ausencia de una variable de shell no elimine el límite.
- Un sandbox de este tipo puede retrasar una [actualización del agente](/es/guide/ownsand/manage-devices#updates), porque el agente solo instala las actualizaciones cuando no hay ningún sandbox.

El dispositivo aplica todos los límites de tiempo, incluso cuando no tiene conexión con OwnSand. No puede ampliarlos. Para conservar su trabajo durante más tiempo, copie los archivos fuera del sandbox o cree una [instantánea](/es/guide/ownsand/snapshots-and-templates) antes de que finalice el sandbox.

## Pausar y reanudar {#pause}

Al pausar el sandbox, se detienen los procesadores de la máquina virtual. Se conservan la memoria y todos los procesos, que continúan cuando se reanuda el sandbox.

```sh
delino ownsand sandbox pause <sandbox-id>
delino ownsand sandbox resume <sandbox-id>
```

En la consola, abra el sandbox y seleccione **Pausar** o **Reanudar**.

- De forma predeterminada, un sandbox en pausa conserva sus vCPU, memoria y disco. No se conserva si se reinicia el agente o el dispositivo.
- Las operaciones con archivos fallan mientras el sandbox está en pausa. Un comando que inicie con [`sandbox exec`](/es/guide/ownsand/commands-and-files#run-a-command) espera hasta que el sandbox se reanude.
- Al pausar o reanudar el sandbox, se espera hasta 60 segundos a que responda el dispositivo. Si se produce un error `unavailable`, compruebe el estado del sandbox antes de volver a intentarlo, ya que el dispositivo aún podría completar la operación.

### Guardar la memoria en disco (experimental)

Esta opción no ha superado la verificación completa en ningún entorno de ejecución nativo. Para probarla, configure [`OWNSAND_AGENT_MEMORY_STATE_PAUSE=true`](/es/guide/ownsand/agent#environment-variables) y compruebe que el dispositivo supere la prueba `memory-state-pause` para el entorno de ejecución. Esta configuración por sí sola no garantiza que se guarde el estado.

Cuando el agente guarda el estado y detiene la máquina virtual, el sandbox libera sus vCPU y su memoria. Reserva espacio adicional en disco equivalente al tamaño de su memoria redondeado al alza a GiB enteros. Si no hay suficiente espacio en disco, la pausa falla con el error `resource_exhausted` y el sandbox sigue en ejecución.

Un estado guardado completo se conserva tras un reinicio o una actualización del agente, o un reinicio del dispositivo. No es una copia de seguridad. El TTL máximo sigue vigente. Tras un reinicio, los procesos pueden continuar al reanudar el sandbox, pero no podrá volver a conectarse a los comandos anteriores y estos ya no impedirán que venza el TTL de inactividad.

Para reanudar el sandbox, se necesita el dispositivo original y suficientes vCPU y memoria libres. Si el dispositivo está fuera de línea, ocupado o instalando una actualización, espere y vuelva a intentarlo. Si la máquina virtual no puede restaurar el estado guardado, el sandbox finaliza con `RESTORE_FAILED` en lugar de iniciarse con un estado de memoria vacío.

## Eliminar un sandbox {#delete}

```sh
delino ownsand sandbox delete <sandbox-id>
```

En la consola, abra el sandbox, seleccione **Eliminar** y, a continuación, **Eliminar sandbox**. El dispositivo elimina el disco. Se conservan las instantáneas del sandbox.

Si el dispositivo está fuera de línea, OwnSand conserva la solicitud y elimina el sandbox cuando el dispositivo vuelve a conectarse. Elimine los sandboxes que no necesite, ya que un sandbox inactivo consume capacidad hasta que vence su TTL de inactividad.

## Pasos siguientes

- [Comandos y archivos](/es/guide/ownsand/commands-and-files): trabaje en el sandbox.
- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): empiece con un disco preparado.
