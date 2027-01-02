# Solución de problemas de SandCrew

## No hay ningún perfil de ejecutor disponible

Compruebe la organización y pida al propietario o al administrador de SandCrew que [permita un perfil que cumpla los requisitos](/es/guide/sandcrew/setup). Si el perfil figura como no encontrado, elimínelo de la lista de perfiles permitidos y seleccione uno existente. Si la opción que eligió desapareció mientras editaba el formulario, vuelva a elegir una antes de iniciar la sesión.

## El agente no puede iniciarse

- **Falta una credencial:** Compruebe el proveedor seleccionado en **Configuración**. Una credencial personal tiene prioridad sobre una credencial compartida que funciona correctamente. Sustituya la credencial caducada o elimínela para usar la compartida.
- **No se cargaron las opciones del agente:** Vuelva a intentar la consulta o inicie el agente con los valores predeterminados del proveedor.
- **Se ha alcanzado el límite de sesiones** (`resource_exhausted`): Guarde el trabajo que necesite, elimine una sesión que no utilice o pida a un administrador que revise el límite.
- **No hay respuesta tras el inicio:** Consulte primero **Mis sesiones**. Vuelva a intentarlo con los mismos valores en el mismo formulario. Si modifica los campos, puede que se cree otra sesión.

## La sesión no avanza

**En cola** significa que la sesión está a la espera de un dispositivo que cumpla los requisitos. Pida al equipo que compruebe la capacidad y los [límites de la cola del perfil](/es/guide/sandrun/queue). Si se agota el tiempo de espera inicial, inicie una nueva sesión. Si se agota el tiempo de espera para reanudar la sesión, esta permanecerá en pausa. Seleccione **Volver a intentar reanudar** cuando vuelva a haber capacidad disponible en el dispositivo original.

El estado **Desconectada** significa que el dispositivo está temporalmente sin conexión. Espere a que se vuelva a conectar. Si SandCrew informa de que se ha perdido el dispositivo o de que la restauración ha fallado, la sesión ha finalizado. [Inicie una nueva sesión a partir de la transcripción](/es/guide/sandcrew/sessions) y recupere sus archivos del lugar donde los guardó.

## Obtener ayuda

Si el problema persiste, envíe un correo electrónico a [support@delino.io](mailto:support@delino.io). Incluya el ID de la sesión, el mensaje de error y los pasos que llevaron al problema. No incluya credenciales, secretos ni prompts. Consulte [Obtener ayuda](/es/guide/getting-started#get-help) para ver las indicaciones generales.
