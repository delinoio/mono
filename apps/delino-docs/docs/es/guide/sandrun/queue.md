# Cola y ejecutores

SandRun tiene una cola por organización. Los trabajos de GitHub y las sesiones de desarrollo esperan juntos en ella. En esta página se explican el orden de la cola, los estados de las solicitudes y los ejecutores, y los motivos por los que finalizan.

## Dónde consultar el trabajo

Para consultar las sesiones que otro producto inicia en su nombre, consulte [Sesiones de SandCrew](/es/guide/sandcrew/sessions) o [Ejecuciones de SandFlow](/es/guide/sandflow/runs). Estas sesiones utilizan la misma capacidad de los dispositivos, pero no aparecen en la cola de SandRun ni en la lista de sesiones de desarrollo.

| Página de la consola       | Contenido                                                                                                                                             |
| -------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Vista general**          | Las solicitudes en espera por orden de cola, los ejecutores por estado y los recursos de cada dispositivo. La página se actualiza automáticamente.    |
| **Solicitudes**            | Todas las solicitudes, con filtros por tipo, perfil de ejecutor y estado. Seleccione **Mostrar solicitudes finalizadas** para consultar el historial. |
| **Ejecutores**             | Todos los ejecutores con sus respectivos dispositivos. Seleccione **Mostrar ejecutores finalizados** para consultar el historial.                     |
| **Sesiones de desarrollo** | Las sesiones de desarrollo de todos los miembros                                                                                                      |

SandRun conserva las solicitudes y los ejecutores finalizados durante al menos 30 días.

## Orden de la cola

1. SandRun inicia primero la solicitud con mayor prioridad. Entre las solicitudes con la misma prioridad, la más antigua va primero. La prioridad viene determinada por el perfil de ejecutor.
2. Si el perfil tiene un ejecutor precalentado disponible, se asigna a la solicitud.
3. En caso contrario, SandRun solicita un nuevo sandbox a OwnSand. OwnSand selecciona un dispositivo compatible con el sistema invitado que tenga suficientes vCPU, memoria y espacio en disco disponibles.
4. Si ningún dispositivo tiene suficientes recursos disponibles, la solicitud queda en espera. SandRun elimina un ejecutor precalentado de otro perfil, si lo hay, para liberar capacidad.
5. A continuación, SandRun pasa a la siguiente solicitud, por lo que una solicitud pequeña puede iniciarse antes que una grande para la que no hay capacidad suficiente.

SandRun nunca detiene un trabajo en curso para atender otra solicitud. Vuelve a intentar atender las solicitudes en espera cada vez que finaliza un ejecutor y, como mínimo, cada 15 segundos.

Una solicitud grande puede esperar mucho tiempo mientras las solicitudes pequeñas utilizan la capacidad disponible. Para evitarlo, asígnele una prioridad más alta o utilice los límites de OwnSand para reservarle un dispositivo.

## Estados de una solicitud

| Estado                       | Significado                                                                                                                                                                                            |
| ---------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **En cola**                  | La solicitud está esperando un ejecutor. Un trabajo de GitHub permanece en este estado hasta que GitHub lo asigna a un ejecutor.                                                                       |
| **Iniciando**                | Una sesión de desarrollo ya tiene un sandbox y SandRun lo está preparando.                                                                                                                             |
| **En ejecución**             | El trabajo o la sesión está en ejecución.                                                                                                                                                              |
| **Pausando**                 | SandRun está pausando una sesión de desarrollo.                                                                                                                                                        |
| **En pausa**                 | El propietario puso en pausa la sesión de desarrollo. No está en la cola.                                                                                                                              |
| **En espera de reanudación** | El propietario solicitó reanudar la sesión de desarrollo y esta espera en la cola a que esté disponible el dispositivo que aloja su sandbox.                                                           |
| **Reanudando**               | La sesión de desarrollo se está reanudando.                                                                                                                                                            |
| **Finalizada**               | El trabajo ha finalizado. SandRun no indica si un trabajo de GitHub se completó correctamente.                                                                                                         |
| **Cancelada**                | La solicitud finalizó antes de iniciarse debido a la intervención de un usuario o del origen del trabajo, o a la eliminación de una configuración.                                                     |
| **Caducada**                 | La solicitud superó el tiempo máximo de espera en cola. Una sesión de desarrollo que se intenta reanudar no caduca. Cuando se agota el tiempo máximo de espera en cola, vuelve al estado **En pausa**. |
| **Fallida**                  | El ejecutor no pudo iniciarse o se perdió.                                                                                                                                                             |

## Motivos de finalización de una solicitud

| Motivo de finalización                            | Causa                                                                                              | Qué puede hacer                                                                                                |
| ------------------------------------------------- | -------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------- |
| **Completada**                                    | El trabajo o la sesión finalizó con normalidad.                                                    | —                                                                                                              |
| **Cancelada por el origen**                       | GitHub canceló el trabajo antes de que se iniciara.                                                | —                                                                                                              |
| **Cancelada por el usuario**                      | Un propietario, un administrador o el propietario de la sesión de desarrollo canceló la solicitud. | —                                                                                                              |
| **Se alcanzó el tiempo máximo de espera en cola** | Ningún dispositivo tuvo capacidad disponible a tiempo.                                             | Aumente el tiempo máximo de espera en cola o la prioridad, o añada capacidad.                                  |
| **Ningún dispositivo cumple los requisitos**      | Ningún dispositivo puede ejecutar el perfil, ni siquiera cuando está inactivo.                     | Compare el sistema invitado, la imagen y los recursos del perfil con los dispositivos y sus límites.           |
| **Error al iniciar el ejecutor**                  | Se produjeron tres errores al intentar iniciar un ejecutor.                                        | Pruebe la imagen. Consulte [Imágenes de ejecutores](/es/guide/sandrun/images).                                 |
| **Se perdió el ejecutor**                         | El sandbox finalizó de forma inesperada.                                                           | Compruebe el **Motivo de finalización** del ejecutor. Si se debe a un límite de tiempo, aumente el TTL máximo. |
| **Perfil eliminado**                              | Alguien eliminó el perfil de ejecutor.                                                             | Vuelva a crear el perfil y reinicie el trabajo.                                                                |
| **Integración eliminada**                         | Se eliminó o suspendió la instalación de GitHub.                                                   | Vuelva a conectarla y reinicie el trabajo.                                                                     |
| **Sesión eliminada**                              | Alguien eliminó la sesión de desarrollo o su ejecutor.                                             | —                                                                                                              |
| **TTL de la sesión agotado**                      | La sesión de desarrollo alcanzó su TTL de inactividad o su TTL máximo.                             | Aumente los límites de tiempo del perfil.                                                                      |
| **Error al restaurar**                            | OwnSand no pudo restaurar la sesión de desarrollo en pausa.                                        | Cree una sesión nueva.                                                                                         |
| **Miembro eliminado**                             | El propietario de la sesión de desarrollo dejó la organización.                                    | —                                                                                                              |

Cuando un ejecutor no puede iniciarse, SandRun elimina el sandbox y vuelve a colocar la solicitud en su posición anterior en la cola. Tras el tercer intento fallido, la solicitud finaliza.

## Estados de un ejecutor

| Estado                    | Significado                                                                                                                 |
| ------------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| **Creando**               | OwnSand está creando el sandbox. SandRun espera un máximo de 30 minutos.                                                    |
| **Preparando**            | SandRun está instalando el programa del ejecutor o creando el espacio de trabajo de una sesión de desarrollo.               |
| **Precalentado**          | El ejecutor está listo y no tiene trabajo asignado.                                                                         |
| **A la espera de tareas** | El programa del ejecutor está conectado y espera su trabajo o sesión.                                                       |
| **Ocupado**               | El ejecutor está atendiendo una solicitud.                                                                                  |
| **Eliminando**            | SandRun está eliminando el sandbox. Si el dispositivo está desconectado, SandRun continúa cuando vuelve a estar disponible. |
| **Eliminado**             | Se ha eliminado el sandbox.                                                                                                 |
| **Fallido**               | Se produjo un error al iniciar el ejecutor o el sandbox finalizó sin que SandRun lo solicitara.                             |

Motivos de finalización de un ejecutor:

| Motivo de finalización               | Causa                                                                                                                                                                                                                                      |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **Trabajo completado**               | El trabajo o la sesión finalizó.                                                                                                                                                                                                           |
| **Ejecutor excedente**               | El grupo tenía más ejecutores en espera que trabajos en espera, por ejemplo, tras cancelar un flujo de trabajo.                                                                                                                            |
| **Ejecutor precalentado recuperado** | SandRun necesitaba la capacidad de un ejecutor precalentado.                                                                                                                                                                               |
| **Eliminado por el usuario**         | Un propietario o administrador eliminó el ejecutor, o un usuario eliminó la sesión de desarrollo.                                                                                                                                          |
| **Error de inicio**                  | No se pudo iniciar el sandbox o el programa del ejecutor.                                                                                                                                                                                  |
| **Sandbox finalizado**               | OwnSand finalizó el sandbox. El texto entre paréntesis indica el motivo de OwnSand: `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (el dispositivo ya no tiene el sandbox), `CREATE_FAILED` o `RESTORE_FAILED`. |
| **Limpieza**                         | SandRun eliminó el ejecutor porque su perfil, integración o solicitud ya no existe.                                                                                                                                                        |

## Cancelar una solicitud

Los propietarios y administradores pueden cancelar una solicitud que esté **En cola**. Abra **Solicitudes**, seleccione **Cancelar** en la fila de la solicitud y confirme con **Cancelar solicitud**.

- **Trabajo de GitHub:** El trabajo permanece en la cola de GitHub hasta que GitHub lo finaliza al cabo de 24 horas. Cancele también el flujo de trabajo en GitHub.
- **Sesión de desarrollo:** La sesión finaliza. Su propietario también puede eliminarla con `delino sandrun session delete`.

No puede cancelar una solicitud que ya se haya iniciado. En su lugar, cancele el trabajo en GitHub, elimine la sesión de desarrollo o elimine el ejecutor.

## Eliminar un ejecutor

Los propietarios y administradores pueden eliminar un ejecutor en la página **Ejecutores**. El trabajo que se ejecuta en él se detiene de inmediato y se pierden todos sus archivos. Utilice esta opción cuando un trabajo deje de responder. Si elimina un ejecutor precalentado, SandRun crea uno nuevo.

## Grupo de dispositivos

La sección **Grupo de dispositivos** de la página **Vista general** muestra cuántas vCPU y cuánta memoria y espacio en disco utiliza cada dispositivo, cuánto tiene permitido utilizar y el número de ejecutores de SandRun por estado. Los recursos utilizados incluyen todos los sandboxes de la organización de OwnSand. Si el límite de vCPU es superior al número de vCPU, el dispositivo utiliza la sobreasignación de recursos. Modifique los límites en la [consola de OwnSand](https://console.delino.io/products/ownsand).

## Próximos pasos

- [Perfiles de ejecutor](/es/guide/sandrun/profiles)
- [Solución de problemas](/es/guide/sandrun/troubleshooting)
