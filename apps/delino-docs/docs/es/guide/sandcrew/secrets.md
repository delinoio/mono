# Credenciales y secretos

Una credencial de proveedor permite al agente usar un modelo. Los secretos de sesión son variables de entorno opcionales para otros servicios. No use ninguno de los dos para almacenar valores que el código del sandbox no deba poder leer.

## Elegir una credencial de proveedor

Abra **Configuración** → **Sus credenciales de proveedores** en la organización correcta. Seleccione **Configurar** para el proveedor, elija el tipo y guarde el valor.

- **Claude Code:** Proporcione una clave de API o el token obtenido con `claude setup-token`.
- **OpenAI Codex:** Proporcione una clave de API o elija un archivo `auth.json`. El archivo debe contener un objeto JSON de 64 KiB como máximo. Que el JSON sea válido no garantiza que el proveedor acepte el inicio de sesión.

Su credencial tiene prioridad sobre la de la organización para ese proveedor. Si elimina la suya, las sesiones nuevas usarán la compartida si está disponible y se puede utilizar. Los propietarios y los administradores de SandCrew pueden configurar una credencial por proveedor en **Configuración de la organización**. Comparta una credencial solo si confía en todos los miembros que pueden usarla.

Para OpenAI Codex, la organización puede compartir una clave de API. Puede usar un archivo de inicio de sesión `auth.json` en **Sus credenciales de proveedor**. Si su organización compartía anteriormente un archivo `auth.json`, añada su propia credencial de Codex antes de iniciar una nueva sesión. Los propietarios y los administradores de SandCrew pueden eliminar el archivo anterior en **Configuración de la organización** o sustituirlo por una clave de API. Las sesiones ya iniciadas conservan el archivo que recibieron.

SandCrew no vuelve a mostrar los valores guardados. Use **Reemplazar** para cambiar un valor. Cambiar una credencial de proveedor no revoca la que recibió una sesión en curso. Si se filtra, revóquela a través del proveedor y reemplácela antes de iniciar una nueva sesión.

## Pasar un secreto a una sola sesión

1. En **Configuración** → **Secretos de la sesión**, seleccione **Añadir secreto**. Elija un nombre como `PROJECT_READ_TOKEN` y pegue un valor de corta duración que solo conceda los permisos necesarios para la tarea.
2. En **Nueva sesión**, seleccione el secreto. De forma predeterminada, no hay ninguno seleccionado. Haga referencia a la variable por su nombre en las instrucciones para el agente. No pegue el valor en el chat ni pida al agente que lo muestre.
3. Cuando termine, revoque el valor en el servicio de origen. Elimine el secreto guardado si ya no lo necesita. Si es necesario reiniciar el proceso del agente al reanudar la sesión, el proceso recibirá los valores actuales de los secretos seleccionados y omitirá los eliminados.

Puede guardar 100 secretos por organización para uso personal. Los nombres deben ser únicos y contener entre 1 y 128 caracteres ASCII: letras, dígitos o guiones bajos. No empiece el nombre con un dígito ni con `SANDCREW_`, ni use una variable reservada del agente. Cada valor admite hasta 32 KiB y no puede contener el carácter NUL. Los nombres y valores seleccionados admiten un máximo de 192 KiB en conjunto. Si la solicitud de inicio completa supera los 256 KiB, seleccione menos secretos o secretos de menor tamaño.
