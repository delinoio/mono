# SandRun

SandRun ejecuta trabajos de GitHub Actions, sesiones de agentes de programación y sesiones de desarrollo en los dispositivos de una organización de OwnSand. Cada trabajo o sesión recibe un nuevo entorno aislado y SandRun lo elimina cuando termina el trabajo.

SandRun está pensado para equipos que ya tienen varias máquinas y quieren usarlas todas para cualquier tipo de trabajo. Los trabajos de CI, los agentes y las compilaciones esperan en una misma cola, de modo que ningún dispositivo queda inactivo a la espera de un tipo de trabajo mientras otro tipo sigue en la cola.

## Tipos de trabajo

| Trabajo                    | Cómo se inicia                                                                                                   |
| -------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| Trabajos de GitHub Actions | Un trabajo de un flujo de trabajo usa la etiqueta de un perfil de ejecutor.                                      |
| Sesiones de agentes        | Claude Code, Cursor o Devin solicita un ejecutor para una sesión.                                                |
| Sesiones de desarrollo     | Un miembro o un agente de programación crea un entorno aislado para compilar y realizar pruebas en otro sistema. |

## Conceptos

- Una **organización** reúne a los miembros, la configuración y la cola. Se vincula a una organización de OwnSand, que es la propietaria de los dispositivos.
- Una **integración** permite que SandRun reciba trabajo. Puede ser una instalación de GitHub o una cuenta de un proveedor de agentes de programación. Las sesiones de desarrollo no necesitan ninguna integración.
- Un **perfil de ejecutor** describe un tipo de ejecutor: el tipo de trabajo, el sistema operativo invitado, la imagen, los recursos, los límites de tiempo y la prioridad.
- Una **solicitud** es una unidad de trabajo: un trabajo, una sesión de agente o una sesión de desarrollo. Espera en la cola hasta que un dispositivo tenga capacidad disponible.
- Un **ejecutor** es un entorno aislado de OwnSand que SandRun crea a partir de un perfil de ejecutor. Atiende como máximo una solicitud y nunca se reutiliza.

Todos los tipos de trabajo siguen estos pasos:

1. Un evento crea una solicitud para un perfil de ejecutor y la solicitud entra en la cola.
2. SandRun solicita un entorno aislado a OwnSand. OwnSand selecciona un dispositivo que tenga suficientes recursos disponibles.
3. SandRun prepara el entorno aislado e inicia el trabajo.
4. El trabajo termina y SandRun elimina el entorno aislado junto con todos sus archivos.

## Plataformas compatibles

| Elemento                             | Compatibilidad                                                                                                      |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------------------- |
| Sistemas invitados de los ejecutores | Linux y macOS                                                                                                       |
| Dispositivos                         | Todos los [dispositivos de OwnSand](/es/guide/ownsand). Los ejecutores de macOS necesitan un Mac con chip de Apple. |
| CLI de SandRun                       | Linux, macOS y Windows, en `amd64` y `arm64`                                                                        |
| Arquitectura de un ejecutor          | La misma que la de su dispositivo                                                                                   |

## Limitaciones actuales

- Los ejecutores no pueden usar Windows. La consola muestra Windows como sistema invitado, pero no puedes guardar un perfil con ese sistema.
- Los trabajos de GitHub Actions necesitan una organización de GitHub en github.com. SandRun no admite repositorios de cuentas personales ni GitHub Enterprise Server.
- Las sesiones de agentes requieren un plan del proveedor que incluya ejecutores autohospedados. Las sesiones de OpenAI Codex no están disponibles. La consola muestra OpenAI Codex como proveedor, pero no puedes guardar un perfil de ejecutor para él.
- La CLI funciona con una clave de API personal y este tipo de clave solo sirve para las sesiones de desarrollo. Usa la consola para todas las demás tareas. Consulta la [referencia de la CLI](/es/guide/sandrun/cli).
- Las sesiones de desarrollo no tienen terminal interactivo ni entrada estándar. No puedes pausarlas ni redirigir puertos.
- SandRun no detiene los trabajos en ejecución para dar paso a otros con mayor prioridad.
- SandRun no envía notificaciones ni ofrece un webhook público.

## Costes

SandRun no cobra por su uso en esta versión. OwnSand aplica sus [tarifas de uso](/es/guide/accounts-billing/prices) habituales a los entornos aislados que crea SandRun. SandRun accede a los entornos aislados a través del servicio de retransmisión de Delino, por lo que la salida de los comandos y las transferencias de archivos de las sesiones de desarrollo se contabilizan como datos retransmitidos.

## Buscar una página

| Tarea                                                               | Página                                                     |
| ------------------------------------------------------------------- | ---------------------------------------------------------- |
| Configurar SandRun y ejecutar un primer comando                     | [Inicio rápido](/es/guide/sandrun/quickstart)              |
| Conectar o cambiar la organización de OwnSand                       | [Vínculo con OwnSand](/es/guide/sandrun/ownsand-link)      |
| Crear una imagen con las herramientas que necesitas para tu trabajo | [Imágenes de ejecutores](/es/guide/sandrun/images)         |
| Configurar recursos, límites de tiempo y prioridades                | [Perfiles de ejecutor](/es/guide/sandrun/profiles)         |
| Ejecutar trabajos de CI                                             | [GitHub Actions](/es/guide/sandrun/github-actions)         |
| Ejecutar Claude Code, Cursor o Devin                                | [Sesiones de agentes](/es/guide/sandrun/agent-sessions)    |
| Compilar y realizar pruebas en otro sistema desde tu equipo         | [Sesiones de desarrollo](/es/guide/sandrun/dev-sessions)   |
| Permitir que un agente de programación use sesiones de desarrollo   | [Servidor MCP](/es/guide/sandrun/mcp)                      |
| Entender por qué un trabajo sigue en espera o ha terminado          | [Cola y ejecutores](/es/guide/sandrun/queue)               |
| Gestionar miembros, claves y configuración                          | [Organización](/es/guide/sandrun/organization)             |
| Consultar comandos y opciones                                       | [Referencia de la CLI](/es/guide/sandrun/cli)              |
| Usar sesiones de desarrollo desde un programa en Go                 | [SDK de Go](/es/guide/sandrun/go-sdk)                      |
| Revisar qué datos almacena SandRun y quién puede leerlos            | [Seguridad y datos](/es/guide/sandrun/security)            |
| Resolver un problema                                                | [Solución de problemas](/es/guide/sandrun/troubleshooting) |
