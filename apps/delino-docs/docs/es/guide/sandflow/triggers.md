# Desencadenadores y memoria

## Elegir cuándo iniciar una ejecución

Edite un flujo de trabajo y compruebe la organización, el perfil de Linux y el agente. Deje vacíos ambos campos de desencadenadores para permitir solo los inicios manuales. Aunque los desencadenadores estén habilitados, puede iniciar una ejecución manualmente.

- **Intervalo en segundos:** Introduzca un intervalo de entre 60 y 31 536 000 segundos (365 días). Tras un retraso, el programador agrupa los intervalos omitidos en un único inicio programado. Si alguna ejecución del flujo de trabajo está en curso, en espera de datos o de aprobación, o en pausa, el programador registra la omisión y vuelve a comprobar el estado en el siguiente intervalo. Los inicios manuales y por evento siguen disponibles mientras haya una ejecución anterior sin finalizar.
- **Evento de inicio:** Introduzca un nombre. El nombre indicado en una solicitud `StartRun` autenticada debe coincidir con ese nombre. Asigne a cada entrega su propio ID de solicitud, un UUID v7 en minúsculas, y reutilícelo al reintentar la misma entrega. Esta solicitud inicia una ejecución. En cambio, la opción **Enviar evento** de la [cronología](/es/guide/sandflow/runs) permite responder a un paso de una ejecución existente.

Una programación no concede permiso para ejecutar comandos. El gestor de solo lectura de un objetivo solicita su aprobación antes de enviar comandos o agentes a ejecutarse, a menos que habilite explícitamente la delegación sin supervisión. Revise primero las restricciones y los permisos del trabajo delegado. En el caso de un script, añada [llamadas de aprobación](/es/guide/sandflow/typescript) donde necesite que se tome una decisión.

## Conservar el contexto entre ejecuciones

Abra **Memoria** y guarde una nota en Markdown, por ejemplo, con la fecha del último informe. No incluya secretos. Solo los flujos de trabajo con objetivo reciben la nota; los flujos de TypeScript no la reciben. Cada ejecución comienza con una copia de la definición y de la memoria. Los cambios que haga en ellas se aplicarán a las ejecuciones futuras. El gestor del objetivo lee la nota y puede reemplazarla al finalizar la ejecución si la revisión no ha cambiado.

Busque en el **Historial de cambios** para encontrar un valor anterior. Si alguien cambió la revisión en otra pestaña, copie sus cambios locales antes de descartar el borrador y vuelva a aplicarlos al texto nuevo. Al seleccionar **Borrar memoria**, se eliminan todas las revisiones. No se puede guardar un documento vacío. Las ejecuciones existentes conservan sus registros.

Los nombres de los flujos de trabajo y de los desencadenadores admiten hasta 200 bytes en UTF-8 cada uno, el código fuente hasta 128 KiB y las restricciones hasta 16 KiB. Cada entrada JSON y cada documento de memoria admiten hasta 64 KiB. Las búsquedas de revisiones admiten hasta 512 bytes.
