# Cola y ejecutores

SandRun tiene una cola por organización. Los trabajos de GitHub, las sesiones de agente y las sesiones de desarrollo esperan juntos en ella. En esta página se explican el orden de la cola, los estados de las solicitudes y los ejecutores y los motivos por los que finalizan.

## Dónde ver el trabajo

| Página de la consola       | Contenido                                                                                                                                       |
| -------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| **Vista general**          | Las solicitudes pendientes en el orden de la cola, los ejecutores por estado y los recursos de cada dispositivo. Se actualiza automáticamente.  |
| **Solicitudes**            | Todas las solicitudes, con filtros por tipo, perfil de ejecutor y estado. Seleccione **Mostrar solicitudes finalizadas** para ver el historial. |
| **Ejecutores**             | Todos los ejecutores con su dispositivo. Seleccione **Mostrar ejecutores finalizados** para ver el historial.                                   |
| **Sesiones de desarrollo** | Las sesiones de desarrollo de todos los miembros.                                                                                               |

SandRun conserva las solicitudes y los ejecutores finalizados durante al menos 30 días.

## Orden de la cola

1. SandRun inicia primero la solicitud con mayor prioridad. Si varias solicitudes tienen la misma prioridad, la más antigua va primero. La prioridad viene determinada por el perfil de ejecutor.
2. Si el perfil tiene un ejecutor precalentado listo, la solicitud lo recibe.
3. Si no, SandRun solicita un nuevo entorno aislado a OwnSand. OwnSand selecciona un dispositivo compatible con el sistema invitado y con suficientes vCPU, memoria y espacio en disco disponibles.
4. Si ningún dispositivo tiene suficientes recursos disponibles, la solicitud queda en espera. SandRun elimina un ejecutor precalentado de otro perfil, si lo hay, para liberar capacidad.
5. Después, SandRun continúa con la siguiente solicitud, así que una solicitud pequeña puede iniciarse antes que una grande para la que no haya capacidad suficiente.

SandRun nunca detiene un trabajo en ejecución para atender otra solicitud. Vuelve a intentar las solicitudes en espera cuando finaliza un ejecutor y, como mínimo, cada 15 segundos.

Una solicitud grande puede esperar mucho tiempo mientras las solicitudes pequeñas usan la capacidad disponible. Para evitarlo, asígnele una prioridad mayor o reserve un dispositivo para ella mediante los límites de OwnSand.

## Estados de una solicitud

| Estado                       | Significado                                                                                                                                                                      |
| ---------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **En cola**                  | La solicitud está esperando un ejecutor. Un trabajo de GitHub permanece en este estado hasta que GitHub lo asigna a un ejecutor.                                                 |
| **Iniciando**                | Una sesión de agente o de desarrollo tiene un entorno aislado y SandRun lo está preparando.                                                                                      |
| **En ejecución**             | El trabajo o la sesión está en ejecución.                                                                                                                                        |
| **Pausando**                 | SandRun está pausando una sesión de desarrollo.                                                                                                                                  |
| **En pausa**                 | El propietario pausó la sesión de desarrollo. No está en la cola.                                                                                                                |
| **En espera de reanudación** | El propietario reanudó la sesión de desarrollo, que espera en la cola el dispositivo que contiene su entorno aislado.                                                            |
| **Reanudando**               | La sesión de desarrollo se está reanudando.                                                                                                                                      |
| **Finalizada**               | El trabajo finalizó. SandRun no indica si un trabajo de GitHub se completó correctamente.                                                                                        |
| **Cancelada**                | La solicitud finalizó antes de iniciarse por acción de un usuario o del origen del trabajo, o porque se eliminó una opción de configuración.                                     |
| **Caducada**                 | La solicitud superó el tiempo máximo de espera en cola. Una sesión de desarrollo reanudada no caduca. Cuando se agota su tiempo máximo de espera en cola, vuelve a **En pausa**. |
| **Fallida**                  | El ejecutor no pudo iniciarse o se perdió.                                                                                                                                       |

## Motivos de finalización de una solicitud

| Motivo de finalización                            | Causa                                                                                                                                              | Qué puede hacer                                                                                               |
| ------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| **Completada**                                    | El trabajo o la sesión finalizó con normalidad.                                                                                                    | —                                                                                                             |
| **Cancelada por el origen**                       | GitHub o el proveedor canceló el trabajo antes de que se iniciara.                                                                                 | —                                                                                                             |
| **Cancelada por el usuario**                      | Un propietario, un administrador o el propietario de la sesión de desarrollo la canceló.                                                           | —                                                                                                             |
| **Se alcanzó el tiempo máximo de espera en cola** | Ningún dispositivo tuvo capacidad disponible a tiempo.                                                                                             | Aumente el tiempo máximo de espera en cola o la prioridad, o añada capacidad.                                 |
| **Ningún dispositivo cumple los requisitos**      | Ningún dispositivo puede ejecutar el perfil, ni siquiera cuando está inactivo.                                                                     | Compare el sistema invitado, la imagen y los recursos del perfil con sus dispositivos y los límites de estos. |
| **Error al iniciar el ejecutor**                  | Fallaron tres intentos de iniciar un ejecutor.                                                                                                     | Pruebe la imagen. Consulte [Imágenes de ejecutor](/es/guide/sandrun/images).                                  |
| **Se perdió el ejecutor**                         | El entorno aislado finalizó o el programa del agente se detuvo con un error. Esto incluye las sesiones de agente que alcanzan un límite de tiempo. | Revise el **Motivo de finalización** del ejecutor. Aumente el TTL máximo si el motivo es un límite de tiempo. |
| **Perfil eliminado**                              | Alguien eliminó el perfil de ejecutor.                                                                                                             | Vuelva a crear el perfil y a iniciar el trabajo.                                                              |
| **Integración eliminada**                         | Alguien eliminó el vínculo con OwnSand o la instalación de GitHub, o GitHub suspendió la aplicación.                                               | Vuelva a conectarla y a iniciar el trabajo.                                                                   |
| **Sesión eliminada**                              | Alguien eliminó la sesión de desarrollo o su ejecutor.                                                                                             | —                                                                                                             |
| **TTL de la sesión agotado**                      | La sesión de desarrollo alcanzó su TTL de inactividad o su TTL máximo.                                                                             | Aumente los límites de tiempo del perfil.                                                                     |
| **Error al restaurar**                            | OwnSand no pudo restaurar la sesión de desarrollo en pausa.                                                                                        | Cree una sesión nueva.                                                                                        |
| **Miembro eliminado**                             | El propietario de la sesión de desarrollo dejó la organización.                                                                                    | —                                                                                                             |

Cuando un ejecutor no consigue iniciarse, SandRun elimina el entorno aislado y vuelve a colocar la solicitud en su posición original en la cola. Tras el tercer intento fallido, la solicitud finaliza.

## Estados de un ejecutor

| Estado                    | Significado                                                                                                                         |
| ------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| **Creando**               | OwnSand está creando el entorno aislado. SandRun espera un máximo de 30 minutos.                                                    |
| **Preparando**            | SandRun está instalando el programa del ejecutor o creando el espacio de trabajo de una sesión de desarrollo.                       |
| **Precalentado**          | El ejecutor está listo y no tiene trabajo asignado.                                                                                 |
| **A la espera de tareas** | El programa del ejecutor está conectado y espera su trabajo o sesión.                                                               |
| **Ocupado**               | El ejecutor está atendiendo una solicitud.                                                                                          |
| **Eliminando**            | SandRun está eliminando el entorno aislado. Si el dispositivo está desconectado, SandRun continúa cuando vuelve a estar disponible. |
| **Eliminado**             | El entorno aislado se ha eliminado.                                                                                                 |
| **Fallido**               | El inicio falló o el entorno aislado finalizó sin que SandRun lo solicitara.                                                        |

Motivos de finalización de un ejecutor:

| Motivo de finalización               | Causa                                                                                                                                                                                                                                                      |
| ------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Trabajo completado**               | El trabajo o la sesión finalizó.                                                                                                                                                                                                                           |
| **Ejecutor excedente**               | El grupo tenía más ejecutores en espera que trabajos pendientes, por ejemplo, después de que usted cancelara un flujo de trabajo.                                                                                                                          |
| **Ejecutor precalentado recuperado** | SandRun necesitaba la capacidad de un ejecutor precalentado.                                                                                                                                                                                               |
| **Eliminado por el usuario**         | Un propietario o administrador eliminó el ejecutor, o un usuario eliminó la sesión de desarrollo.                                                                                                                                                          |
| **Error de inicio**                  | No se pudo iniciar el entorno aislado o el programa del ejecutor.                                                                                                                                                                                          |
| **Entorno aislado finalizado**       | OwnSand puso fin al entorno aislado. El texto entre paréntesis indica el motivo en OwnSand: `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (el dispositivo ya no tiene el entorno aislado), `CREATE_FAILED` o `RESTORE_FAILED`. |
| **Limpieza**                         | SandRun eliminó el ejecutor porque su perfil, su integración, el vínculo o la solicitud ya no existe.                                                                                                                                                      |

## Cancelar una solicitud

Los propietarios y administradores pueden cancelar una solicitud que esté **En cola**. Abra **Solicitudes**, seleccione **Cancelar** en la fila de la solicitud y confirme con **Cancelar solicitud**.

- **Trabajo de GitHub:** El trabajo permanece en la cola de GitHub hasta que GitHub lo da por finalizado al cabo de 24 horas. Cancele también el flujo de trabajo en GitHub.
- **Sesión de agente:** SandRun devuelve la sesión al proveedor y no vuelve a aceptar la misma solicitud.
- **Sesión de desarrollo:** La sesión finaliza. Su propietario también puede eliminarla con `sandrun session delete`.

No puede cancelar una solicitud que ya se haya iniciado. En su lugar, cancele el trabajo en GitHub, detenga la sesión en la plataforma del proveedor, elimine la sesión de desarrollo o elimine el ejecutor.

## Eliminar un ejecutor

Los propietarios y administradores pueden eliminar un ejecutor en la página **Ejecutores**. El trabajo que se ejecuta en él se detiene de inmediato y se pierden todos sus archivos. Use esta opción cuando un trabajo no responda. Si elimina un ejecutor precalentado, SandRun crea uno nuevo.

## Grupo de dispositivos

La sección **Grupo de dispositivos** de la página **Vista general** muestra las vCPU, la memoria y el espacio en disco utilizados y permitidos en cada dispositivo, así como el número de ejecutores de SandRun por estado. Los recursos utilizados incluyen los de todos los entornos aislados de la organización de OwnSand. Si el límite de vCPU es superior al número de vCPU, el dispositivo usa la sobreasignación de recursos. Usted puede cambiar los límites en la [consola de OwnSand](https://ownsand.delino.io).

## Próximos pasos

- [Perfiles de ejecutor](/es/guide/sandrun/profiles)
- [Solución de problemas](/es/guide/sandrun/troubleshooting)
