# Introducción

Use Delino para conectar proveedores de modelos, ejecutar compilaciones y agentes de programación en su propio hardware o guardar notas personales y hacer un seguimiento de sus tareas. Empiece por el producto que mejor se adapte a su tarea.

## Productos

| Producto                                            | Finalidad                                                                                                                              |
| --------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/es/guide/gateway)                 | Ofrezca a las aplicaciones un único endpoint para sus proveedores de modelos. Usted gestiona las rutas, las claves y los presupuestos. |
| [OwnSand](/es/guide/ownsand)                        | Convierta sus dispositivos Linux, macOS y Windows en una nube privada de sandboxes.                                                    |
| [SandRun](/es/guide/sandrun)                        | Ejecute trabajos de GitHub Actions y sesiones de desarrollo en los dispositivos de su organización de OwnSand.                         |
| [SandCrew](/es/guide/sandcrew)                      | Trabaje con un agente de programación en un sandbox y revise los cambios en el chat.                                                   |
| [SandFlow](/es/guide/sandflow)                      | Combine comandos, agentes y aprobaciones en un flujo de trabajo repetible.                                                             |
| [DeliDev](/es/guide/delidev)                        | Gestione sesiones, ejecuciones y entornos desde el escritorio.                                                                         |
| [Lino](/es/guide/lino)                              | Almacene recuerdos y haga un seguimiento de sus tareas (para usuarios con acceso a Lino).                                              |
| [BYOA](/es/guide/byoa)                              | Añada un agente de programación a una aplicación de escritorio. Se ejecuta con la sesión y el plan del usuario.                        |
| [Cuentas y facturación](/es/guide/accounts-billing) | Use una sola cuenta para los servicios alojados y pague por el uso con crédito prepago.                                                |

### Delino Gateway

Use Delino Gateway cuando varias aplicaciones o equipos de trabajo realicen llamadas a proveedores de modelos. Cada aplicación recibe una clave de espacio de trabajo y realiza llamadas a un alias de modelo. Puede cambiar el proveedor, el modelo o las credenciales asociados a un alias sin modificar las aplicaciones. También puede establecer presupuestos y consultar cada solicitud.

Delino Gateway es una versión preliminar en desarrollo. Usted lo aloja en un servidor Linux con una base de datos PostgreSQL. Delino también ofrece una versión preliminar alojada, [Gateway Cloud](/es/guide/gateway/cloud), que requiere una cuenta de Delino.

### OwnSand

Use OwnSand cuando las personas o los programas necesiten máquinas aisladas durante poco tiempo y usted disponga de equipos con capacidad libre. Cada sandbox es una máquina virtual en uno de sus dispositivos. Puede crear, usar y eliminar sandboxes en la consola, con la herramienta de línea de comandos o con un SDK.

Delino aloja el plano de control, que selecciona un dispositivo para cada sandbox y controla el acceso. Los sandboxes siempre se ejecutan en sus dispositivos.

### SandRun

Use SandRun cuando sus dispositivos deban procesar una cola de trabajos de CI y compilaciones en otro sistema operativo. SandRun crea un sandbox de OwnSand para cada trabajo o sesión y lo elimina cuando termina el trabajo.

### SandCrew y SandFlow

Use SandCrew para conversar con un solo agente. Use SandFlow para procesos que puedan requerir varios agentes, comandos o decisiones. Por ejemplo, programe un flujo de trabajo para ejecutar una comprobación y, a continuación, solicitar aprobación antes de que un agente investigue un fallo.

### DeliDev y Lino

Use DeliDev para gestionar el trabajo de su equipo desde una aplicación de escritorio. Lino es un asistente personal independiente. Puede guardar contenido sin realizar ninguna acción al respecto. Configure un equipo cuando quiera que Lino ejecute tareas.

### BYOA

Use BYOA de Delino ("Bring Your Own Agent") cuando desarrolle una aplicación de escritorio que necesite ejecutar un agente de programación, como Codex o Claude Code. BYOA localiza el agente en el equipo del usuario, lo inicia y muestra sus solicitudes de permiso. Incluye una herramienta de línea de comandos, un complemento para Tauri y componentes de React.

## Cómo funcionan juntos los productos

- Delino Gateway funciona de forma independiente. Una puerta de enlace que aloje usted mismo no requiere una cuenta de Delino.
- OwnSand también funciona de forma independiente. Necesita una cuenta de Delino, una organización, una cuenta de facturación y al menos un dispositivo.
- SandRun usa OwnSand. Mantiene una sola cola para todo el trabajo, de modo que un trabajo de CI y una sesión de desarrollo pueden usar los mismos dispositivos.
- SandCrew se ejecuta en sandboxes de OwnSand o en sesiones de desarrollo de SandRun. SandFlow puede ejecutar comandos y scripts en OwnSand o a través de SandRun, y solicitar agentes de SandCrew. Abra el producto que inició el trabajo para consultar su progreso.
- [Delino Console](/es/guide/getting-started/console) gestiona el acceso del equipo. La [CLI de Delino](/es/guide/getting-started/cli) permite que los scripts accedan a OwnSand, SandRun, SandCrew, SandFlow y al servidor MCP compartido.
- BYOA funciona de forma independiente. No requiere una cuenta de Delino.

### Ejemplo: un servidor Linux y dos Mac

Un equipo de trabajo dispone de un servidor Linux y dos Mac. Quiere usarlos para CI, agentes de programación y pruebas de una aplicación de escritorio.

1. El propietario crea un equipo de trabajo en Delino Console, [vincula una cuenta de facturación](/es/guide/accounts-billing#set-up-billing) para OwnSand y SandRun, y añade los tres equipos informáticos con límites para cada uno.
2. El propietario concede a un miembro del equipo acceso de administrador a SandRun. El administrador conecta GitHub en la misma organización.
3. El administrador crea perfiles de ejecutor, por ejemplo, `linux-build` con prioridad alta y `mac-test` con una prioridad inferior.
4. Un desarrollador envía un commit al repositorio. El flujo de trabajo usa la etiqueta `sandrun-linux-build`, por lo que SandRun crea un sandbox en el servidor Linux y ejecuta el trabajo en él.
5. Un agente de programación en un portátil necesita probar un cambio en macOS. Crea una sesión de desarrollo, copia el proyecto en el sandbox y ejecuta las pruebas en uno de los Mac.
6. Los Mac están ocupados, por lo que las siguientes solicitudes esperan en la misma cola. SandRun inicia primero la solicitud con mayor prioridad.
7. El equipo de trabajo también ejecuta Delino Gateway en su propio servidor. Los agentes de programación realizan llamadas a un único alias de modelo y el administrador establece un presupuesto para ellos. SandRun y OwnSand no necesitan la puerta de enlace, y la puerta de enlace tampoco los necesita.

Al final del mes, la cuenta de facturación muestra el uso de OwnSand correspondiente a todo este trabajo y los cargos de SandRun por los trabajos de CI. OwnSand no cobra por los dispositivos, los miembros ni el tiempo de ejecución de los sandboxes. Consulte [Precios y uso](/es/guide/accounts-billing/prices).

## Dónde se guardan sus datos

| Datos                                                                            | Ubicación                                                                                                                                                               |
| -------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Base de datos, identidades y claves de proveedores de Gateway autoalojado        | Su instalación de Delino Gateway. Consulte [Gateway Cloud](/es/guide/gateway/cloud) para conocer los modos alojado e híbrido.                                           |
| Prompts y sesiones de un agente de BYOA                                          | El equipo del usuario y el proveedor de modelos del agente. Delino no recibe nada.                                                                                      |
| Discos de los sandboxes e instantáneas locales                                   | El dispositivo que ejecuta el sandbox.                                                                                                                                  |
| Instantáneas exportadas                                                          | Almacenamiento gestionado por Delino. Una instantánea solo sale del dispositivo cuando usted la exporta.                                                                |
| Salida de comandos interactivos y archivos de OwnSand                            | Se envían directamente entre su equipo y el dispositivo cuando la red lo permite. De lo contrario, un servidor de retransmisión de Delino los reenvía sin almacenarlos. |
| Conversaciones de SandCrew y cambios en archivos mostrados en el chat            | SandCrew conserva la [transcripción](/es/guide/sandcrew/sessions) una vez finalizado el sandbox. El agente también envía contexto al proveedor de modelos.              |
| Definiciones de flujos de trabajo, memoria y resultados de los pasos de SandFlow | SandFlow conserva el [historial de ejecuciones](/es/guide/sandflow/runs) para el propietario del flujo de trabajo.                                                      |
| Originales y documentos generados de Lino                                        | Lino los almacena en su cuenta. En un turno del modelo, se pueden enviar [extractos](/es/guide/lino/memories) al proveedor.                                             |
| Organizaciones, miembros, dispositivos y lista de sandboxes                      | Delino Accounts y los servicios de producto que utiliza (OwnSand, SandRun, SandCrew, SandFlow, Gateway Cloud)                                                           |
| Cuentas de facturación, uso, crédito y facturas                                  | Delino Accounts. Paddle procesa los pagos y conserva los datos de pago.                                                                                                 |

## Código fuente y licencias

El código fuente se encuentra en el repositorio [delinoio/mono](https://github.com/delinoio/mono).

| Componente                                                            | Licencia                                   |
| --------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                                        | Licencia Apache 2.0                        |
| CLI de Delino y SDK                                                   | Licencia Apache 2.0                        |
| BYOA                                                                  | Licencia Apache 2.0                        |
| Consolas web y aplicaciones de DeliDev y Lino                         | Licencia Apache 2.0                        |
| Servidores alojados                                                   | Functional Source License (`FSL-1.1-ALv2`) |
| Agente de dispositivo de OwnSand y su programa auxiliar en un sandbox | Functional Source License (`FSL-1.1-ALv2`) |

Cada versión sujeta a la Functional Source License pasa a regirse por la licencia Apache 2.0 dos años después de que Delino la ponga a disposición del público. El archivo de licencia de cada versión contiene los términos completos.

## Próximos pasos

- Vaya a [Primeros pasos](/es/guide/getting-started) para seleccionar un producto y preparar su cuenta.
- Para informar de un problema o solicitar ayuda, envíe un correo electrónico a [support@delino.io](mailto:support@delino.io) o consulte [Obtener ayuda](/es/guide/getting-started#get-help).
