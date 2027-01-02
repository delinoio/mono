# Seguridad y datos

Esta página describe qué almacena la puerta de enlace, qué datos salen de ella y cómo sustituir cada credencial.

## Datos que almacena la puerta de enlace

El estado se almacena en la tabla de PostgreSQL `delino_gateway_state`. La tabla `delino_gateway_documents` contiene una copia del catálogo público de models.dev. La puerta de enlace cifra el contenido con AES-256-GCM y la clave de instalación antes de escribirlo en la base de datos. Un administrador de la base de datos que no disponga de `MASTER_KEY` no puede leerlo.

| Datos                                                                          | Forma de almacenamiento                               | Retención                               |
| ------------------------------------------------------------------------------ | ----------------------------------------------------- | --------------------------------------- |
| Configuración, organizaciones, direcciones de correo y roles                   | Cifrados con el estado                                | Hasta que usted los cambie              |
| Contraseñas                                                                    | Hash PBKDF2-SHA256 con 600.000 iteraciones            | Hasta que se restablezcan               |
| Claves de proveedor                                                            | Cifradas por segunda vez para cada espacio de trabajo | Hasta que usted las revoque             |
| Sus propias cuentas: el plan, el uso y su declaración de que la cuenta es suya | Cifrados con el estado                                | Hasta que usted elimine la cuenta       |
| Claves virtuales, sesiones, tokens de servicio y tokens de un solo uso         | Solo el hash SHA-256                                  | Claves: permanentes. Sesiones: 12 horas |
| Detalles de las solicitudes: ruta, estado, tiempos, tokens y coste             | Cifrados con el estado                                | 30 días                                 |
| Registros de uso con etiquetas e identificadores de clientes                   | Cifrados con el estado                                | 365 días                                |
| Registro de auditoría                                                          | Cifrado con el estado                                 | 365 días                                |
| Identificadores de archivos, lotes, vídeos y respuestas almacenadas            | Cifrados con el estado                                | Hasta que caduquen o se eliminen        |

Puede cambiar los plazos de retención en [Ajustes](/es/guide/gateway/settings).

## Datos que no almacena la puerta de enlace

- La puerta de enlace no almacena prompts, respuestas, archivos ni argumentos de herramientas. La única excepción es la [caché de resultados](/es/guide/gateway/configuration#cache), que está desactivada de forma predeterminada y almacena las respuestas cifradas.
- Los registros, las métricas y las trazas contienen identificadores de solicitudes, códigos y duraciones. No incluyen contenido, tokens ni mensajes de error de los proveedores.
- La puerta de enlace no envía datos de telemetría a Delino.

Las etiquetas, los identificadores de clientes y los identificadores de sesión proceden de sus aplicaciones. No incluya datos personales ni secretos en ellos. De cada identificador de sesión solo se almacena el hash.

## Datos que salen de la puerta de enlace

| Destino                                    | Datos                                                                                                                                                         |
| ------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Proveedor de modelos                       | El cuerpo de la solicitud, algunos [encabezados del protocolo](/es/guide/gateway/inference-api#request-headers) y la clave del proveedor.                     |
| Segundo proveedor de modelos               | Una copia de algunas solicitudes, solo si está activado el [tráfico en sombra](/es/guide/gateway/configuration#shadow).                                       |
| Almacenes de secretos                      | Solicitudes de los secretos registrados y claves virtuales rotadas.                                                                                           |
| models.dev                                 | Una vez al día, una solicitud del catálogo público de modelos sin datos sobre su instalación. [`MODELS_DEV_URL`](/es/guide/gateway/settings) puede detenerla. |
| API de uso de OpenCode Go y MiniMax M Plan | Solicitudes con su clave de proveedor para consultar el uso del plan, solo para sus [propias cuentas](/es/guide/gateway/account-pools#windows).               |
| Webhooks                                   | Datos de eventos: identificador del espacio de trabajo, ámbito, regla y cifras.                                                                               |
| Recopilador OTLP                           | Un span de traza con el identificador de la solicitud por cada solicitud.                                                                                     |
| Gateway Cloud, Hybrid                      | La política publicada, el estado y los totales por hora. Consulte [la lista](/es/guide/gateway/cloud#hybrid-data).                                            |

El proveedor procesa los datos de entrada según sus propias condiciones y políticas de retención. Revíselas antes de enviar datos de clientes. Una regla de acceso para [regiones y retención](/es/guide/gateway/policies#access) solo compara los valores que usted haya introducido.

En la [inferencia alojada](/es/guide/gateway/cloud#hosted), las solicitudes pasan por los servidores de Delino. Se aplican las mismas reglas de almacenamiento y Delino custodia la clave de instalación.

## Protección de la puerta de enlace

- Las claves virtuales y los tokens de administración son independientes. Una aplicación con una clave virtual no puede leer ni modificar la configuración.
- Si se desconoce un precio o una función, un modelo está desactualizado o falta un permiso, la puerta de enlace rechaza la solicitud en lugar de realizar la llamada.
- La puerta de enlace solo envía la clave del proveedor a la URL base registrada y no sigue redirecciones.
- Una de sus [propias cuentas](/es/guide/gateway/account-pools#rules) solo responde a las claves virtuales de su propietario. Un administrador no puede usarla.
- Un agente de IA que usa el [servidor MCP](/es/guide/gateway/ai-agents) nunca recibe una clave de proveedor.
- La consola guarda la sesión en una cookie que los scripts no pueden leer (`HttpOnly`, `SameSite=Strict` y `Secure` cuando se usa HTTPS). No utiliza servidores externos.
- Bloquear o permitir una llamada a una herramienta solo supone una decisión sobre la solicitud al modelo. El programa que ejecuta la herramienta debe volver a comprobar el permiso.

Le corresponde configurar TLS, restringir el acceso a `/metrics` y gestionar el acceso a la base de datos y el gestor de secretos. Consulte [Despliegue](/es/guide/gateway/deployment).

## Sustituir una credencial {#rotate}

| Credencial                                        | Prefijo          | Cómo sustituirla                                                                                                               |
| ------------------------------------------------- | ---------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| Clave virtual                                     | `dgv_`           | [Rote la clave](/es/guide/gateway/virtual-keys#rotate) con un periodo de solapamiento si es necesario.                         |
| Clave efímera                                     | `dge_`           | Revóquela y emita una nueva.                                                                                                   |
| Clave de proveedor                                | El del proveedor | [Guarde un nuevo secreto](/es/guide/gateway/providers#rotate) con el mismo nombre.                                             |
| Clave de proveedor de su propia cuenta            | El del proveedor | `delino-gateway account reconnect`. Consulte [Grupos de sus propias cuentas](/es/guide/gateway/account-pools#manage).          |
| Token de cuenta de servicio                       | `dgsa_`          | Cree una nueva cuenta de servicio y revoque la anterior.                                                                       |
| Sesión personal                                   | `dgs_`           | Revóquela en **Mis sesiones** y vuelva a iniciar sesión.                                                                       |
| Contraseña                                        | Ninguno          | El propietario de la instalación [crea un token de recuperación](/es/guide/gateway/access).                                    |
| Token y clave de firma de Hybrid                  | `dgh_`           | `delino-gateway cloud rotate`. Consulte [Gateway Cloud](/es/guide/gateway/cloud#hybrid).                                       |
| Secreto de webhook, token del almacén de secretos | Ninguno          | Cambie el ajuste en cada proceso y reinicie la puerta de enlace.                                                               |
| Contraseña de la base de datos                    | Ninguno          | Cámbiela en PostgreSQL y en `DATABASE_URL` y reinicie la puerta de enlace.                                                     |
| Clave de instalación `MASTER_KEY`                 | Ninguno          | No se puede sustituir. Cree una nueva instalación y [traslade los espacios de trabajo](/es/guide/gateway/backup-upgrade#move). |

## Si se expone una credencial

1. Revóquela de inmediato. Si es una clave de proveedor, revóquela primero en el proveedor.
2. Abra **Estado** y, a continuación, **Registro de auditoría**. Busque operaciones que no reconozca. Si es una clave virtual, revise sus solicitudes y su coste.
3. Si una ejecución de agente utilizó la credencial, [detenga la ejecución](/es/guide/gateway/agent-runs#stop) y su proceso.
4. Emita una nueva credencial solo con los permisos y límites que necesite.

Si `MASTER_KEY` y una copia de la base de datos quedan expuestas al mismo tiempo, alguien podría leer todas las claves de proveedor y todo el estado. Revoque todas las claves de proveedor y cree una nueva instalación.

## Informar de un problema de seguridad

No informe de un problema de seguridad en público. [Envíe un informe privado en GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Próximos pasos

- [Usuarios y acceso](/es/guide/gateway/access) describe los roles y las cuentas de servicio.
- [Despliegue](/es/guide/gateway/deployment) incluye una lista de comprobación para producción.
