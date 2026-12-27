# SandCrew

SandCrew ejecuta Claude Code u OpenAI Codex en un sandbox en uno de los dispositivos de su organización. Puede enviar mensajes, revisar los cambios en los archivos y responder al agente desde un navegador o en [DeliDev](/es/guide/delidev). No necesita mantener el navegador abierto.

## Probar una sesión

1. Abra [SandCrew](https://console.delino.io/products/sandcrew) para trabajar por su cuenta. Si trabaja en equipo, seleccione primero la organización en [Delino Console](https://console.delino.io). Si es la primera sesión, [prepare un ejecutor y una credencial del proveedor](/es/guide/sandcrew/setup).
2. Seleccione **Nueva sesión**, elija el agente y compruebe el perfil del ejecutor. Asigne a la sesión una etiqueta que el equipo pueda ver. Elija un modelo o un modo si el agente ofrece esa opción.
3. Deje vacío el campo **Secretos de la sesión**. Para el primer mensaje, pruebe con «Crea un archivo llamado greeting.txt que contenga Hello y luego muéstrame el cambio». Inicie la sesión.
4. Espere a que se inicie el ejecutor. Revise las llamadas a herramientas y el cambio en el archivo en el chat. Pida una modificación o seleccione **Detener** para interrumpir un turno.

**Las sesiones nuevas aprueban automáticamente las solicitudes de uso de herramientas.** Utilice un espacio de trabajo desechable. El código que se ejecute en él puede leer la credencial del proveedor y los secretos seleccionados. Consulte [Credenciales y secretos](/es/guide/sandcrew/secrets) antes de conceder a un agente acceso a otro servicio.

El espacio de trabajo está vacío al inicio. SandCrew no descarga un repositorio ni abre una solicitud de extracción por usted. Antes de finalizar la sesión, indique al agente qué repositorio debe descargar y dónde debe guardar el trabajo fuera del sandbox.

- [Gestione las sesiones](/es/guide/sandcrew/sessions) para cambiar los permisos, reanudar el trabajo o reutilizar una transcripción.
- [Solucione problemas de una sesión](/es/guide/sandcrew/troubleshooting) si no puede iniciarla o reanudarla.
- [Utilice SandFlow](/es/guide/sandflow) para combinar el trabajo del agente con comandos y decisiones.
