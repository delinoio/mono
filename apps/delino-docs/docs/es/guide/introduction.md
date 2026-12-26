# Introducción

Delino crea herramientas de desarrollo para equipos que ejecutan cargas de trabajo de IA, sandboxes y trabajos de CI en su propio hardware. Delino Gateway, OwnSand y BYOA funcionan cada uno por su cuenta. SandRun ejecuta su trabajo en OwnSand.

## Productos

| Producto                                            | Finalidad                                                                                                                                           |
| --------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/es/guide/gateway)                 | Ofrezca a las aplicaciones un único punto de conexión para los proveedores de modelos. Usted gestiona las rutas, las claves y los presupuestos.     |
| [OwnSand](/es/guide/ownsand)                        | Convierta sus dispositivos Linux, macOS y Windows en una nube privada de sandboxes.                                                                 |
| [SandRun](/es/guide/sandrun)                        | Ejecute trabajos de GitHub Actions, sesiones de agentes de programación y sesiones de desarrollo en los dispositivos de su organización de OwnSand. |
| [BYOA](/es/guide/byoa)                              | Añada un agente de programación a una aplicación de escritorio. Se ejecuta con la cuenta y el plan del usuario.                                     |
| [Cuentas y facturación](/es/guide/accounts-billing) | Use una sola cuenta para los servicios alojados y pague el uso con crédito prepago.                                                                 |

### Delino Gateway

Use Delino Gateway cuando varias aplicaciones o equipos realicen llamadas a proveedores de modelos. Cada aplicación recibe una clave de espacio de trabajo y llama a un alias de modelo. Puede cambiar el proveedor, el modelo o las credenciales asociados a un alias sin modificar las aplicaciones. También puede establecer presupuestos y consultar cada solicitud.

Delino Gateway es una versión preliminar en desarrollo. Usted lo aloja en un servidor Linux con una base de datos PostgreSQL. Delino también ofrece una versión preliminar alojada, [Gateway Cloud](/es/guide/gateway), que requiere una cuenta de Delino.

### OwnSand

Use OwnSand cuando personas o programas necesiten máquinas aisladas durante poco tiempo y usted tenga equipos con capacidad disponible. Cada sandbox es una máquina virtual que se ejecuta en uno de sus dispositivos. Puede crear, usar y eliminar sandboxes desde la consola, con la herramienta de línea de comandos o con un SDK.

Delino aloja el plano de control, que selecciona un dispositivo para cada sandbox y controla el acceso. Los sandboxes siempre se ejecutan en sus propios dispositivos.

### SandRun

Use SandRun cuando sus dispositivos tengan que procesar una cola de trabajos de CI, agentes de programación y compilaciones en otro sistema operativo. SandRun crea un sandbox de OwnSand para cada trabajo o sesión y lo elimina al terminar.

### BYOA

Use BYOA de Delino ("Bring Your Own Agent") cuando desarrolle una aplicación de escritorio que necesite ejecutar un agente de programación, como Codex o Claude Code. BYOA busca el agente en el equipo del usuario, lo inicia y muestra sus solicitudes de permisos. Incluye una herramienta de línea de comandos, un complemento para Tauri y componentes de React.

## Cómo funcionan juntos los productos

- Delino Gateway funciona de forma independiente. Si aloja su propia instancia de la puerta de enlace, no necesita una cuenta de Delino.
- OwnSand también funciona de forma independiente. Usted necesita una cuenta de Delino, una organización, una cuenta de facturación y al menos un dispositivo.
- SandRun usa OwnSand. Mantiene una sola cola para todo el trabajo, de modo que un trabajo de CI y una sesión de agente pueden usar los mismos dispositivos.
- BYOA funciona de forma independiente. No requiere una cuenta de Delino.

### Ejemplo: un servidor Linux y dos Mac

Un equipo tiene un servidor Linux y dos Mac. Quiere usarlos para CI, agentes de programación y pruebas de una aplicación de escritorio.

1. Un administrador crea una organización de OwnSand, vincula una cuenta de facturación y añade los tres ordenadores como dispositivos. El administrador define qué proporción de los recursos de cada ordenador pueden usar los sandboxes.
2. El administrador crea una organización de SandRun, la vincula a la organización de OwnSand y conecta GitHub.
3. El administrador crea perfiles de ejecutor, por ejemplo, `linux-build` con prioridad alta y `mac-test` con prioridad más baja.
4. Un desarrollador envía un commit. El flujo de trabajo usa la etiqueta `sandrun-linux-build`, por lo que SandRun crea un sandbox en el servidor Linux y ejecuta el trabajo en él.
5. Un agente de programación que se ejecuta en un portátil necesita probar un cambio en macOS. Crea una sesión de desarrollo, copia el proyecto en el sandbox y ejecuta las pruebas en uno de los Mac.
6. Los Mac están ocupados, así que las siguientes solicitudes esperan en la misma cola. SandRun inicia primero la de mayor prioridad.
7. El equipo también ejecuta una instancia de Delino Gateway en su propio servidor. Los agentes de programación llaman a un mismo alias de modelo y el administrador les asigna un presupuesto. SandRun y OwnSand no necesitan la puerta de enlace, y esta tampoco los necesita.

Al final del mes, la cuenta de facturación muestra el uso de OwnSand correspondiente a todo este trabajo. OwnSand no cobra por los dispositivos, los miembros ni el tiempo de ejecución de los sandboxes. Consulte [Precios y uso](/es/guide/accounts-billing/prices).

## Dónde se guardan sus datos

| Datos                                                                     | Ubicación                                                                                                                                                                   |
| ------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Base de datos de la puerta de enlace, identidades y claves de proveedores | Su instalación de Delino Gateway.                                                                                                                                           |
| Prompts y sesiones de un agente de BYOA                                   | El equipo del usuario y el proveedor de modelos del agente. Delino no recibe nada.                                                                                          |
| Discos de los sandboxes e instantáneas locales                            | El dispositivo que ejecuta el sandbox.                                                                                                                                      |
| Instantáneas exportadas                                                   | Almacenamiento gestionado por Delino. Una instantánea solo sale de un dispositivo cuando usted la exporta.                                                                  |
| Salida de comandos y contenido de archivos                                | Se transmiten directamente entre su equipo y el dispositivo cuando la red lo permite. De lo contrario, un servidor de retransmisión de Delino los reenvía sin almacenarlos. |
| Organizaciones, miembros, dispositivos y lista de sandboxes               | Los planos de control de OwnSand y SandRun, alojados por Delino.                                                                                                            |
| Cuentas de facturación, uso, crédito y facturas                           | Delino Accounts. Polar procesa los pagos y conserva los datos de pago.                                                                                                      |

## Código fuente y licencias

El código fuente se encuentra en el repositorio [delinoio/mono](https://github.com/delinoio/mono).

| Componente                                                            | Licencia                                   |
| --------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                                        | Licencia Apache 2.0                        |
| CLI de OwnSand, CLI de SandRun y los SDK                              | Licencia Apache 2.0                        |
| BYOA                                                                  | Licencia Apache 2.0                        |
| Consolas web                                                          | Licencia Apache 2.0                        |
| Servidores alojados                                                   | Functional Source License (`FSL-1.1-ALv2`) |
| Agente de dispositivo de OwnSand y su programa auxiliar en un sandbox | Functional Source License (`FSL-1.1-ALv2`) |

Cada versión sujeta a la Functional Source License pasa a estar bajo la licencia Apache 2.0 dos años después de que Delino la ponga a disposición del público. El archivo de licencia de cada versión contiene los términos completos.

## Próximos pasos

- Vaya a [Primeros pasos](/es/guide/getting-started) para elegir un producto y preparar su cuenta.
