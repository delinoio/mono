# Perfiles de runner

Un perfil de runner describe un tipo de runner. SandRun lo usa para crear entornos aislados para trabajos y sesiones. Necesitas un perfil para cada combinación de tipo de trabajo, imagen y tamaño.

Los propietarios y administradores pueden crear, modificar y eliminar perfiles. Todos los miembros pueden verlos.

## Crear un perfil

1. Abre **Perfiles de runner** en la consola de SandRun y selecciona **Crear perfil de runner**.
2. Rellena los campos que se describen en la tabla.
3. Selecciona **Crear perfil**.

| Campo                               | Valor predeterminado                               | Reglas y efecto                                                                                                                                                                                         |
| ----------------------------------- | -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Nombre**                          | —                                                  | De 1 a 40 caracteres: letras minúsculas, dígitos y guiones simples. Debe ser único en la organización. Los perfiles de trabajos de GitHub reciben la etiqueta `sandrun-<name>`.                         |
| **Tipo de carga de trabajo**        | **Trabajo de GitHub**                              | **Trabajo de GitHub**, **Sesión de agente** o **Sesión de desarrollo**. No puedes cambiarlo más adelante.                                                                                               |
| **Integración de agente**           | —                                                  | Solo para sesiones de agente: la cuenta del proveedor a la que da servicio este perfil. No puedes cambiarla más adelante.                                                                               |
| **SO invitado**                     | **Linux**                                          | **Linux** o **macOS**. No puedes guardar un perfil para Windows.                                                                                                                                        |
| **Ruta del espacio de trabajo**     | —                                                  | Solo para sesiones de desarrollo: la ruta absoluta del directorio del sistema invitado que recibe tus archivos, por ejemplo, `/root/work`. Los comandos se inician en él. SandRun lo crea si no existe. |
| **Origen**                          | Imagen base de OwnSand                             | **Imagen base de OwnSand del SO invitado** o **Plantilla de OwnSand**. Consulta [Imágenes de runner](/es/guide/sandrun/images).                                                                         |
| **ID de plantilla**                 | —                                                  | El ID de una plantilla de OwnSand con el mismo sistema operativo invitado.                                                                                                                              |
| **vCPU**                            | `2`                                                | De 1 a 1024                                                                                                                                                                                             |
| **Memoria (MiB)**                   | `4096`                                             | De 1 a 16777216                                                                                                                                                                                         |
| **Disco (GiB)**                     | `32`                                               | De 1 a 1048576, y como mínimo el tamaño del disco de la imagen o plantilla                                                                                                                              |
| **TTL de inactividad (minutos)**    | `30`                                               | Mayor que cero y no superior al TTL máximo                                                                                                                                                              |
| **TTL máximo (horas)**              | `6`                                                | Mayor que cero y de 168 horas (7 días) como máximo                                                                                                                                                      |
| **Espera máxima en cola (minutos)** | `60`                                               | Mayor que cero y de 1440 minutos (24 horas) como máximo                                                                                                                                                 |
| **Prioridad**                       | La predeterminada para el tipo de carga de trabajo | **Alta**, **Normal** o **Baja**. El valor predeterminado es **Alta** para los trabajos de GitHub y **Normal** para las sesiones de agente y de desarrollo.                                              |
| **Cantidad de runners en reserva**  | `0`                                                | De 0 a 10 runners a la espera de trabajo                                                                                                                                                                |

El modo de red es siempre **Solo tráfico saliente**. Un runner puede conectarse a Internet, pero no al dispositivo ni a su red local.

Los recursos también deben ajustarse a los límites de al menos un dispositivo. Si ningún dispositivo puede ejecutar el perfil en ningún caso, sus solicitudes finalizan con el estado **No hay dispositivos aptos**.

## Límites de tiempo

- El **TTL máximo** es la duración máxima de un entorno aislado. Se cuenta desde la creación del entorno e incluye la preparación y el tiempo de espera de un runner en reserva. Cuando vence, OwnSand elimina el entorno aislado y el trabajo que se ejecuta en él se detiene. Establece un valor superior a la duración del trabajo o la sesión más largos.
- El **TTL de inactividad** determina cuándo se elimina un entorno aislado en el que no se ejecuta nada. Un trabajo, agente o comando en ejecución mantiene activo el entorno. En las sesiones de desarrollo, cada comando y cada transferencia de archivos reinicia el contador.
- La **Espera máxima en cola** es el tiempo máximo que una solicitud espera a que haya un runner disponible. Transcurrido ese tiempo, la solicitud finaliza con el estado **Caducada**. Para Claude Code, la espera es de 15 minutos como máximo, incluso si el perfil tiene un valor superior.

## Prioridad

SandRun inicia primero las solicitudes en espera con mayor prioridad. Las solicitudes con la misma prioridad se inician por orden de llegada. Cada solicitud conserva la prioridad que tenía el perfil cuando llegó la solicitud. SandRun nunca detiene un trabajo en ejecución para atender una solicitud de mayor prioridad. Consulta [Cola y runners](/es/guide/sandrun/queue).

## Runners en reserva

Un runner en reserva es un entorno aislado que está listo antes de que llegue el trabajo. Así, la primera solicitud no tiene que esperar a que se cree el entorno aislado y se instalen los programas.

- SandRun solo inicia runners en reserva cuando no hay solicitudes a la espera de recursos disponibles.
- Cuando otra solicitud necesita esos recursos, SandRun elimina un runner en reserva del perfil con la prioridad más baja.
- Mientras espera, un runner en reserva mantiene asignados sus recursos de vCPU, memoria y disco en el dispositivo.
- En los perfiles de trabajos de GitHub, SandRun mantiene la cantidad de runners en reserva para cada organización de GitHub conectada. Con dos organizaciones y una cantidad de 2 runners en reserva, puede haber hasta 4 runners en reserva.
- Cuando un runner en reserva alcanza un límite de tiempo, OwnSand lo elimina y SandRun crea uno nuevo. Si un runner en reserva acepta un trabajo poco antes de que venza su TTL máximo, el trabajo no recibe tiempo adicional. Usa un TTL máximo largo para los perfiles con runners en reserva.
- Si una integración de agente tiene más de un perfil, solo el perfil más antiguo recibe solicitudes. No configures runners en reserva para los demás perfiles.

Si un runner en reserva no puede iniciarse, SandRun espera y vuelve a intentarlo. Si OwnSand rechaza el entorno aislado tres veces seguidas, por ejemplo, porque la plantilla no existe, SandRun deja de intentarlo. Vuelve a guardar el perfil después de corregirlo.

## Ejemplos

| Uso                                                       | Tipo de carga de trabajo | Origen                  | Recursos                  | TTL de inactividad | TTL máximo | Espera en cola | Prioridad | Runners en reserva |
| --------------------------------------------------------- | ------------------------ | ----------------------- | ------------------------- | ------------------ | ---------- | -------------- | --------- | ------------------ |
| Comprobaciones de solicitudes de incorporación de cambios | Trabajo de GitHub        | Plantilla `linux-ci`    | 4 vCPU, 8192 MiB, 40 GiB  | 30 min             | 12 h       | 60 min         | Alta      | 1                  |
| Compilaciones nocturnas que pueden esperar                | Trabajo de GitHub        | Plantilla `linux-ci`    | 8 vCPU, 16384 MiB, 80 GiB | 30 min             | 12 h       | 1440 min       | Baja      | 0                  |
| Sesiones de Claude Code                                   | Sesión de agente         | Plantilla `linux-agent` | 4 vCPU, 8192 MiB, 40 GiB  | 60 min             | 24 h       | 15 min         | Normal    | 1                  |
| Compilaciones de macOS desde un equipo Linux              | Sesión de desarrollo     | Plantilla `macos-dev`   | 4 vCPU, 8192 MiB, 80 GiB  | 60 min             | 8 h        | 30 min         | Normal    | 0                  |

## Modificar un perfil

Selecciona **Editar** en la página **Perfiles de runner**. Los cambios se aplican a los runners que se inician después de la modificación. Los trabajos en ejecución conservan su configuración y las solicitudes en espera mantienen su prioridad.

Si cambias el nombre de un perfil de trabajos de GitHub, también cambia su etiqueta. Actualiza `runs-on` en tus flujos de trabajo al mismo tiempo. SandRun elimina los runners en espera que tienen la etiqueta anterior. Mientras algún runner con la etiqueta anterior siga ejecutando un trabajo, no podrás usar el nombre anterior para otro perfil.

## Eliminar un perfil

Selecciona **Eliminar** y confirma. SandRun finaliza las solicitudes en espera del perfil con el estado **Cancelada** y el motivo **Perfil eliminado**, y elimina sus runners en reserva y en espera. Los runners ocupados terminan su trabajo.
