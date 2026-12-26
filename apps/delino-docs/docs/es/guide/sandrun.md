# SandRun

SandRun ejecuta trabajos de GitHub Actions, sesiones de agentes de programación y sesiones de desarrollo en los dispositivos de una organización de OwnSand. Cada trabajo o sesión recibe un sandbox nuevo y SandRun lo elimina cuando termina el trabajo.

SandRun está pensado para equipos que ya disponen de varias máquinas y quieren usarlas todas para cualquier tipo de trabajo. Los trabajos de CI, los agentes y las compilaciones esperan en una misma cola, de modo que ningún dispositivo queda inactivo por estar reservado para un tipo de trabajo mientras otro tipo de trabajo está en espera.

## Tipos de trabajo

| Trabajo                    | Cómo se inicia                                                                                        |
| -------------------------- | ----------------------------------------------------------------------------------------------------- |
| Trabajos de GitHub Actions | Un trabajo de un flujo de trabajo usa la etiqueta de un perfil de ejecutor.                           |
| Sesiones de agentes        | Cursor o Devin solicita un ejecutor para una sesión.                                                  |
| Sesiones de desarrollo     | Un miembro o un agente de programación crea un sandbox para compilar y hacer pruebas en otro sistema. |

## Conceptos

- Una **organización** agrupa a los miembros, la configuración y la cola. Está vinculada a una organización de OwnSand, que es la propietaria de los dispositivos.
- Una **integración** permite que SandRun reciba trabajo. Puede ser una instalación de GitHub o una cuenta de un proveedor de agentes de programación. Las sesiones de desarrollo no requieren ninguna integración.
- Un **perfil de ejecutor** describe un tipo de ejecutor: el tipo de trabajo, el sistema operativo invitado, la imagen, los recursos, los límites de tiempo y la prioridad.
- Una **solicitud** es una unidad de trabajo: un trabajo, una sesión de agente o una sesión de desarrollo. Espera en la cola hasta que un dispositivo tenga capacidad disponible.
- Un **ejecutor** es un sandbox de OwnSand que SandRun crea a partir de un perfil de ejecutor. Atiende como máximo una solicitud y nunca se reutiliza.

Todos los tipos de trabajo siguen estos pasos:

1. Un evento crea una solicitud para un perfil de ejecutor y la solicitud entra en la cola.
2. SandRun solicita un sandbox a OwnSand. OwnSand selecciona un dispositivo que tenga suficientes recursos libres.
3. SandRun prepara el sandbox e inicia el trabajo.
4. El trabajo termina y SandRun elimina el sandbox con todos sus archivos.

## Plataformas compatibles

| Elemento                             | Compatibilidad                                                                                                      |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------------------- |
| Sistemas invitados de los ejecutores | Linux y macOS                                                                                                       |
| Dispositivos                         | Todos los [dispositivos de OwnSand](/es/guide/ownsand). Los ejecutores de macOS requieren un Mac con chip de Apple. |
| CLI de SandRun                       | Linux, macOS y Windows en `amd64` y `arm64`                                                                         |
| Arquitectura del ejecutor            | La misma que la de su dispositivo                                                                                   |

## Limitaciones actuales

- Los ejecutores no pueden usar Windows. La consola muestra Windows como sistema invitado, pero no puedes guardar un perfil con ese sistema.
- Los trabajos de GitHub Actions requieren una organización de GitHub en github.com. SandRun no admite repositorios de cuentas personales ni GitHub Enterprise Server.
- Las sesiones de agentes requieren un plan del proveedor que incluya ejecutores autohospedados. Las sesiones de OpenAI Codex no están disponibles. La consola muestra OpenAI Codex como proveedor, pero no puedes guardar un perfil de ejecutor para él.
- La CLI funciona con una clave de API personal, que solo sirve para las sesiones de desarrollo. Usa la consola para las demás tareas. Consulta la [referencia de la CLI](/es/guide/sandrun/cli).
- Las sesiones de desarrollo no tienen terminal interactiva ni entrada estándar. No puedes pausarlas ni reenviar puertos.
- SandRun no detiene los trabajos en curso para hacer sitio a otros de mayor prioridad.
- SandRun no envía notificaciones ni ofrece un webhook público.

## Costes

SandRun no cobra por su uso en esta versión. OwnSand aplica sus [tarifas de uso](/es/guide/accounts-billing/prices) habituales a los sandboxes que crea SandRun. SandRun accede a los sandboxes a través del servicio de retransmisión de Delino, por lo que la salida de los comandos y las transferencias de archivos de las sesiones de desarrollo se contabilizan como datos retransmitidos.

## Buscar una página

| Tarea                                                             | Página                                                     |
| ----------------------------------------------------------------- | ---------------------------------------------------------- |
| Configurar SandRun y ejecutar un primer comando                   | [Inicio rápido](/es/guide/sandrun/quickstart)              |
| Vincular o cambiar la organización de OwnSand                     | [Vínculo con OwnSand](/es/guide/sandrun/ownsand-link)      |
| Crear una imagen con las herramientas que necesitas para trabajar | [Imágenes de ejecutores](/es/guide/sandrun/images)         |
| Configurar recursos, límites de tiempo y prioridades              | [Perfiles de ejecutor](/es/guide/sandrun/profiles)         |
| Ejecutar trabajos de CI                                           | [GitHub Actions](/es/guide/sandrun/github-actions)         |
| Ejecutar Cursor o Devin                                           | [Sesiones de agentes](/es/guide/sandrun/agent-sessions)    |
| Compilar y hacer pruebas en otro sistema desde tu equipo          | [Sesiones de desarrollo](/es/guide/sandrun/dev-sessions)   |
| Permitir que un agente de programación use sesiones de desarrollo | [Servidor MCP](/es/guide/sandrun/mcp)                      |
| Entender por qué un trabajo está en espera o ha terminado         | [Cola y ejecutores](/es/guide/sandrun/queue)               |
| Gestionar miembros, claves y configuración                        | [Organización](/es/guide/sandrun/organization)             |
| Consultar comandos y opciones                                     | [Referencia de la CLI](/es/guide/sandrun/cli)              |
| Usar sesiones de desarrollo desde un programa en Go               | [SDK de Go](/es/guide/sandrun/go-sdk)                      |
| Revisar qué datos almacena SandRun y quién puede leerlos          | [Seguridad y datos](/es/guide/sandrun/security)            |
| Resolver un problema                                              | [Solución de problemas](/es/guide/sandrun/troubleshooting) |
