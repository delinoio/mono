# Gestionar sesiones

Abra **Sesiones** → **Mis sesiones** y seleccione una etiqueta. En **Todas las sesiones** también se muestran las etiquetas, los propietarios, los proveedores, los estados y las horas de las sesiones de otros miembros. Solo usted puede leer su transcripción y controlar su sesión, aunque otro miembro sea administrador.

## Supervisar un turno

En las opciones del chat, cambie **Permisos** de **Aprobar automáticamente** a **Pedir permiso antes de ejecutar herramientas** para revisar las solicitudes posteriores. Revise la acción propuesta y elija una de las respuestas que ofrece el agente. La transcripción también registra las aprobaciones automáticas. Una solicitud de permiso no constituye una barrera de seguridad: el sandbox limita los recursos a los que puede acceder el código.

Utilice los controles de modelo y modo del agente cuando estén disponibles. Las sesiones de solo lectura tienen una política fija y no ofrecen opciones de permisos ni de modo. **Detener** interrumpe el turno, no la sesión. No deshace los cambios ya realizados.

Para recibir notificaciones del navegador, actívelas en **Configuración** y conceda el permiso correspondiente en el navegador. Esta opción se aplica a su cuenta en todas las organizaciones en ese navegador. Repita el proceso en cada navegador que utilice.

## Reanudar una sesión en pausa

Una vez transcurrido el [tiempo de espera antes de la pausa](/es/guide/sandcrew/setup), la sesión se pone en pausa si está a la espera de su próximo mensaje o de una decisión sobre permisos. La sesión sigue ocupando espacio en disco. Los dispositivos que guardan el estado de la memoria en disco liberan recursos de CPU y memoria. Los demás dispositivos mantienen en memoria la máquina en pausa.

Envíe un mensaje o responda a la solicitud pendiente. Si la sesión aún está entrando en pausa, SandCrew guarda su entrada y solicita que se reanude la sesión una vez finalizado el proceso de pausa. **Reanudación en cola** significa que el dispositivo original debe tener capacidad disponible. No es necesario volver a enviar el mensaje.

## Conservar el trabajo o empezar de nuevo

Las sesiones no tienen una duración máxima fija, pero las sesiones en pausa pueden caducar. Guarde los archivos fuera del sandbox antes de la hora de eliminación. Cuando vence el plazo de retención, SandCrew elimina el sandbox y finaliza la sesión.

Las sesiones finalizadas conservan su transcripción. Seleccione **Iniciar una nueva sesión a partir de la transcripción** y describa qué hacer a continuación. El nuevo espacio de trabajo contiene el archivo `.sandcrew/previous-session.md` con los mensajes, los planes, los títulos de las herramientas, los cambios y los registros de permisos, pero no los archivos originales ni la salida sin procesar de las herramientas. Vuelva a obtener una copia del trabajo guardado.

**Eliminar sesión** borra permanentemente la sesión y su transcripción. No utilice esta opción para poner el trabajo en pausa.
