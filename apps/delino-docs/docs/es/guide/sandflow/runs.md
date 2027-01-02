# Inspeccionar y recuperar ejecuciones

Abra **Ejecuciones**, seleccione la ejecución y expanda el paso afectado en **Cronología**. Compare los intentos, los tiempos, los dispositivos, los errores y los resultados. Revise los pasos paralelos y los subpasos relacionados. **Abrir conversación** abre la sesión de SandCrew en la organización que se utilizó para ese intento.

## En espera de datos de entrada o capacidad

Compruebe la hora de la próxima activación de un temporizador o de una consulta pendiente. Si hay trabajo en cola, compruebe la [capacidad de los ejecutores](/es/guide/sandrun/queue). Si se requiere una aprobación, revise la solicitud y apruébela o rechácela. Si se espera un evento, seleccione el paso exacto que está en espera y use **Enviar evento** con JSON válido. Una ejecución que ha alcanzado un estado terminal no puede aceptar más datos de entrada.

## Un paso está en pausa

1. Revise el error y cualquier salida capturada. Un comando puede fallar si el código de salida es distinto de cero, se agota el tiempo de espera, falta la salida o esta supera los 512 KiB. La salida de un agente también tiene un límite de 512 KiB. Si el script no puede iniciarse, compruebe SJE en la imagen de Linux.
2. Verifique si ya se realizó alguna acción externa. Si es seguro repetirla, elija **Reintentar** en el paso en pausa. Los pasos paralelos que se completaron correctamente no se repiten.
3. Si la acción se completó correctamente, elija **Proporcionar resultado** en su lugar. Proporcione el resultado verificado en formato JSON, con un tamaño máximo de 64 KiB. Por ejemplo, un comando ejecutado correctamente puede devolver `{"exitCode":0,"stdout":"Linux","stderr":""}`. Un agente requiere que `text` no esté vacío y que `sessionId` esté vacío. El historial conserva el fallo y marca el nuevo intento como manual.

No puede introducir una decisión de un gestor o de un script. Si la [reproducción](/es/guide/sandflow/typescript) falla porque el código no es determinista, corrija el flujo de trabajo e inicie una nueva ejecución. Las modificaciones no cambian la definición de una ejecución en curso. **Cancelar ejecución** detiene el envío de trabajo futuro, pero no el trabajo ya enviado, y no puede deshacer los efectos externos.

## Obtener ayuda

Si el problema persiste, envíe un correo electrónico a [support@delino.io](mailto:support@delino.io). Incluya los ID del flujo de trabajo y de la ejecución, el paso que falló y el mensaje de error. No incluya credenciales, secretos ni entradas privadas del flujo de trabajo. Consulte [Obtener ayuda](/es/guide/getting-started#get-help) para ver las indicaciones generales.
