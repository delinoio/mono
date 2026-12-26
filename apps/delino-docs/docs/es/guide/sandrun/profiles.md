# Perfiles de ejecutor

Un perfil de ejecutor describe un tipo de ejecutor. SandRun lo usa para crear entornos aislados para trabajos y sesiones. Usted necesita un perfil para cada combinación de tipo de trabajo, imagen y tamaño.

Los propietarios y administradores pueden crear, modificar y eliminar perfiles. Todos los miembros pueden verlos.

## Crear un perfil

1. Abra **Perfiles de ejecutor** en la consola de SandRun y seleccione **Crear perfil de ejecutor**.
2. Rellene los campos que se describen en la tabla.
3. Seleccione **Crear perfil**.

| Campo                                         | Valor predeterminado                               | Reglas y efecto                                                                                                                                                                                         |
| --------------------------------------------- | -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Nombre**                                    | —                                                  | De 1 a 40 caracteres: letras minúsculas, dígitos y guiones simples. Debe ser único en la organización. Los perfiles de trabajos de GitHub reciben la etiqueta `sandrun-<name>`.                         |
| **Tipo de carga de trabajo**                  | **Trabajo de GitHub**                              | **Trabajo de GitHub**, **Sesión de agente** o **Sesión de desarrollo**. No puede cambiarlo más adelante.                                                                                                |
| **Integración de agente**                     | —                                                  | Solo para sesiones de agente: la cuenta del proveedor a la que da servicio este perfil. No puede cambiarla más adelante.                                                                                |
| **SO invitado**                               | **Linux**                                          | **Linux** o **macOS**. No puede guardar un perfil para Windows.                                                                                                                                         |
| **Ruta del espacio de trabajo**               | —                                                  | Solo para sesiones de desarrollo: la ruta absoluta del directorio del sistema invitado que recibe sus archivos, por ejemplo, `/root/work`. Los comandos se inician en él. SandRun lo crea si no existe. |
| **Origen**                                    | Imagen base de OwnSand                             | **Imagen base de OwnSand para el sistema operativo invitado** o **Plantilla de OwnSand**. Consulte [Imágenes de ejecutor](/es/guide/sandrun/images).                                                    |
| **ID de la plantilla**                        | —                                                  | El ID de una plantilla de OwnSand con el mismo sistema operativo invitado.                                                                                                                              |
| **vCPU**                                      | `2`                                                | De 1 a 1024                                                                                                                                                                                             |
| **Memoria (MiB)**                             | `4096`                                             | De 1 a 16777216                                                                                                                                                                                         |
| **Disco (GiB)**                               | `32`                                               | De 1 a 1048576, y como mínimo el tamaño del disco de la imagen o plantilla                                                                                                                              |
| **TTL de inactividad (minutos)**              | `30`                                               | Mayor que cero y no superior al TTL máximo. Sin TTL máximo, 10080 minutos (7 días) como máximo                                                                                                          |
| **TTL máximo (horas)**                        | `6`                                                | Mayor que cero y de 168 horas (7 días) como máximo. Para que las sesiones de desarrollo no tengan una duración máxima, deje el campo vacío                                                              |
| **Tiempo máximo de espera en cola (minutos)** | `60`                                               | Mayor que cero y de 1440 minutos (24 horas) como máximo                                                                                                                                                 |
| **Prioridad**                                 | La predeterminada para el tipo de carga de trabajo | **Alta**, **Normal** o **Baja**. El valor predeterminado es **Alta** para los trabajos de GitHub y **Normal** para las sesiones de agente y de desarrollo.                                              |
| **Cantidad de entornos en espera**            | `0`                                                | De 0 a 10 ejecutores a la espera de trabajo                                                                                                                                                             |

El modo de red es siempre **Solo conexiones salientes**. Un ejecutor puede conectarse a Internet, pero no al dispositivo ni a su red local.

Los recursos también deben ajustarse a los límites de al menos un dispositivo. Si ningún dispositivo puede ejecutar el perfil en ningún caso, sus solicitudes finalizan con el estado **Ningún dispositivo cumple los requisitos**.

## Límites de tiempo

- El **TTL máximo** es la duración máxima de un entorno aislado. Se cuenta desde la creación del entorno e incluye la preparación y el tiempo de espera de un ejecutor precalentado. Cuando vence, OwnSand elimina el entorno aislado y el trabajo que se ejecuta en él se detiene. Use un valor superior a la duración de su trabajo o sesión más largos. Solo un perfil de sesión de desarrollo puede no tener TTL máximo. Sus sesiones continúan hasta que alguien las elimina, se agota su TTL de inactividad o fallan.
- El **TTL de inactividad** determina cuándo se elimina un entorno aislado en el que no se ejecuta nada. Un trabajo, agente o comando en ejecución mantiene activo el entorno. En las sesiones de desarrollo, cada comando y cada transferencia de archivos reinicia el contador. El contador no avanza mientras una sesión de desarrollo está en pausa.
- El **Tiempo máximo de espera en cola** es el tiempo máximo que una solicitud espera a que haya un ejecutor disponible. Transcurrido ese tiempo, la solicitud finaliza con el estado **Caducada**. Para Claude Code, la espera es de 15 minutos como máximo, incluso si el perfil tiene un valor superior.

## Prioridad

SandRun inicia primero las solicitudes en espera con mayor prioridad. Las solicitudes con la misma prioridad se inician por orden de llegada. Cada solicitud conserva la prioridad que tenía el perfil cuando llegó la solicitud. SandRun nunca detiene un trabajo en ejecución para atender una solicitud de mayor prioridad. Consulte [Cola y ejecutores](/es/guide/sandrun/queue).

## Ejecutores precalentados

Un ejecutor precalentado es un entorno aislado que está listo antes de que llegue el trabajo. Así, la primera solicitud no tiene que esperar a que se cree el entorno aislado y se instalen los programas.

- SandRun solo inicia ejecutores precalentados cuando no hay solicitudes a la espera de recursos disponibles.
- Cuando otra solicitud necesita esos recursos, SandRun elimina un ejecutor precalentado del perfil con la prioridad más baja.
- Mientras espera, un ejecutor precalentado ocupa sus vCPU, su memoria y su disco en el dispositivo.
- En los perfiles de trabajos de GitHub, SandRun mantiene la cantidad de entornos en espera para cada organización de GitHub conectada. Con dos organizaciones y una cantidad de 2, habrá hasta 4 ejecutores precalentados.
- Cuando un ejecutor precalentado alcanza un límite de tiempo, OwnSand lo elimina y SandRun crea uno nuevo. Si un ejecutor precalentado acepta un trabajo poco antes de que venza su TTL máximo, el trabajo no recibe tiempo adicional. Use un TTL máximo largo para los perfiles con ejecutores precalentados.
- Si una integración de agente tiene más de un perfil, solo el perfil más antiguo recibe solicitudes. No configure una cantidad de entornos en espera para los demás perfiles.

Si un ejecutor precalentado no puede iniciarse, SandRun espera y vuelve a intentarlo. Si OwnSand rechaza el entorno aislado tres veces seguidas, por ejemplo, porque la plantilla no existe, SandRun deja de intentarlo. Corrija el perfil y vuelva a guardarlo.

## Ejemplos

| Uso                                          | Tipo de carga de trabajo | Origen                  | Recursos                  | TTL de inactividad | TTL máximo | Espera en cola | Prioridad | Entornos en espera |
| -------------------------------------------- | ------------------------ | ----------------------- | ------------------------- | ------------------ | ---------- | -------------- | --------- | ------------------ |
| Comprobaciones de pull requests              | Trabajo de GitHub        | Plantilla `linux-ci`    | 4 vCPU, 8192 MiB, 40 GiB  | 30 min             | 12 h       | 60 min         | Alta      | 1                  |
| Compilaciones nocturnas que pueden esperar   | Trabajo de GitHub        | Plantilla `linux-ci`    | 8 vCPU, 16384 MiB, 80 GiB | 30 min             | 12 h       | 1440 min       | Baja      | 0                  |
| Sesiones de Claude Code                      | Sesión de agente         | Plantilla `linux-agent` | 4 vCPU, 8192 MiB, 40 GiB  | 60 min             | 24 h       | 15 min         | Normal    | 1                  |
| Compilaciones de macOS desde un equipo Linux | Sesión de desarrollo     | Plantilla `macos-dev`   | 4 vCPU, 8192 MiB, 80 GiB  | 60 min             | 8 h        | 30 min         | Normal    | 0                  |

## Modificar un perfil

Seleccione **Editar** en la página **Perfiles de ejecutor**. Los cambios solo se aplican a los ejecutores que se inicien después. Los trabajos en ejecución conservan su configuración y las solicitudes en espera mantienen su prioridad.

Si cambia el nombre de un perfil de trabajos de GitHub, también cambia su etiqueta. Actualice `runs-on` en sus flujos de trabajo al mismo tiempo. SandRun elimina los ejecutores en espera que tienen la etiqueta anterior. Mientras algún ejecutor con la etiqueta anterior siga ejecutando un trabajo, usted no podrá usar el nombre anterior para otro perfil.

## Eliminar un perfil

Seleccione **Eliminar** y confirme. SandRun finaliza las solicitudes en espera del perfil con el estado **Cancelada** y el motivo **Perfil eliminado**, y elimina sus ejecutores precalentados y en espera. Los ejecutores ocupados terminan su trabajo.
