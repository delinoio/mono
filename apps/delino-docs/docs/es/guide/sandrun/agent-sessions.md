# Sesiones de agentes

SandRun ejecuta sesiones en la nube de agentes de programación en sus dispositivos. El servicio de agentes del proveedor sigue controlando la sesión y llamando al modelo, pero los comandos, los cambios en los archivos y el repositorio están en un entorno aislado en su dispositivo.

SandRun admite Claude Code, Cursor y Devin en sistemas invitados Linux y macOS. OpenAI Codex no está disponible: aparece en la consola, pero usted no puede guardar un perfil de ejecutor para él.

Si quiere que un agente de su propio equipo utilice otro sistema, use el [servidor MCP](/es/guide/sandrun/mcp) en su lugar.

## Requisitos de cada proveedor

| Elemento                  | Claude Code                                                                                          | Cursor                                                                        | Devin                                                                    |
| ------------------------- | ---------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- | ------------------------------------------------------------------------ |
| Función del proveedor     | [Entornos autohospedados](https://code.claude.com/docs/en/self-hosted-environments), en beta pública | [Grupos autohospedados](https://cursor.com/docs/cloud-agent/self-hosted/pool) | [Outposts](https://docs.devin.ai/cloud/outposts/overview)                |
| Plan del proveedor        | Team o Enterprise                                                                                    | Enterprise                                                                    | Pro, Max o Teams                                                         |
| Rol en el proveedor       | Propietario                                                                                          | Administrador del equipo                                                      | Administrador de la cuenta o un rol con permiso de escritura en Outposts |
| Credenciales para SandRun | Clave de entorno                                                                                     | Clave de API de la cuenta de servicio                                         | Token de API y token de outpost                                          |
| Configuración en SandRun  | —                                                                                                    | Nombre del grupo                                                              | Nombre del outpost                                                       |
| Programa del ejecutor     | `claude`                                                                                             | `agent`                                                                       | `devin`                                                                  |

Los planes y precios de los proveedores pueden cambiar, así que consulte la documentación del proveedor.

## Cómo se ejecuta una sesión

1. Un usuario inicia una sesión en el servicio del proveedor y selecciona el entorno, grupo u outpost que usted ha configurado.
2. El proveedor avisa a SandRun de que hay una sesión en espera. SandRun crea una solicitud para el perfil de ejecutor de la integración.
3. SandRun crea un entorno aislado, instala el programa del agente si falta y lo inicia exclusivamente para esa sesión.
4. El agente trabaja hasta que la sesión termina o permanece inactiva. Entonces el programa se cierra, la solicitud pasa al estado **Finalizada** con el resultado **Completada** y SandRun elimina el entorno aislado.

**Advertencia:** Todo lo que haya en el entorno aislado se pierde cuando termina la sesión. Indique al agente que envíe su trabajo al repositorio remoto antes de que termine la sesión. Si un usuario reanuda una sesión anterior, se le asigna un nuevo entorno aislado.

## Configurar una integración

Los pasos son los mismos para todos los proveedores. Primero, configure el servicio del proveedor como se explica en las secciones siguientes.

1. En la [consola de SandRun](https://sandrun.delino.io), abra **Integraciones** y seleccione **Crear integración de agente**.
2. Seleccione el **Proveedor**, introduzca un **Nombre** y complete las credenciales y los ajustes. Seleccione **Crear integración**.
3. Abra **Perfiles de ejecutor** y seleccione **Crear perfil de ejecutor**. En **Tipo de carga de trabajo**, seleccione **Sesión de agente** y, en **Integración de agente**, seleccione la integración. Use una imagen con las [herramientas para este proveedor](/es/guide/sandrun/images).
4. Inicie una sesión en el servicio del proveedor. La página **Solicitudes** muestra una solicitud del tipo **Sesión de agente**.

SandRun solo acepta sesiones mientras la integración tenga un perfil de ejecutor y el vínculo con OwnSand esté **Activo**. Si una integración tiene más de un perfil, todas las sesiones se asignan al perfil más antiguo. Para usar distintos tamaños o sistemas, cree un entorno, grupo u outpost para cada uno, con una integración para cada uno.

## Claude Code

Configure Claude Code:

1. Un propietario de la organización de Claude abre la [página de entornos en la nube](https://claude.ai/admin-settings/cloud-environments) y activa **Permitir entornos autohospedados**.
2. En **Entornos autohospedados**, seleccione **Nuevo** e introduzca un nombre.
3. Seleccione **Copiar clave de entorno**. Claude muestra la clave una sola vez. La clave caduca a los 365 días de crearla.

En SandRun, cree una integración con el proveedor Claude Code y la **Clave de entorno**.

Para iniciar una sesión, abra [claude.ai/code](https://claude.ai/code) y seleccione su entorno. También se admiten las sesiones iniciadas desde las aplicaciones móviles y de escritorio, desde tareas programadas y desde `claude --cloud`.

**Repositorios.** El ejecutor clona el repositorio mediante HTTPS. SandRun no proporciona ninguna credencial de Git al ejecutor. Los repositorios públicos funcionan sin configuración adicional. Para acceder a un repositorio privado o enviar cambios al repositorio remoto, la imagen debe proporcionar una credencial que funcione sin intervención del usuario, por ejemplo, mediante un asistente de credenciales. La imagen también debe tener configurada una identidad de Git:

```sh
git config --system user.name "Claude"
git config --system user.email "noreply@anthropic.com"
```

**Límites.**

- Claude Code no admite sistemas invitados Windows.
- Una solicitud de sesión es válida durante 15 minutos. Si no hay ningún ejecutor listo en ese plazo, la solicitud termina con el resultado **Caducada** y Claude Code envía una nueva. Si esto ocurre con frecuencia, configure la **Cantidad de entornos en espera** o establezca una prioridad alta.
- Tras 30 minutos de inactividad, el ejecutor se detiene. El siguiente mensaje del usuario inicia un nuevo ejecutor.
- El ejecutor se detiene 5 minutos antes de que se alcance el **TTL máximo** del perfil para que la sesión pueda continuar en un nuevo ejecutor.

## Cursor

La documentación de Cursor también utiliza el nombre Grok Build para este producto.

Configure Cursor:

1. Un administrador del equipo abre la configuración de las máquinas autohospedadas en el panel de Cloud Agents y activa **Habilitar máquinas autohospedadas**.
2. Cree una [cuenta de servicio](https://cursor.com/docs/account/enterprise/service-accounts) y una clave de API para ella. La clave necesita permiso para ejecutar agentes en la nube. Las claves de usuario y las personales no funcionan.
3. Elija un nombre para el grupo, por ejemplo, `sandrun-linux`. Use un grupo sin repositorio, que Cursor denomina grupo para cualquier repositorio (any-repo). Si el grupo aún no existe, el primer proceso de trabajo lo crea. Para registrarlo de antemano, use la API de Cloud Agents.

En SandRun, cree una integración con el proveedor Cursor, la **Clave de API de la cuenta de servicio** y el **Nombre del grupo autoalojado de Cursor**.

Para iniciar una sesión, seleccione el grupo en la aplicación web de Cloud Agents. En Slack, añada `pool=<pool-name>` al mensaje para el agente. Si un administrador ha restringido el acceso al grupo a una lista de usuarios, añada la cuenta de servicio de SandRun a esa lista.

**Repositorios.** El agente se inicia en el directorio personal, sin ningún repositorio. SandRun no activa la clonación automática de Cursor. El propio agente debe clonar el repositorio, por lo que la imagen debe proporcionar una credencial de Git para los repositorios privados. Usted puede incluir en la imagen una regla de Cursor con las instrucciones de clonación en `~/.cursor/rules`.

**Límites.**

- Cuando termina una sesión, el proceso de trabajo espera 10 minutos a que llegue el siguiente mensaje y luego se detiene.
- Una cuenta de servicio de Cursor puede supervisar un máximo de 4 grupos. Use otra cuenta de servicio para añadir más integraciones.
- Cuando SandRun finaliza una solicitud en espera, por ejemplo, al alcanzarse el tiempo máximo de espera en cola, el usuario ve un mensaje de error en la sesión de Cursor.

## Devin

Configure Devin:

1. En la [aplicación de Devin](https://app.devin.ai), abra **Configuración**, **Entorno** y **Outposts**, y seleccione **Crear outpost**. Introduzca un nombre y seleccione la plataforma de su perfil de ejecutor: Linux o macOS.
2. Copie el token del outpost. Devin lo muestra una sola vez.
3. Cree un usuario de servicio con el permiso **Escritura en Outposts** y un token de API para ese usuario. SandRun usa este token para recibir las sesiones.

En SandRun, cree una integración con el proveedor Devin, el **Token de API**, el **Token del outpost** y el **Nombre del outpost de Devin**.

Para iniciar una sesión, abra **Configuración** y luego **Entorno virtual** en una nueva sesión y seleccione el outpost. En Slack, use `!outpost <name>`. El outpost debe ser compartido.

**Repositorios.** Devin usa el directorio `repos` del directorio personal y clona los repositorios que faltan. Para acelerar el inicio, clone los repositorios grandes en `/root/repos` en una imagen de Linux o en `/var/root/repos` en una imagen de macOS. Para los repositorios privados, la imagen debe proporcionar la credencial de Git.

**Límites.**

- La plataforma del outpost debe coincidir con el sistema invitado del perfil.
- SandRun se conecta a `api.devin.ai`. No admite implementaciones dedicadas de Devin con otra dirección.
- Las funciones del navegador requieren que la imagen incluya Chrome o Chromium, y las grabaciones de pantalla requieren `ffmpeg`.

## Modificar o eliminar una integración

Para reemplazar una credencial, abra **Integraciones** y seleccione **Editar**. Si deja un campo vacío, se conserva el valor guardado. Al sustituir una credencial, SandRun vuelve a conectarse al proveedor con el nuevo valor. Los ejecutores que ya se hayan iniciado conservan la credencial anterior hasta que se detengan.

Solo puede eliminar una integración si ningún perfil de ejecutor la utiliza. Elimine primero el perfil. Si SandRun aún mantiene una sesión del proveedor, la eliminación falla. Vuelva a intentarlo cuando terminen las sesiones. Después de eliminar la integración, revoque las credenciales en el servicio del proveedor.

## Seguridad

El agente y todo el código que ejecuta se encuentran en el entorno aislado. Pueden leer la credencial que SandRun proporciona al ejecutor:

| Proveedor   | Credencial en el entorno aislado          | Credencial que permanece en SandRun |
| ----------- | ----------------------------------------- | ----------------------------------- |
| Claude Code | Una credencial exclusiva para esta sesión | Clave de entorno                    |
| Cursor      | La clave de API de la cuenta de servicio  | —                                   |
| Devin       | El token del outpost                      | Token de API                        |

**Advertencia:** En Cursor y Devin, el código de una sesión puede leer una credencial que permite conectar procesos de trabajo a su grupo u outpost. Use una cuenta de servicio y un outpost exclusivos para SandRun, con el menor número de permisos posible.

Una sesión también tiene acceso a Internet y a todo el contenido de la imagen.

## Próximos pasos

- [Imágenes de ejecutor](/es/guide/sandrun/images)
- [Perfiles de ejecutor](/es/guide/sandrun/profiles)
- [Seguridad y datos](/es/guide/sandrun/security)
