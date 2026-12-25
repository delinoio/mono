# Cola y runners

SandRun tiene una cola por organización. Los trabajos de GitHub, las sesiones de agente y las sesiones de desarrollo esperan juntos en ella. En esta página se explica el orden de la cola, los estados del trabajo y los motivos de su finalización.

## Dónde ver el trabajo

| Página de la consola       | Contenido                                                                                                                                     |
| -------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| **Resumen**                | Las solicitudes pendientes en el orden de la cola, los runners por estado y los recursos de cada dispositivo. Se actualiza automáticamente.   |
| **Solicitudes**            | Todas las solicitudes, con filtros por tipo, perfil de runner y estado. Selecciona **Mostrar solicitudes finalizadas** para ver el historial. |
| **Runners**                | Todos los runners con su dispositivo. Selecciona **Mostrar runners finalizados** para ver el historial.                                       |
| **Sesiones de desarrollo** | Las sesiones de desarrollo de todos los miembros.                                                                                             |

SandRun conserva las solicitudes y los runners finalizados durante al menos 30 días.

## Orden de la cola

1. SandRun inicia primero la solicitud con mayor prioridad. Si varias solicitudes tienen la misma prioridad, la más antigua va primero. La prioridad viene determinada por el perfil de runner.
2. Si hay un runner precalentado del perfil que esté listo, se asigna a la solicitud.
3. Si no, SandRun solicita un nuevo sandbox a OwnSand. OwnSand selecciona un dispositivo compatible con el sistema invitado y con suficientes vCPU, memoria y espacio en disco disponibles.
4. Si ningún dispositivo tiene suficientes recursos disponibles, la solicitud queda en espera. SandRun elimina un runner precalentado de otro perfil, si lo hay, para liberar capacidad.
5. SandRun continúa con la siguiente solicitud. Una solicitud pequeña puede iniciarse antes que una grande para la que no haya capacidad suficiente.

SandRun nunca detiene un trabajo en ejecución para atender otra solicitud. Vuelve a intentarlo cuando finaliza un runner y, como mínimo, cada 15 segundos.

Una solicitud grande puede esperar mucho tiempo mientras las solicitudes pequeñas usan la capacidad disponible. Asígnale una prioridad mayor o reserva un dispositivo para ella mediante los límites de OwnSand.

## Estados de una solicitud

| Estado           | Significado                                                                                                                                  |
| ---------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| **En cola**      | La solicitud espera un runner. Un trabajo de GitHub permanece en este estado hasta que GitHub lo asigna a un runner.                         |
| **Iniciando**    | Una sesión de agente o de desarrollo tiene un sandbox y SandRun lo está preparando.                                                          |
| **En ejecución** | El trabajo o la sesión está en ejecución.                                                                                                    |
| **Finalizada**   | El trabajo finalizó. SandRun no indica si un trabajo de GitHub se completó correctamente.                                                    |
| **Cancelada**    | La solicitud finalizó antes de iniciarse por acción de un usuario o del origen del trabajo, o porque se eliminó una opción de configuración. |
| **Caducada**     | La solicitud superó el tiempo máximo de espera en la cola.                                                                                   |
| **Fallida**      | El runner no pudo iniciarse o se perdió.                                                                                                     |

## Motivos de finalización de una solicitud

| Motivo de finalización                        | Causa                                                                                                                                      | Qué puedes hacer                                                                                            |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------- |
| **Completada**                                | El trabajo o la sesión finalizó de la forma habitual.                                                                                      | —                                                                                                           |
| **Cancelada por el origen**                   | GitHub o el proveedor canceló el trabajo antes de que se iniciara.                                                                         | —                                                                                                           |
| **Cancelada por el usuario**                  | Un propietario, un administrador o el propietario de la sesión de desarrollo la canceló.                                                   | —                                                                                                           |
| **Tiempo máximo de espera en cola alcanzado** | Ningún dispositivo tuvo capacidad disponible a tiempo.                                                                                     | Aumenta el tiempo máximo de espera en la cola o la prioridad, o añade capacidad.                            |
| **Ningún dispositivo apto**                   | Ningún dispositivo puede ejecutar el perfil, ni siquiera cuando está inactivo.                                                             | Compara el sistema invitado, la imagen y los recursos del perfil con tus dispositivos y sus límites.        |
| **Error al iniciar el runner**                | Fallaron tres intentos de iniciar un runner.                                                                                               | Prueba la imagen. Consulta [Imágenes de runner](/es/guide/sandrun/images).                                  |
| **Runner perdido**                            | El sandbox finalizó o el programa del agente se detuvo con un error. Esto incluye las sesiones de agente que alcanzan un límite de tiempo. | Revisa el **Motivo de finalización** del runner. Aumenta el TTL máximo si el motivo es un límite de tiempo. |
| **Perfil eliminado**                          | Alguien eliminó el perfil de runner.                                                                                                       | Vuelve a crear el perfil y a iniciar el trabajo.                                                            |
| **Integración eliminada**                     | Alguien eliminó el vínculo con OwnSand o la instalación de GitHub, o GitHub suspendió la aplicación.                                       | Vuelve a conectarla y a iniciar el trabajo.                                                                 |
| **Sesión eliminada**                          | Alguien eliminó la sesión de desarrollo o su runner.                                                                                       | —                                                                                                           |
| **TTL de la sesión agotado**                  | La sesión de desarrollo alcanzó su TTL de inactividad o su TTL máximo.                                                                     | Aumenta los límites de tiempo del perfil.                                                                   |
| **Miembro eliminado**                         | El propietario de la sesión de desarrollo dejó la organización.                                                                            | —                                                                                                           |

Cuando falla el inicio de un runner, SandRun elimina el sandbox y vuelve a colocar la solicitud en su posición original en la cola. Tras el tercer intento fallido, la solicitud finaliza.

## Estados de un runner

| Estado                   | Significado                                                                                                         |
| ------------------------ | ------------------------------------------------------------------------------------------------------------------- |
| **Creando**              | OwnSand crea el sandbox. SandRun espera un máximo de 30 minutos.                                                    |
| **Preparando**           | SandRun instala el programa del runner o crea el espacio de trabajo de una sesión de desarrollo.                    |
| **Precalentado**         | El runner está listo y no tiene trabajo asignado.                                                                   |
| **En espera de trabajo** | El programa del runner está conectado y espera su trabajo o sesión.                                                 |
| **Ocupado**              | El runner atiende una solicitud.                                                                                    |
| **Eliminando**           | SandRun elimina el sandbox. Si el dispositivo está desconectado, SandRun continúa cuando vuelve a estar disponible. |
| **Eliminado**            | El sandbox se ha eliminado.                                                                                         |
| **Fallido**              | El inicio falló o el sandbox finalizó sin que SandRun lo solicitara.                                                |

Motivos de finalización de un runner:

| Motivo de finalización             | Causa                                                                                                                                                                                                                    |
| ---------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **Trabajo terminado**              | El trabajo o la sesión finalizó.                                                                                                                                                                                         |
| **Excedente**                      | El grupo tenía más runners en espera que trabajos pendientes, por ejemplo, después de que cancelaras un flujo de trabajo.                                                                                                |
| **Runner precalentado recuperado** | SandRun necesitaba la capacidad de un runner precalentado.                                                                                                                                                               |
| **Eliminado por el usuario**       | Un propietario o administrador eliminó el runner, o un usuario eliminó la sesión de desarrollo.                                                                                                                          |
| **Error de inicio**                | No se pudo iniciar el sandbox o el programa del runner.                                                                                                                                                                  |
| **Sandbox finalizado**             | OwnSand puso fin al sandbox. El texto entre paréntesis indica el motivo en OwnSand: `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (el dispositivo ya no tiene el sandbox) o `CREATE_FAILED`. |
| **Limpieza**                       | SandRun eliminó el runner porque su perfil, integración, vínculo o solicitud ya no existe.                                                                                                                               |

## Cancelar una solicitud

Los propietarios y administradores pueden cancelar una solicitud que esté **En cola**. Abre **Solicitudes**, selecciona **Cancelar** en la fila de la solicitud y confirma con **Cancelar solicitud**.

- **Trabajo de GitHub:** El trabajo permanece en la cola de GitHub hasta que GitHub lo da por finalizado al cabo de 24 horas. Cancela también el flujo de trabajo en GitHub.
- **Sesión de agente:** SandRun devuelve la sesión al proveedor y no vuelve a aceptar la misma solicitud.
- **Sesión de desarrollo:** La sesión finaliza. Su propietario también puede eliminarla con `sandrun session delete`.

No puedes cancelar una solicitud que ya se haya iniciado. Cancela el trabajo en GitHub, detén la sesión en la plataforma del proveedor, elimina la sesión de desarrollo o elimina el runner.

## Eliminar un runner

Los propietarios y administradores pueden eliminar un runner en la página **Runners**. El trabajo que se ejecuta en él se detiene de inmediato y se pierden todos sus archivos. Usa esta opción cuando un trabajo no responda. Si eliminas un runner precalentado, SandRun crea uno nuevo.

## Grupo de dispositivos

La sección **Grupo de dispositivos** de la página **Resumen** muestra las vCPU, la memoria y el espacio en disco utilizados y permitidos en cada dispositivo, así como el número de runners de SandRun por estado. Los recursos utilizados incluyen los de todos los sandboxes de la organización de OwnSand. Si el límite de vCPU es superior al número de vCPU, el dispositivo usa la sobreasignación de recursos. Puedes cambiar los límites en la [consola de OwnSand](https://ownsand.delino.io).

## Próximos pasos

- [Perfiles de runner](/es/guide/sandrun/profiles)
- [Solución de problemas](/es/guide/sandrun/troubleshooting)
