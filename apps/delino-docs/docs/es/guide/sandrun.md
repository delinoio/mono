# SandRun

SandRun ejecuta trabajos de GitHub Actions y sesiones de desarrollo en los dispositivos de una organización de OwnSand. Cada trabajo o sesión recibe un nuevo sandbox y SandRun lo elimina cuando termina el trabajo.

SandRun está pensado para equipos que ya tienen varias máquinas y quieren usarlas todas para cualquier tipo de trabajo. Los trabajos de CI y las compilaciones esperan en una misma cola, así que ningún dispositivo queda inactivo a la espera de un tipo de trabajo mientras otro sigue en la cola.

## Tipos de trabajo

| Trabajo                    | Cómo se inicia                                                                                 |
| -------------------------- | ---------------------------------------------------------------------------------------------- |
| Trabajos de GitHub Actions | Un trabajo de un flujo de trabajo usa la etiqueta de un perfil de ejecutor.                    |
| Sesiones de desarrollo     | Un miembro o un agente de programación crea un sandbox para compilar y probar en otro sistema. |

Las sesiones de desarrollo de SandRun siguen siendo compatibles. Para nuevos flujos de trabajo de desarrollo, utilice directamente [sandboxes de OwnSand](/es/guide/ownsand/sandboxes), [sesiones de SandCrew](/es/guide/sandcrew) o [flujos de trabajo de SandFlow](/es/guide/sandflow).

## Conceptos

- Una **organización** reúne los miembros, la configuración y la cola. SandRun utiliza los dispositivos de OwnSand de la misma organización, por lo que no necesita compartir con él una clave de API de OwnSand.
- Un **perfil de ejecutor** describe un tipo de ejecutor: el tipo de trabajo, el sistema operativo invitado, la imagen, los recursos, los límites de tiempo y la prioridad.
- Una **solicitud** es una unidad de trabajo: un trabajo o una sesión de desarrollo. Espera en la cola hasta que un dispositivo tenga capacidad disponible.
- Un **ejecutor** es un sandbox de OwnSand que SandRun crea a partir de un perfil de ejecutor. Atiende como máximo una solicitud y nunca se reutiliza.

Todos los tipos de trabajo siguen estos pasos:

1. Un evento crea una solicitud para un perfil de ejecutor y la solicitud entra en la cola.
2. SandRun solicita un sandbox a OwnSand. OwnSand selecciona un dispositivo que tenga suficientes recursos disponibles.
3. SandRun prepara el sandbox e inicia el trabajo.
4. El trabajo termina y SandRun elimina el sandbox junto con todos sus archivos.

## Plataformas compatibles

| Elemento                             | Compatibilidad                                                                                                      |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------------------- |
| Sistemas invitados de los ejecutores | Linux y macOS                                                                                                       |
| Dispositivos                         | Todos los [dispositivos de OwnSand](/es/guide/ownsand). Los ejecutores de macOS necesitan un Mac con chip de Apple. |
| CLI de Delino                        | Linux, macOS y Windows, en `amd64` y `arm64`                                                                        |
| Arquitectura de un ejecutor          | La misma que la de su dispositivo                                                                                   |

## Limitaciones actuales

- Los ejecutores todavía no pueden usar Windows. Los invitados Windows de OwnSand no tienen la red saliente que SandRun necesita, por lo que los perfiles de ejecutor solo ofrecen Linux y macOS.
- Los trabajos de GitHub Actions necesitan una organización de GitHub en github.com. SandRun no admite repositorios de cuentas personales ni GitHub Enterprise Server.
- La CLI funciona con una clave de API personal y este tipo de clave solo sirve para las sesiones de desarrollo. Use la consola para todas las demás tareas. Consulte la [referencia de la CLI](/es/guide/sandrun/cli).
- Las sesiones de desarrollo no tienen terminal interactivo ni entrada estándar. Tampoco es posible redirigir puertos.
- SandRun no detiene los trabajos en ejecución para dar paso a otros con mayor prioridad.
- SandRun no envía notificaciones ni ofrece un webhook público.

## Costes

SandRun cobra 5 créditos por cada trabajo de CI que se inicia en un ejecutor de SandRun. [Vincule una cuenta de facturación](/es/guide/accounts-billing#set-up-billing) antes de ejecutar trabajos. OwnSand aplica sus [tarifas de uso](/es/guide/accounts-billing/prices) habituales a los sandboxes que crea SandRun. SandRun accede a los sandboxes a través del servicio de retransmisión de Delino, por lo que la salida de los comandos y las transferencias de archivos de las sesiones de desarrollo se contabilizan como datos retransmitidos.

## Buscar una página

| Tarea                                                              | Página                                                         |
| ------------------------------------------------------------------ | -------------------------------------------------------------- |
| Configurar SandRun y ejecutar un primer comando                    | [Inicio rápido](/es/guide/sandrun/quickstart)                  |
| Compruebe el grupo de dispositivos                                 | [Usar dispositivos de OwnSand](/es/guide/sandrun/ownsand-link) |
| Crear una imagen con las herramientas que necesita para su trabajo | [Imágenes de ejecutores](/es/guide/sandrun/images)             |
| Configurar recursos, límites de tiempo y prioridades               | [Perfiles de ejecutor](/es/guide/sandrun/profiles)             |
| Ejecutar trabajos de CI                                            | [GitHub Actions](/es/guide/sandrun/github-actions)             |
| Compilar y probar en otro sistema desde su equipo                  | [Sesiones de desarrollo](/es/guide/sandrun/dev-sessions)       |
| Permitir que un agente de programación use sesiones de desarrollo  | [Servidor MCP](/es/guide/sandrun/mcp)                          |
| Entender por qué un trabajo sigue en espera o ha terminado         | [Cola y ejecutores](/es/guide/sandrun/queue)                   |
| Gestionar miembros, claves y configuración                         | [Organización](/es/guide/sandrun/organization)                 |
| Consultar comandos y opciones                                      | [Referencia de la CLI](/es/guide/sandrun/cli)                  |
| Usar sesiones de desarrollo desde un programa en Go                | [SDK de Go](/es/guide/sandrun/go-sdk)                          |
| Revisar qué datos almacena SandRun y quién puede leerlos           | [Seguridad y datos](/es/guide/sandrun/security)                |
| Resolver un problema                                               | [Solución de problemas](/es/guide/sandrun/troubleshooting)     |
