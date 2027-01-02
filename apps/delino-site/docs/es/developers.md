---
title: Desarrolladores
description: Elija una puerta de enlace para modelos, ejecute tareas de CI y agentes de programación en sandboxes privados o automatice un flujo de trabajo con SandFlow.
sidebar: false
outline: false
---

# Ejecute cargas de trabajo de IA, sandboxes y tareas de CI en su propio hardware

Empiece con un equipo que esté bajo su control. Regístrelo una sola vez y utilícelo para ejecutar un trabajo de CI, conversar con un agente de programación o ejecutar un flujo de trabajo programado. También puede usar Delino Gateway o BYOA sin registrar ningún equipo.

[Abrir Delino Console](https://console.delino.io) · [Leer la documentación](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## Productos

### Delino Gateway

Ofrezca a sus aplicaciones un único endpoint para todos sus proveedores de modelos. Gestione los alias de modelos, las claves virtuales, la rotación de credenciales, los presupuestos y los registros de solicitudes sin modificar el código de sus aplicaciones. Disponible como versión preliminar de desarrollo autoalojada bajo la licencia Apache 2.0 y como versión preliminar alojada (Gateway Cloud).

[Leer la guía de Delino Gateway](https://docs.delino.io/guide/gateway) · [Abrir Gateway Cloud](https://console.delino.io/products/gateway)

### OwnSand

Convierta sus máquinas Linux, macOS y Windows en una nube privada de sandboxes. Cada sandbox se ejecuta como una máquina virtual aislada cuyo disco permanece en su dispositivo. Gestione los dispositivos en la consola web y trabaje con los sandboxes desde la consola, la Delino CLI o el SDK de Go.

[Leer la guía de OwnSand](https://docs.delino.io/guide/ownsand) · [Abrir OwnSand](https://console.delino.io/products/ownsand)

### SandRun

Ejecute trabajos de GitHub Actions en sus dispositivos OwnSand desde una cola con prioridades. Cada trabajo recibe un sandbox de máquina virtual nuevo que se elimina automáticamente al finalizar la tarea.

[Leer la guía de SandRun](https://docs.delino.io/guide/sandrun) · [Abrir SandRun](https://console.delino.io/products/sandrun)

### SandCrew

Inicie una sesión de programación con Claude Code u OpenAI Codex utilizando sus propias credenciales de proveedor o las de su organización. Pida al agente que investigue una prueba fallida, revise las diferencias del código y responda a las solicitudes de permiso en el chat. Pause la sesión y reanúdela más tarde sin abrir una solicitud de incorporación de cambios.

[Abrir SandCrew](https://console.delino.io/products/sandcrew)

### SandFlow

Describa un objetivo y sus restricciones en lenguaje natural o escriba un flujo de trabajo en TypeScript. Inícielo manualmente, según una programación o en respuesta a un evento. Por ejemplo, ejecute un comando de prueba, pida a un agente que investigue los fallos y espere a recibir aprobación antes de continuar. El historial de ejecuciones muestra el dispositivo, los intentos y el resultado de cada paso.

[Abrir SandFlow](https://console.delino.io/products/sandflow)

### DeliDev

Utilice una sola aplicación nativa de escritorio para continuar una conversación de SandCrew, responder a una solicitud de permiso, aprobar un paso de SandFlow, consultar los trabajos de SandRun en cola o controlar un sandbox de OwnSand. También puede ejecutar, mediante BYOA, agentes de programación instalados en su equipo. Abra el mismo producto y la misma organización en Delino Console cuando necesite la interfaz web. Las versiones para dispositivos móviles están en pruebas internas.

[Descargar DeliDev para Linux, macOS o Windows](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)

### Delino CLI

Los binarios publicados de la CLI no incluyen una configuración integrada de Logto, por lo que `delino login` requiere su propia configuración de Logto para la CLI. Use una clave de API distinta para cada servicio:

- Cree una clave de API personal o de organización de OwnSand (`OWNSAND_API_KEY`) en Delino Console para listar los dispositivos y gestionar los sandboxes con `delino ownsand` (también puede crear una `SANDRUN_API_KEY` personal en Console para sesiones de desarrollo de SandRun).
- Use `delino sandcrew` (`SANDCREW_API_KEY`) para gestionar sesiones de agentes de programación y `delino sandflow` (`SANDFLOW_API_KEY`) para gestionar flujos de trabajo con claves creadas mediante una sesión configurada de `delino login`. Si no dispone de ella, utilice SandCrew y SandFlow en [Delino Console](https://console.delino.io).
- Use `delino mcp` para ejecutar el servidor MCP compartido entre los servicios configurados. Consulte los trabajos de GitHub Actions de SandRun en [Delino Console](https://console.delino.io/products/sandrun).

[Instalar Delino CLI](https://docs.delino.io/guide/getting-started/downloads) · [Configurar las claves de API](https://docs.delino.io/guide/getting-started/downloads#access)

### BYOA by Delino

Integre agentes de programación como OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI y OpenCode en aplicaciones de escritorio de Tauri. Cada usuario ejecuta el agente con sus propias credenciales y su propio plan mediante el comando `byoa`, el complemento de Tauri y los componentes de React.

[Leer la guía de BYOA](https://docs.delino.io/guide/byoa)

## Cómo funcionan los productos en conjunto

En [Delino Console](https://console.delino.io), elija una organización y cambie de producto sin salir de ella. Los enlaces a los productos de esta página abren su organización personal. Para trabajar con un equipo, seleccione primero el equipo en Console y abra el producto desde allí. Los propietarios conceden acceso a cada producto por separado.

- **Delino Gateway** funciona de forma independiente. Una puerta de enlace autoalojada no requiere una cuenta de Delino.
- **OwnSand** funciona de forma independiente con su cuenta de Delino, su organización, su cuenta de facturación y al menos un dispositivo registrado.
- **SandRun** se basa en OwnSand para programar trabajos de CI de GitHub Actions desde una cola con prioridades en los mismos equipos.
- **SandCrew** ejecuta las sesiones de agentes de programación directamente en sandboxes de OwnSand, o en perfiles de ejecutor heredados de SandRun cuando están configurados. Un administrador selecciona los perfiles que puede utilizar el equipo.
- **SandFlow** ejecuta comandos de sandbox en OwnSand o SandRun y envía las tareas de los agentes a SandCrew. Abra la sesión vinculada desde una ejecución para ver lo que hizo el agente.
- **DeliDev** y **Delino CLI** son clientes. No necesita registrar el equipo que usa para conectarse a un sandbox.
- **BYOA by Delino** funciona de forma independiente y no requiere una cuenta de Delino.

[Configurar una organización y la facturación](https://docs.delino.io/guide/getting-started) · [Gestionar su cuenta](https://accounts.delino.io)

## Licencias

Todo el código fuente se encuentra en [delinoio/mono](https://github.com/delinoio/mono).

| Componente                                                                                    | Licencia                                   |
| --------------------------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway autoalojado, DeliDev, CLI de Delino, SDK, BYOA y consolas web                  | Licencia Apache 2.0                        |
| Planos de control alojados, agente de dispositivo y asistente del sistema invitado de OwnSand | Functional Source License (`FSL-1.1-ALv2`) |

Cada versión publicada bajo `FSL-1.1-ALv2` pasa a regirse por la licencia Apache 2.0 dos años después de su publicación.

¿Busca un asistente personal de IA para sus notas, enlaces y tareas de supervisión del día a día? [Conozca Lino](/es/lino) o consulte [Privacidad y hardware](/es/privacy) para saber dónde se almacenan los datos.

¿Necesita informar de un problema o solicitar ayuda? Envíe un correo electrónico a [support@delino.io](mailto:support@delino.io).
