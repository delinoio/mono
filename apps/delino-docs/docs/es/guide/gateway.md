# Delino Gateway

Delino Gateway es una puerta de enlace de IA autoalojada. Sus aplicaciones envían solicitudes a modelos a través de un único endpoint, con una clave y un nombre de modelo que usted define. La puerta de enlace selecciona el proveedor, añade la credencial del proveedor, aplica los límites que usted establece y registra el coste.

**Delino Gateway es una versión preliminar en desarrollo.** Las interfaces pueden cambiar entre versiones. Empiece con un proveedor simulado y establezca límites antes de usar un proveedor de pago.

## A quién va dirigido

- **Los desarrolladores de aplicaciones** llaman a un único endpoint con el SDK de OpenAI, Anthropic o Gemini. No tienen que gestionar las credenciales de los proveedores.
- **Los equipos de plataforma** cambian el modelo, el proveedor o la credencial asociados a un nombre sin modificar las aplicaciones.
- **Los propietarios de presupuestos** establecen límites para un espacio de trabajo, un cliente, una clave o una ejecución de agente y consultan el coste de cada solicitud.
- **Las personas con suscripciones** usan varias de sus propias suscripciones de IA con un solo nombre de modelo y ven cuánto queda en cada una.

## Cómo funciona

Un único ejecutable, `delino-gateway`, contiene el servidor, la consola web y la herramienta de línea de comandos. Almacena su estado en PostgreSQL.

1. Una aplicación envía una solicitud con una clave virtual y el nombre de un alias.
2. La puerta de enlace comprueba la clave, las políticas y los presupuestos.
3. Selecciona una ruta del alias y envía la solicitud al proveedor en su formato original.
4. Si el proveedor falla antes de que comience la respuesta, la puerta de enlace puede probar la siguiente ruta.
5. La puerta de enlace devuelve la respuesta y registra los intentos, los tokens y el coste. No almacena el prompt ni la respuesta, a menos que usted active la caché de resultados.

La puerta de enlace reenvía las solicitudes en el formato nativo del proveedor. No convierte una solicitud de OpenAI en una de Anthropic o Gemini.

## Conceptos

| Concepto               | Significado                                                                                                                                       |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Instalación**        | Una base de datos con su clave de instalación. La utilizan uno o varios procesos de la puerta de enlace.                                          |
| **Organización**       | El nivel superior de acceso. Contiene equipos.                                                                                                    |
| **Equipo**             | Un grupo de personas con roles. Contiene espacios de trabajo.                                                                                     |
| **Espacio de trabajo** | La unidad de configuración. Los proveedores, los alias, las claves, las políticas y los datos de uso pertenecen cada uno a un espacio de trabajo. |
| **Proveedor**          | Un endpoint de API externo y las rutas de API que usted permite. Un proveedor simulado no requiere cuenta ni tiene coste.                         |
| **Clave de proveedor** | La credencial de una cuenta del proveedor. Permanece en la puerta de enlace.                                                                      |
| **Alias**              | El nombre del modelo que envían las aplicaciones. Tiene una o varias rutas.                                                                       |
| **Ruta**               | Un proveedor, una clave de proveedor y un modelo del proveedor, con su precio y sus características.                                              |
| **Grupo**              | Varias cuentas de proveedor de una misma persona. Una ruta puede usar un grupo en lugar de una única clave de proveedor.                          |
| **Clave virtual**      | El token que usa una aplicación para la inferencia. Funciona en un único espacio de trabajo.                                                      |
| **Política**           | Reglas de acceso, límites y reglas de contenido para un espacio de trabajo, una clave virtual o un cliente.                                       |
| **Ejecución**          | Una ejecución concreta de un agente. Las solicitudes con su ID comparten sus límites, y usted puede detenerla.                                    |

Un token de inferencia y un token de administración son distintos. Una clave virtual no puede cambiar la configuración. Una sesión personal o una cuenta de servicio no puede enviar solicitudes de inferencia.

## Plataformas compatibles

- Las versiones publicadas incluyen ejecutables de Linux para `amd64` y `arm64`, y una imagen de contenedor para ambas arquitecturas.
- Para otros sistemas, [compile la puerta de enlace a partir del código fuente](/es/guide/gateway/installation#build).
- La puerta de enlace necesita una base de datos PostgreSQL.

## Limitaciones actuales

- La instalación almacena su estado en una única fila cifrada de la base de datos. Las operaciones de escritura se ejecutan de una en una, y cada una tarda más a medida que crecen los datos conservados. Haga pruebas con su propia carga y sus plazos de conservación de datos antes de usar la puerta de enlace en producción.
- `GET /v1/models` devuelve la lista de un solo proveedor, no la de sus alias.
- Los proveedores simulados no admiten conexiones Realtime.
- En la versión 0.7.1 y anteriores, tras tres fallos consecutivos la puerta de enlace solo vuelve a usar un modelo cuando una comprobación de estado se completa correctamente, y estas comprobaciones están desactivadas de forma predeterminada. Consulte [Estado y recuperación](/es/guide/gateway/routing#health).
- No se garantiza la compatibilidad con versiones anteriores.

## Encuentre la página para su tarea

Configurar la puerta de enlace:

- [Instalar la puerta de enlace](/es/guide/gateway/installation) o usar [Docker Compose](/es/guide/gateway/docker-compose)
- [Inicio rápido](/es/guide/gateway/quickstart): desde una base de datos vacía hasta la primera solicitud, sin una cuenta de proveedor
- [Proveedores y claves](/es/guide/gateway/providers): conectar un proveedor real
- [Alias y enrutamiento](/es/guide/gateway/routing): precios, rutas de respaldo, estado y reglas de enrutamiento
- [Grupos de sus propias cuentas](/es/guide/gateway/account-pools): varias suscripciones con un solo alias

Conceder acceso y establecer límites:

- [Claves virtuales](/es/guide/gateway/virtual-keys)
- [Políticas y presupuestos](/es/guide/gateway/policies)
- [Usuarios y acceso](/es/guide/gateway/access)
- [Ejecuciones de agentes](/es/guide/gateway/agent-runs)

Usar y supervisar la puerta de enlace:

- [Conectar una aplicación](/es/guide/gateway/applications) o un agente de programación como Claude Code, Codex u OpenCode
- [API de inferencia](/es/guide/gateway/inference-api)
- [Uso y costes](/es/guide/gateway/usage)
- [Solicitudes y supervisión](/es/guide/gateway/monitoring)

Administrar la puerta de enlace:

- [Operar con un agente de IA](/es/guide/gateway/ai-agents): servidor MCP, permisos y aprobaciones
- [Configuración del espacio de trabajo](/es/guide/gateway/configuration): YAML, reversión, caché y tráfico en sombra
- [Despliegue](/es/guide/gateway/deployment)
- [Copias de seguridad y actualización](/es/guide/gateway/backup-upgrade)
- [Seguridad y datos](/es/guide/gateway/security)
- [Solución de problemas](/es/guide/gateway/troubleshooting)

Consultar información específica:

- [Referencia de comandos](/es/guide/gateway/cli)
- [Referencia de ajustes](/es/guide/gateway/settings)

## Gateway Cloud

[Gateway Cloud](/es/guide/gateway/cloud) es una versión preliminar alojada. Delino puede gestionar la puerta de enlace por usted o usted puede administrar la política de su propia instalación desde la nube.

## Licencia

Delino Gateway utiliza la licencia Apache 2.0. El [código fuente](https://github.com/delinoio/mono/tree/main/oss-servers/gateway) es público.
