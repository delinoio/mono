# Sesiones de agentes

SandRun ejecuta sesiones en la nube de agentes de programación en tus dispositivos. El servicio de agentes del proveedor sigue controlando la sesión y llamando al modelo. Los comandos, los cambios en los archivos y el repositorio se encuentran en un entorno aislado en tu dispositivo.

SandRun admite Cursor y Devin en sistemas invitados Linux y macOS. OpenAI Codex no está disponible: aparece en la consola, pero no puedes guardar un perfil de ejecutor para él.

SandRun ya no ejecuta sesiones de Claude Code. Si tienes una integración de Claude Code, elimina primero sus perfiles de ejecutor y luego la integración, y revoca la clave de entorno en Claude.

Si quieres que un agente de tu propio equipo use otro sistema, no necesitas esta página. Usa el [servidor MCP](/es/guide/sandrun/mcp).

## Requisitos de cada proveedor

| Elemento                  | Cursor                                                                      | Devin                                                                    |
| ------------------------- | --------------------------------------------------------------------------- | ------------------------------------------------------------------------ |
| Función del proveedor     | [Grupos autoalojados](https://cursor.com/docs/cloud-agent/self-hosted/pool) | [Outposts](https://docs.devin.ai/cloud/outposts/overview)                |
| Plan del proveedor        | Enterprise                                                                  | Pro, Max o Teams                                                         |
| Rol en el proveedor       | Administrador del equipo                                                    | Administrador de la cuenta o un rol con permiso de escritura en Outposts |
| Credenciales para SandRun | Clave de API de una cuenta de servicio                                      | Token de API y token del outpost                                         |
| Configuración en SandRun  | Nombre del grupo                                                            | Nombre del outpost                                                       |
| Programa en el ejecutor   | `agent`                                                                     | `devin`                                                                  |

Los planes y precios de los proveedores pueden cambiar. Consulta la documentación del proveedor.

## Cómo se ejecuta una sesión

1. Un usuario inicia una sesión en la plataforma del proveedor y selecciona tu entorno, grupo u outpost.
2. El proveedor avisa a SandRun de que hay una sesión en espera. SandRun crea una solicitud para el perfil de ejecutor de la integración.
3. SandRun crea un entorno aislado, instala el programa del agente si no está instalado y lo inicia exclusivamente para esta sesión.
4. El agente trabaja hasta que la sesión termina o permanece inactiva. Entonces, el programa se cierra, la solicitud pasa al estado **Finalizada** con el resultado **Completada** y SandRun elimina el entorno aislado.

**Advertencia:** Al finalizar la sesión, se pierde todo el contenido del entorno aislado. Indica al agente que envíe sus cambios al repositorio remoto antes de que termine la sesión. Si un usuario reanuda una sesión anterior, se le asigna un nuevo entorno aislado.

## Configurar una integración

Los pasos son los mismos para todos los proveedores. Primero, configura la plataforma del proveedor como se explica en las secciones siguientes.

1. En la [consola de SandRun](https://sandrun.delino.io), abre **Integraciones** y selecciona **Crear integración de agente**.
2. Selecciona el **Proveedor**, introduce un **Nombre** y especifica las credenciales y los ajustes. Selecciona **Crear integración**.
3. Abre **Perfiles de ejecutor** y selecciona **Crear perfil de ejecutor**. En **Tipo de carga de trabajo**, selecciona **Sesión de agente** y, en **Integración de agente**, selecciona la integración. Usa una imagen con las [herramientas para este proveedor](/es/guide/sandrun/images).
4. Inicia una sesión en la plataforma del proveedor. En la página **Solicitudes** aparece una solicitud de tipo **Sesión de agente**.

SandRun solo acepta sesiones mientras la integración tenga un perfil de ejecutor y el enlace de OwnSand esté **Activo**. Si una integración tiene más de un perfil, todas las sesiones se asignan al perfil más antiguo. Para usar distintos tamaños o sistemas, crea un entorno, grupo u outpost para cada uno, con una integración para cada uno de ellos.

## Cursor

La documentación de Cursor también usa el nombre Grok Build para este producto.

Configura Cursor:

1. Un administrador del equipo debe abrir la configuración de las máquinas autoalojadas en el panel de Cloud Agents y activar **Habilitar máquinas autoalojadas**.
2. Crea una [cuenta de servicio](https://cursor.com/docs/account/enterprise/service-accounts) y una clave de API para ella. La clave debe tener permiso para ejecutar agentes en la nube. Las claves de usuario y las claves personales no funcionan.
3. Elige un nombre para el grupo, por ejemplo, `sandrun-linux`. Usa un grupo sin repositorio, que Cursor denomina grupo de cualquier repositorio (any-repo). Si el grupo aún no existe, el primer proceso de trabajo lo crea. Para registrarlo de antemano, usa la API de Cloud Agents.

En SandRun, crea una integración con Cursor como proveedor, la **Clave de API de la cuenta de servicio** y el **Nombre del grupo autoalojado de Cursor**.

Para iniciar una sesión, selecciona el grupo en la aplicación web de Cloud Agents. En Slack, añade `pool=<pool-name>` al mensaje para el agente. Si un administrador ha restringido el acceso al grupo a una lista de usuarios, añade la cuenta de servicio de SandRun a esa lista.

**Repositorios.** El agente se inicia en el directorio personal, sin ningún repositorio. SandRun no activa la clonación automática de Cursor. El propio agente debe clonar el repositorio, por lo que la imagen debe proporcionar una credencial de Git para los repositorios privados. Puedes incluir una regla de Cursor con las instrucciones de clonación en `~/.cursor/rules` en la imagen.

**Límites.**

- Cuando termina una sesión, el proceso de trabajo espera 10 minutos a que llegue el siguiente mensaje y luego finaliza.
- Una cuenta de servicio de Cursor puede supervisar un máximo de 4 grupos. Usa otra cuenta de servicio si necesitas más integraciones.
- Cuando SandRun finaliza una solicitud en espera, por ejemplo, al alcanzarse el tiempo máximo de espera en la cola, el usuario ve un mensaje de error en la sesión de Cursor.

## Devin

Configura Devin:

1. En la [aplicación de Devin](https://app.devin.ai), abre **Configuración**, **Entorno** y **Outposts**, y selecciona **Crear outpost**. Introduce un nombre y selecciona la plataforma de tu perfil de ejecutor: Linux o macOS.
2. Copia el token del outpost. Devin solo lo muestra una vez.
3. Crea un usuario de servicio con el permiso **Escritura en Outposts** y un token de API para ese usuario. SandRun usa este token para recibir las sesiones.

En SandRun, crea una integración con Devin como proveedor, el **Token de API**, el **Token del outpost** y el **Nombre del outpost de Devin**.

Para iniciar una sesión, abre **Configuración** y luego **Entorno virtual** en una sesión nueva y selecciona el outpost. En Slack, usa `!outpost <name>`. El outpost debe ser compartido.

**Repositorios.** Devin usa el directorio `repos` dentro del directorio personal y clona los repositorios que faltan. Para acelerar el inicio, clona los repositorios grandes en `/root/repos` en una imagen de Linux o en `/var/root/repos` en una imagen de macOS. Para los repositorios privados, la imagen debe proporcionar la credencial de Git.

**Límites.**

- La plataforma del outpost debe coincidir con el sistema invitado del perfil.
- SandRun se conecta a `api.devin.ai`. No admite implementaciones dedicadas de Devin con otra dirección.
- Las funciones del navegador requieren que la imagen incluya Chrome o Chromium, y las grabaciones de pantalla requieren `ffmpeg`.

## Modificar o eliminar una integración

Para sustituir una credencial, abre **Integraciones** y selecciona **Editar**. Si dejas un campo vacío, se conserva el valor guardado. Tras la sustitución, SandRun vuelve a conectarse al proveedor con el nuevo valor. Los ejecutores que ya se hayan iniciado conservan la credencial anterior hasta que finalicen.

Solo puedes eliminar una integración cuando ningún perfil de ejecutor la usa. Elimina primero el perfil. Si SandRun aún mantiene una sesión del proveedor, la eliminación falla. Vuelve a intentarlo cuando terminen las sesiones. Tras la eliminación, revoca las credenciales en la plataforma del proveedor.

## Seguridad

El agente y todo el código que ejecuta se encuentran en el entorno aislado. Pueden leer la credencial que SandRun proporciona al ejecutor:

| Proveedor | Credencial en el entorno aislado         | Credencial que permanece en SandRun |
| --------- | ---------------------------------------- | ----------------------------------- |
| Cursor    | La clave de API de la cuenta de servicio | —                                   |
| Devin     | El token del outpost                     | Token de API                        |

**Advertencia:** Tanto en Cursor como en Devin, el código de una sesión puede leer una credencial que permite conectar procesos de trabajo a tu grupo u outpost. Usa una cuenta de servicio y un outpost exclusivos para SandRun, con los permisos mínimos posibles.

Una sesión también tiene acceso a Internet y a todo el contenido de la imagen.

## Siguientes pasos

- [Imágenes de ejecutor](/es/guide/sandrun/images)
- [Perfiles de ejecutor](/es/guide/sandrun/profiles)
- [Seguridad y datos](/es/guide/sandrun/security)
