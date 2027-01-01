# BYOA

BYOA de Delino ("Bring Your Own Agent", o «Traiga su propio agente») permite que una aplicación de escritorio ejecute un agente de programación que el usuario ya tiene, con su cuenta y su plan. Es compatible con Codex, Claude Code, Grok Build, Antigravity CLI y OpenCode.

BYOA no es un agente. No realiza llamadas a modelos, no tiene herramientas ni un bucle de agente. Localiza el programa instalado del agente, lo inicia, convierte sus mensajes a un protocolo común y transmite sus solicitudes de permiso al usuario.

## A quién va dirigido

- **Desarrolladores de aplicaciones:** Añada un agente de programación a una aplicación de escritorio de Tauri sin necesidad de tener su propio agente, una cuenta de un proveedor de modelos ni una clave de API.
- **Personas que trabajan en una terminal:** Use un único comando, `byoa`, para ver los agentes de su equipo, iniciar sesión en ellos y ejecutarlos.
- **Desarrolladores de Go y TypeScript:** Controle los agentes desde su propio programa mediante el protocolo o los paquetes de Go.

## Componentes

| Componente              | Qué hace                                                                                                              | Dónde obtenerlo                                        |
| ----------------------- | --------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------ |
| `byoa`                  | El comando que localiza los agentes, inicia sesión en ellos y los ejecuta. `byoa serve` da servicio a una aplicación. | GitHub Releases                                        |
| `tauri-plugin-byoa`     | El plugin de Rust que inicia `byoa` para una aplicación de Tauri y define qué puede hacer el contenido web.           | Una dependencia de Git del repositorio `delinoio/mono` |
| `@delino/byoa-tauri`    | La conexión entre el contenido web y el plugin de Rust.                                                               | npm                                                    |
| `@delino/byoa-react`    | Hooks y componentes de React para la configuración, el inicio de sesión, la ejecución y las solicitudes de permiso.   | npm                                                    |
| `@delino/byoa-protocol` | Los tipos de mensajes y la interfaz `Transport`, para crear su propio cliente o conexión.                             | npm                                                    |

En una aplicación de Tauri, los componentes funcionan juntos en este orden:

```text
React components -> @delino/byoa-tauri -> tauri-plugin-byoa -> byoa serve -> agent
```

## Conceptos

- Un **agente** es un programa de otro proveedor que actúa como agente de programación, por ejemplo, `codex` o `claude`. El agente conserva sus propios datos de inicio de sesión, configuración y sesiones.
- Una **ejecución** es un turno: una instrucción, los eventos del agente y un resultado.
- Una **sesión** es una conversación. Cada ejecución devuelve un ID de sesión. Con este ID, una ejecución posterior puede continuar la sesión.
- Una **solicitud de permiso** es una pregunta que hace el agente antes de actuar, por ejemplo, antes de ejecutar un comando. El usuario responde a la solicitud.
- Una **política** define lo que permite la aplicación: los directorios en los que puede iniciarse una ejecución y si un agente puede actuar sin pedir permiso. Solo el código nativo de la aplicación puede establecerla.
- Una **conexión** es un proceso de `byoa serve` que da servicio a una ventana. Mantiene una única política desde el inicio hasta el final.

## Plataformas compatibles

- El comando `byoa` funciona en Linux, macOS 12 o posterior y Windows, en las arquitecturas `amd64` y `arm64`.
- El plugin de Rust solo es compatible con Tauri `3.0.0-alpha.7` en equipos de escritorio. No es compatible con Tauri 2.
- El paquete de React requiere React 19. Sus estilos predeterminados requieren un motor de navegador compatible con la función de CSS `light-dark()`, por ejemplo, Chromium 123 o Safari 17.5.

## Limitaciones actuales

- La versión actual del comando `byoa` es la `0.3.1`, y la de los paquetes npm es la `0.1.7`.
- Las aplicaciones móviles no pueden usar el plugin porque no pueden iniciar `byoa`.
- BYOA no instala ni actualiza agentes. Los componentes de React muestran al usuario el comando de instalación.
- BYOA no tiene un campo para introducir una clave de API. Si un agente ya usa una clave de API, funciona con BYOA y este indica que la usa.
- BYOA no puede iniciar el proceso de inicio de sesión de Claude Code ni de OpenCode. El usuario debe iniciar sesión con el programa del agente.
- Las instrucciones solo pueden contener texto. Usted no puede adjuntar imágenes ni archivos.
- BYOA no transmite al usuario las preguntas de los agentes, solo las solicitudes de permiso.
- BYOA no mantiene una lista de conversaciones. Su aplicación almacena los ID de sesión que necesita.

BYOA no requiere una cuenta de Delino. El uso de los modelos se factura con cargo al plan o a la clave de API del usuario. Todos los componentes se distribuyen bajo la licencia Apache-2.0.

BYOA no está afiliado a OpenAI, Anthropic, xAI, Google ni al proyecto OpenCode.

## Encuentre su tarea

| Tarea                                                       | Página                                                     |
| ----------------------------------------------------------- | ---------------------------------------------------------- |
| Crear una pequeña aplicación de Tauri que ejecute un agente | [Inicio rápido](/es/guide/byoa/quickstart)                 |
| Instalar `byoa` y usarlo en una terminal                    | [Línea de comandos](/es/guide/byoa/command-line)           |
| Consultar qué necesita y qué permite cada agente            | [Agentes compatibles](/es/guide/byoa/agents)               |
| Añadir el plugin y establecer la política                   | [Integración con Tauri](/es/guide/byoa/tauri)              |
| Incluir `byoa` en su instalador                             | [Distribuya su aplicación](/es/guide/byoa/distribution)    |
| Usar los componentes completos                              | [Componentes de React](/es/guide/byoa/react-components)    |
| Crear su propia interfaz                                    | [Hooks de React](/es/guide/byoa/react-hooks)               |
| Cambiar los colores, el texto o el marcado                  | [Estilos y texto](/es/guide/byoa/customization)            |
| Gestionar los permisos, la cancelación y las sesiones       | [Ejecuciones y permisos](/es/guide/byoa/runs)              |
| Escribir un cliente o una conexión sin Tauri                | [Protocolo y transportes](/es/guide/byoa/protocol)         |
| Ejecutar un agente desde un programa de Go                  | [Paquetes de Go](/es/guide/byoa/go)                        |
| Consultar un comando o una opción                           | [Referencia de comandos](/es/guide/byoa/command-reference) |
| Saber qué se almacena y qué datos salen del equipo          | [Seguridad y datos](/es/guide/byoa/security)               |
| Encontrar la causa de un error                              | [Solución de problemas](/es/guide/byoa/troubleshooting)    |
