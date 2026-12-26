# Perfiles de runner

Un perfil de runner describe un tipo de runner. SandRun lo usa para crear entornos aislados para trabajos y sesiones. Necesitas un perfil para cada combinación de tipo de trabajo, imagen y tamaño.

Los propietarios y administradores pueden crear, modificar y eliminar perfiles. Todos los miembros pueden verlos.

## Crear un perfil

1. Abre **Perfiles de runner** en la consola de SandRun y selecciona **Crear perfil de runner**.
2. Rellena los campos que se describen en la tabla.
3. Selecciona **Crear perfil**.

| Campo                               | Valor predeterminado                               | Reglas y efecto                                                                                                                                                                                         |
| ----------------------------------- | -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Nombre**                          | —                                                  | De 1 a 40 caracteres: letras minúsculas, dígitos y guiones no consecutivos. Debe ser único en la organización. Los perfiles de trabajo de GitHub reciben la etiqueta `sandrun-<name>`.                  |
| **Tipo de carga de trabajo**        | **Trabajo de GitHub**                              | **Trabajo de GitHub**, **Sesión de agente** o **Sesión de desarrollo**. No se puede cambiar más adelante.                                                                                               |
| **Integración de agente**           | —                                                  | Solo para sesiones de agente: la cuenta del proveedor a la que presta servicio este perfil. No se puede cambiar más adelante.                                                                           |
| **SO invitado**                     | **Linux**                                          | **Linux** o **macOS**. No se puede guardar un perfil para Windows.                                                                                                                                      |
| **Ruta del espacio de trabajo**     | —                                                  | Solo para sesiones de desarrollo: la ruta absoluta del directorio del sistema invitado que recibe tus archivos, por ejemplo, `/root/work`. Los comandos se inician en él. SandRun lo crea si no existe. |
| **Origen**                          | Imagen base de OwnSand                             | **Imagen base de OwnSand del SO invitado** o **Plantilla de OwnSand**. Consulta [Imágenes de runner](/es/guide/sandrun/images).                                                                         |
| **ID de plantilla**                 | —                                                  | El ID de una plantilla de OwnSand con el mismo sistema operativo invitado.                                                                                                                              |
| **vCPU**                            | `2`                                                | De 1 a 1024                                                                                                                                                                                             |
| **Memoria (MiB)**                   | `4096`                                             | De 1 a 16777216                                                                                                                                                                                         |
| **Disco (GiB)**                     | `32`                                               | De 1 a 1048576 y, como mínimo, el tamaño del disco de la imagen o plantilla                                                                                                                             |
| **TTL de inactividad (minutos)**    | `30`                                               | Mayor que cero y no superior al TTL máximo                                                                                                                                                              |
| **TTL máximo (horas)**              | `6`                                                | Mayor que cero y de hasta 168 horas (7 días)                                                                                                                                                            |
| **Espera máxima en cola (minutos)** | `60`                                               | Mayor que cero y de hasta 1440 minutos (24 horas)                                                                                                                                                       |
| **Prioridad**                       | La predeterminada para el tipo de carga de trabajo | **Alta**, **Normal** o **Baja**. El valor predeterminado es **Alta** para los trabajos de GitHub y **Normal** para las sesiones de agente y de desarrollo.                                              |
| **Número de runners precalentados** | `0`                                                | De 0 a 10 runners que esperan trabajo                                                                                                                                                                   |

El modo de red es siempre **Solo tráfico saliente**. Un runner puede conectarse a Internet, pero no al dispositivo ni a su red local.

Los recursos también deben ajustarse a los límites de al menos un dispositivo. Si ningún dispositivo puede ejecutar el perfil en ningún momento, sus solicitudes terminan con el estado **Ningún dispositivo apto**.

## Límites de tiempo

- El **TTL máximo** es el tiempo de vida máximo de un entorno aislado. Se cuenta desde la creación del entorno e incluye la preparación y el tiempo que pasa en espera un runner precalentado. Cuando se agota, OwnSand elimina el entorno y el trabajo que se ejecuta en él se detiene. Configura un valor superior a la duración del trabajo o la sesión más largos.
- El **TTL de inactividad** determina cuándo se elimina un entorno aislado en el que no se ejecuta nada. Un trabajo, un agente o un comando en ejecución mantiene activo el entorno. En una sesión de desarrollo, cada comando y cada transferencia de archivos reinician el contador.
- La **espera máxima en cola** es el tiempo máximo que una solicitud espera a que haya un runner disponible. Una vez transcurrido ese tiempo, la solicitud termina con el estado **Caducada**.

## Prioridad

SandRun inicia primero las solicitudes en espera con mayor prioridad. Las solicitudes con la misma prioridad se inician por orden de llegada. Cada solicitud conserva la prioridad que tenía el perfil cuando llegó la solicitud. SandRun nunca interrumpe el trabajo en curso para atender una solicitud de mayor prioridad. Consulta [Cola y runners](/es/guide/sandrun/queue).

## Runners precalentados

Un runner precalentado es un entorno aislado que está listo antes de que llegue el trabajo. Así, la primera solicitud no tiene que esperar a que se cree el entorno y se instalen los programas.

- SandRun solo inicia runners precalentados cuando no hay solicitudes en espera de recursos disponibles.
- Cuando otra solicitud necesita esos recursos, SandRun elimina un runner precalentado del perfil con la prioridad más baja.
- Mientras espera, un runner precalentado mantiene reservados sus recursos de vCPU, memoria y disco en el dispositivo.
- En los perfiles de trabajo de GitHub, SandRun mantiene el número de runners precalentados configurado para cada organización de GitHub conectada. Con dos organizaciones y un valor de 2, puede haber hasta 4 runners precalentados.
- Cuando un runner precalentado alcanza un límite de tiempo, OwnSand lo elimina y SandRun crea uno nuevo. Si un runner precalentado acepta un trabajo poco antes de alcanzar su TTL máximo, el trabajo no recibe tiempo adicional. Usa un TTL máximo largo para los perfiles con runners precalentados.
- Si una integración de agente tiene más de un perfil, solo el más antiguo recibe solicitudes. No configures runners precalentados para los demás perfiles.

Si un runner precalentado no puede iniciarse, SandRun espera y vuelve a intentarlo. Si OwnSand rechaza el entorno aislado tres veces seguidas, por ejemplo, porque la plantilla no existe, SandRun deja de intentarlo. Vuelve a guardar el perfil después de corregirlo.

## Ejemplos

| Uso                                                | Tipo de carga de trabajo | Origen                  | Recursos                  | TTL de inactividad | TTL máximo | Espera en cola | Prioridad | Número de runners precalentados |
| -------------------------------------------------- | ------------------------ | ----------------------- | ------------------------- | ------------------ | ---------- | -------------- | --------- | ------------------------------- |
| Comprobaciones de pull requests                    | Trabajo de GitHub        | Plantilla `linux-ci`    | 4 vCPU, 8192 MiB, 40 GiB  | 30 min             | 12 h       | 60 min         | Alta      | 1                               |
| Compilaciones nocturnas que pueden esperar         | Trabajo de GitHub        | Plantilla `linux-ci`    | 8 vCPU, 16384 MiB, 80 GiB | 30 min             | 12 h       | 1440 min       | Baja      | 0                               |
| Sesiones de Cursor                                 | Sesión de agente         | Plantilla `linux-agent` | 4 vCPU, 8192 MiB, 40 GiB  | 60 min             | 24 h       | 60 min         | Normal    | 1                               |
| Compilaciones para macOS desde un equipo con Linux | Sesión de desarrollo     | Plantilla `macos-dev`   | 4 vCPU, 8192 MiB, 80 GiB  | 60 min             | 8 h        | 30 min         | Normal    | 0                               |

## Modificar un perfil

Selecciona **Editar** en la página **Perfiles de runner**. Los cambios se aplican a los runners que se inicien después de la modificación. El trabajo en curso conserva su configuración y las solicitudes en espera conservan su prioridad.

Si cambias el nombre de un perfil de trabajo de GitHub, su etiqueta también cambia. Actualiza `runs-on` en tus flujos de trabajo al mismo tiempo. SandRun elimina los runners en espera que tienen la etiqueta anterior. Mientras un runner con la etiqueta anterior siga ejecutando un trabajo, no podrás usar el nombre anterior para otro perfil.

## Eliminar un perfil

Selecciona **Eliminar** y confirma la acción. SandRun finaliza las solicitudes en espera del perfil con el estado **Cancelada** y el motivo **Perfil eliminado**, y elimina sus runners precalentados y en espera. Los runners ocupados terminan su trabajo.
