# Trabajar en DeliDev

La barra lateral contiene **Bandeja de entrada**, **Sesiones**, **Flujos de trabajo**, **Cómputo**, **Entornos**, **Administración**, **Cuenta y facturación** y **Ajustes**. Pulse `⌘K` o `Ctrl+K` para buscar una vista o una organización.

## Revisar la bandeja de entrada

La **Bandeja de entrada** reúne lo que requiere su atención en la organización seleccionada:

- Sesiones de SandCrew que necesitan su intervención, se están poniendo en pausa o están en pausa. Abra una sesión para responder o reanude una que esté en pausa.
- Pasos de aprobación de SandFlow. Seleccione **Aprobar** o **Rechazar**.
- Solicitudes de SandRun fallidas o caducadas.
- Invitaciones a organizaciones. Pegue el ID o el enlace de la invitación para aceptarla.

## Responder a un agente

**Sesiones** muestra únicamente sus sesiones. Seleccione **Nueva sesión**, elija Claude Code u OpenAI Codex, un perfil de ejecutor permitido y los permisos, y escriba el primer mensaje. Al principio está seleccionado **Aprobar automáticamente**. Elija **Pedir permiso antes de ejecutar herramientas** si quiere responder usted a cada solicitud de permiso. Antes de empezar, [compruebe qué puede leer el sandbox](/es/guide/sandcrew/secrets). Si no hay ningún perfil de ejecutor, consulte la [guía de configuración de SandCrew](/es/guide/sandcrew/setup).

Abra una sesión para leer los mensajes, revisar las llamadas a herramientas y los cambios en los archivos, y responder a las solicitudes de permiso pendientes. Envíe un mensaje o una decisión para [reanudar una sesión en pausa](/es/guide/sandcrew/sessions). La opción **Detener** también funciona mientras un agente espera permiso.

## Ejecutar un agente local {#local-agents}

La aplicación de escritorio puede ejecutar un agente de programación instalado en su equipo, con el inicio de sesión propio de ese agente. No necesita iniciar sesión en Delino. Abra **Sesiones** y seleccione **Agentes locales**, o seleccione **Usar agentes locales sin iniciar sesión** en la pantalla de inicio de sesión. Agregue una carpeta permitida, elija un [agente compatible con BYOA](/es/guide/byoa/agents), escriba la tarea y seleccione **Ejecutar localmente**. Responda en la aplicación a las solicitudes de permiso del agente.

## Revisar una ejecución

Abra **Cómputo** para ver las solicitudes de SandRun, incluidas las finalizadas. Para cancelar una solicitud en cola, seleccione **Cancelar solicitud** y confirme. Esto impide que SandRun asigne un ejecutor. Si se trata de un trabajo de GitHub Actions, cancele también el trabajo en GitHub. Consulte [Gestionar la cola](/es/guide/sandrun/queue). En **Cómputo** también se gestionan las sesiones de desarrollo, los perfiles de ejecutor, las integraciones y las claves de API.

## Gestionar un sandbox

Abra **Entornos** para gestionar los dispositivos, los [sandboxes de OwnSand](/es/guide/ownsand/sandboxes), las instantáneas, las plantillas, los tokens de registro y las claves de API. Puede pausar un sandbox en ejecución o reanudar uno en pausa. Gestione las sesiones de programación desde **Sesiones**, no desde la lista de sandboxes.

## Ejecutar un flujo de trabajo

Abra **Flujos de trabajo** para crear y ejecutar [flujos de trabajo de SandFlow](/es/guide/sandflow), seguir los pasos de cada ejecución, aprobar o rechazar un paso pendiente y añadir entradas a la memoria del flujo.

## Gestionar su equipo y la facturación

En **Administración** se gestionan los miembros, las invitaciones, la configuración del equipo, las credenciales y los secretos de SandCrew, y la política de SandCrew. Solo el propietario puede cambiar el [acceso a los productos](/es/guide/getting-started/console). DeliDev no envía las invitaciones por correo: copie el ID de la invitación y envíeselo a su compañero. En **Cuenta y facturación** se gestionan su perfil y las [cuentas de facturación](/es/guide/accounts-billing), incluidas la suscripción, las recargas y las facturas.

## Encontrar una vista u organización que no aparece

Si falta una vista en la barra lateral, no puede usar ese producto en la organización seleccionada. Cambie de organización o solicite al propietario el [acceso al producto](/es/guide/getting-started/console). Si falta una organización, compruebe con qué cuenta ha iniciado sesión.
