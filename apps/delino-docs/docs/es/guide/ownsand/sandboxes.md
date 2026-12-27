# Sandboxes

Un sandbox es una máquina virtual en uno de sus dispositivos. Todas las personas con [acceso a OwnSand](/es/guide/ownsand/organizations#roles), y todas las claves de API de la organización, pueden crear sandboxes, y usar y eliminar los de la organización. No ven los sandboxes que crea [SandRun](/es/guide/sandrun), pero estos ocupan capacidad en los mismos dispositivos.

## Crear un sandbox {#create}

Necesita un dispositivo que esté en línea, tenga límites configurados y disponga de la imagen base, la instantánea o la plantilla que quiera usar.

### En la consola

1. Abra **Sandboxes** y seleccione **Crear sandbox**.
2. Elija el **Origen**: una imagen base, una plantilla o una instantánea.
3. Modifique los recursos, los límites de tiempo, la red y el dispositivo según sea necesario. Los valores iniciales del formulario son 2 vCPU, 4096 MiB de memoria, 20 GiB de disco, un TTL de inactividad de 60 minutos, un TTL máximo de 24 horas y acceso saliente a la red.
4. Seleccione **Crear**. El nuevo sandbox muestra primero el estado **Creando** y después **En ejecución**.

### Con la CLI

```sh
delino ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

El comando espera hasta que el sandbox esté en ejecución. Si el sandbox falla, el comando termina con el código de salida 1. Para no esperar, use `--wait=false`.

En un script, use la salida JSON:

```bash
sandbox_id="$(delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --output json | jq -r .sandbox_id)"
```

## Opciones de creación {#options}

| Opción                 | Indicadores de la CLI                  | Obligatoria | Reglas                                                                                                |
| ---------------------- | -------------------------------------- | ----------- | ----------------------------------------------------------------------------------------------------- |
| Origen                 | `--image`, `--template` o `--snapshot` | sí          | Exactamente uno. `--image` admite `linux`, `macos` o `windows`                                        |
| vCPU                   | `--vcpu`                               | sí          | Al menos 1 y como máximo el límite de vCPU del dispositivo                                            |
| Memoria                | `--memory`                             | sí          | En MiB                                                                                                |
| Disco                  | `--disk`                               | sí          | En GiB. Como mínimo, el tamaño de la imagen base o del disco de la instantánea                        |
| TTL de inactividad     | `--idle-ttl`                           | sí          | No puede superar el TTL máximo. Sin un TTL máximo, hasta 7 días                                       |
| TTL máximo             | `--max-ttl`                            | no          | Hasta 7 días (`7d` o `168h`). Si se omite, el sandbox [no tiene una duración máxima](#no-maximum-ttl) |
| Red                    | `--network`                            | no          | `outbound` (predeterminado) o `none`. Los sandboxes de Windows requieren `none`                       |
| Dispositivo            | `--device`                             | no          | ID del dispositivo que se usará                                                                       |
| Filtros de dispositivo | `--os`, `--arch`                       | no          | `linux`, `macos` o `windows`, y `amd64` o `arm64`                                                     |
| Etiquetas              | `--label <key>=<value>`                | no          | Hasta 32. Una clave tiene de 1 a 63 bytes y un valor tiene como máximo 255 bytes                      |

La CLI acepta duraciones como `90s`, `30m`, `8h` y `7d`.

**Advertencia:** No incluya secretos en las etiquetas. Todos los miembros y todas las claves de API pueden leerlas.

No puede cambiar los recursos, los límites de tiempo, la red ni las etiquetas de un sandbox después de crearlo. La CLI no permite filtrar por etiquetas. En la consola, la búsqueda de la página **Sandboxes** también incluye las etiquetas.

## Cómo selecciona OwnSand un dispositivo {#placement}

Si no se especifica `--device`, OwnSand tiene en cuenta todos los dispositivos que:

- están en línea y coinciden con los filtros,
- pueden ejecutar el sistema operativo del sandbox y disponen del origen,
- admiten el acceso saliente, si el sandbox lo necesita,
- tienen suficientes vCPU, memoria y disco disponibles dentro de sus límites, así como suficiente espacio libre en disco y memoria disponible en el equipo.

De entre ellos, OwnSand selecciona el menos ocupado. Para cada dispositivo, toma el mayor de estos valores: la proporción en uso de cada límite y el uso de CPU y de memoria del equipo. Selecciona el dispositivo en el que ese valor es más bajo. Para una instantánea con estado de la memoria, tiene prioridad el dispositivo que puede restaurar la memoria. Si se especifica `--device`, OwnSand aplica las mismas reglas solo a ese dispositivo.

Si ningún dispositivo cumple los requisitos en ese momento, pero alguno podría cumplirlos más adelante, el código de error es `unavailable`. Si ningún dispositivo puede llegar a cumplirlos, el código es `failed_precondition`. El mensaje indica el motivo, y en [Solución de problemas](/es/guide/ownsand/troubleshooting#placement-errors) se enumeran todos. OwnSand no pone las solicitudes en cola, así que vuelva a intentarlo más tarde.

## Estados {#states}

| Consola          | CLI                         | Significado                                                                                                               |
| ---------------- | --------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| **Creando**      | `SANDBOX_STATE_CREATING`    | El dispositivo está preparando el disco e iniciando la máquina virtual                                                    |
| **En ejecución** | `SANDBOX_STATE_RUNNING`     | El sandbox acepta comandos y operaciones con archivos                                                                     |
| **En pausa**     | `SANDBOX_STATE_PAUSED`      | La máquina virtual está detenida y se conserva su memoria                                                                 |
| **Eliminando**   | `SANDBOX_STATE_DELETING`    | El dispositivo está eliminando el sandbox                                                                                 |
| **Eliminado**    | `SANDBOX_STATE_DELETED`     | El sandbox ha finalizado. Su disco se ha eliminado                                                                        |
| **Con errores**  | `SANDBOX_STATE_FAILED`      | El sandbox no se inició o el dispositivo lo perdió. Su disco se ha eliminado                                              |
| **Inaccesible**  | `SANDBOX_STATE_UNREACHABLE` | El dispositivo está desconectado. OwnSand también muestra el último estado conocido. El sandbox puede seguir en ejecución |

La consola y `delino ownsand sandbox list` ocultan los sandboxes eliminados y los que han fallado. Para verlos, seleccione **Mostrar sandboxes finalizados** o use `--include-ended`. OwnSand conserva el registro de un sandbox finalizado durante 30 días.

Un sandbox eliminado o que ha fallado tiene uno de estos motivos:

| Consola                          | CLI                    | Causa                                                             |
| -------------------------------- | ---------------------- | ----------------------------------------------------------------- |
| **Eliminado por el solicitante** | `deleted-by-caller`    | Una persona o un programa lo eliminó                              |
| **TTL de inactividad agotado**   | `idle-ttl-expired`     | No hubo actividad durante el TTL de inactividad                   |
| **TTL máximo agotado**           | `max-ttl-expired`      | Alcanzó su duración máxima                                        |
| **Dispositivo retirado**         | `device-removed`       | Se eliminó el dispositivo de la organización                      |
| **Organización eliminada**       | `organization-deleted` | Se eliminó la organización                                        |
| **Error de creación**            | `create-failed`        | El dispositivo no pudo iniciarlo                                  |
| **Perdido en el dispositivo**    | `lost-on-device`       | Se reinició el agente o el equipo, o se detuvo la máquina virtual |

`sandbox list` muestra los nombres abreviados de la tabla. `sandbox get` y la salida JSON muestran los nombres completos, como `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`.

## Límites de tiempo {#time-limits}

El **TTL máximo** empieza a contar cuando se crea el sandbox e incluye el tiempo que pasa en pausa.

El **TTL de inactividad** se reinicia cada vez que:

- se inicia o termina un comando,
- se lee o escribe un archivo,
- se reanuda el sandbox.

Mientras se ejecuta un comando, el sandbox no se considera inactivo, aunque el comando no muestre nada. Un proceso que usted haya dejado en segundo plano no cuenta como actividad una vez que termina el comando que lo inició. El tiempo de inactividad no corre mientras el sandbox está en pausa.

### Sandboxes sin TTL máximo {#no-maximum-ttl}

Para crear un sandbox sin una duración máxima, omita `--max-ttl` en la CLI o seleccione **Sin TTL máximo** en la consola. El sandbox finaliza cuando usted lo elimina, cuando vence su TTL de inactividad, cuando se elimina su dispositivo o su organización, o cuando falla. La consola muestra **Sin límite** como TTL máximo.

- El TTL de inactividad es obligatorio y no puede superar los 7 días.
- La CLI rechaza un valor vacío o igual a cero para `--max-ttl`, de modo que una variable de shell sin definir no elimina el límite.
- El agente del dispositivo debe admitir estos sandboxes. OwnSand no selecciona dispositivos con una versión anterior del agente. Si ningún dispositivo los admite, el comando falla con el mensaje `the device agent does not support sandboxes without max_ttl; update the agent`.
- Un sandbox de este tipo puede retrasar una [actualización del agente](/es/guide/ownsand/manage-devices#updates), ya que el agente solo instala actualizaciones cuando no hay ningún sandbox.

El dispositivo aplica todos los límites de tiempo, incluso cuando no tiene conexión con OwnSand. Usted no puede ampliarlos. Para conservar su trabajo durante más tiempo, copie los archivos fuera del sandbox o cree una [instantánea](/es/guide/ownsand/snapshots-and-templates) antes de que finalice.

## Pausar y reanudar {#pause}

Al pausar el sandbox, se detienen los procesadores de la máquina virtual. Se conservan la memoria y todos los procesos, que continúan al reanudar el sandbox.

```sh
delino ownsand sandbox pause <sandbox-id>
delino ownsand sandbox resume <sandbox-id>
```

En la consola, abra el sandbox y seleccione **Pausar** o **Reanudar**.

- Las vCPU, la memoria y el disco de un sandbox en pausa siguen contando para los límites del dispositivo. Pausar un sandbox no libera capacidad.
- Los comandos y las operaciones con archivos fallan mientras el sandbox está en pausa.
- Un sandbox en pausa no sobrevive a un reinicio del agente o del dispositivo.
- Las operaciones de pausa y reanudación esperan hasta 60 segundos a que responda el dispositivo. Si se produce un error `unavailable`, consulte el estado del sandbox antes de volver a intentarlo, ya que el dispositivo aún puede completar la operación.

## Eliminar un sandbox {#delete}

```sh
delino ownsand sandbox delete <sandbox-id>
```

En la consola, abra el sandbox, seleccione **Eliminar** y, a continuación, **Eliminar sandbox**. El disco se elimina del dispositivo. Las instantáneas del sandbox se conservan.

Si el dispositivo está desconectado, OwnSand conserva la solicitud y elimina el sandbox cuando el dispositivo vuelve a conectarse. Elimine los sandboxes que no necesite, ya que un sandbox inactivo consume capacidad hasta que vence su TTL de inactividad.

## Pasos siguientes

- [Comandos y archivos](/es/guide/ownsand/commands-and-files): trabaje en el sandbox.
- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): empiece con un disco preparado.
