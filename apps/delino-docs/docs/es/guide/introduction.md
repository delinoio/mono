# Introducción

Delino crea herramientas de desarrollo para equipos que ejecutan cargas de trabajo de IA, entornos aislados y tareas de CI en su propio hardware. Delino Gateway, OwnSand y BYOA funcionan de forma independiente. SandRun usa OwnSand para ejecutar sus tareas.

## Productos

| Producto                                            | Finalidad                                                                                                                                         |
| --------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/es/guide/gateway)                 | Ofrece a las aplicaciones un único punto de acceso a tus proveedores de modelos. Tú gestionas las rutas, las claves y los presupuestos.           |
| [OwnSand](/es/guide/ownsand)                        | Convierte tus dispositivos Linux, macOS y Windows en una nube privada de entornos aislados.                                                       |
| [SandRun](/es/guide/sandrun)                        | Ejecuta tareas de GitHub Actions, sesiones de agentes de programación y sesiones de desarrollo en los dispositivos de tu organización de OwnSand. |
| [BYOA](/es/guide/byoa)                              | Añade un agente de programación a una aplicación de escritorio con las credenciales de acceso y el plan del usuario.                              |
| [Cuentas y facturación](/es/guide/accounts-billing) | Usa una sola cuenta para los servicios alojados y paga por su uso con crédito de prepago.                                                         |

### Delino Gateway

Usa Delino Gateway cuando varias aplicaciones o equipos realicen llamadas a proveedores de modelos. Cada aplicación recibe una clave de espacio de trabajo y utiliza un alias de modelo en sus llamadas. Puedes cambiar el proveedor, el modelo o las credenciales asociados a un alias sin modificar las aplicaciones. También puedes establecer presupuestos y consultar cada solicitud.

Delino Gateway es una versión preliminar en desarrollo. Lo alojas en un servidor Linux con una base de datos PostgreSQL. Delino también ofrece una versión preliminar alojada, [Gateway Cloud](/es/guide/gateway), que requiere una cuenta de Delino.

### OwnSand

Usa OwnSand cuando personas o programas necesiten máquinas aisladas durante poco tiempo y tengas equipos con capacidad disponible. Cada entorno aislado es una máquina virtual que se ejecuta en uno de tus dispositivos. Puedes crear, usar y eliminar entornos aislados desde la consola, con la herramienta de línea de comandos o con un SDK.

Delino aloja el plano de control. Este selecciona un dispositivo para cada entorno aislado y controla el acceso. Los propios entornos aislados siempre se ejecutan en tus dispositivos.

### SandRun

Usa SandRun cuando los dispositivos deban procesar una cola de trabajo: tareas de CI, agentes de programación y compilaciones en otro sistema operativo. SandRun crea un entorno aislado de OwnSand para cada tarea o sesión y lo elimina cuando termina el trabajo.

### BYOA

Usa BYOA de Delino ("Bring Your Own Agent") cuando desarrolles una aplicación de escritorio que deba ejecutar un agente de programación, como Codex o Claude Code. BYOA busca el agente en el equipo del usuario, lo inicia y muestra sus solicitudes de permisos. Incluye una herramienta de línea de comandos, un complemento para Tauri y componentes de React.

## Cómo funcionan juntos los productos

- Delino Gateway funciona de forma independiente. Si alojas tu propia instancia de la puerta de enlace, no necesitas una cuenta de Delino.
- OwnSand también funciona de forma independiente. Necesitas una cuenta de Delino, una organización, una cuenta de facturación y al menos un dispositivo.
- SandRun usa OwnSand. Mantiene una sola cola para todo el trabajo, de modo que una tarea de CI y una sesión de agente pueden usar los mismos dispositivos.
- BYOA funciona de forma independiente. No requiere una cuenta de Delino.

### Ejemplo: un servidor Linux y dos Mac

Un equipo tiene un servidor Linux y dos ordenadores Mac. Quiere usarlos para CI, para agentes de programación y para probar una aplicación de escritorio.

1. Un administrador crea una organización de OwnSand, vincula una cuenta de facturación y añade los tres ordenadores como dispositivos. El administrador define qué proporción de los recursos de cada ordenador pueden usar los entornos aislados.
2. El administrador crea una organización de SandRun, la vincula a la organización de OwnSand y conecta GitHub.
3. El administrador crea perfiles de ejecutor, por ejemplo, `linux-build` con prioridad alta y `mac-test` con prioridad más baja.
4. Un desarrollador envía un commit. El flujo de trabajo usa la etiqueta `sandrun-linux-build`, por lo que SandRun crea un entorno aislado en el servidor Linux y ejecuta la tarea en él.
5. Un agente de programación que se ejecuta en un portátil debe probar un cambio en macOS. Crea una sesión de desarrollo, copia el proyecto en el entorno aislado y ejecuta las pruebas en uno de los Mac.
6. Los Mac están ocupados. Las siguientes solicitudes esperan en la misma cola y SandRun inicia primero la solicitud de mayor prioridad.
7. El equipo también ejecuta una instancia de Delino Gateway en su propio servidor. Los agentes de programación usan un mismo alias de modelo en sus llamadas y el administrador les asigna un presupuesto. SandRun y OwnSand no necesitan la puerta de enlace, y esta tampoco los necesita.

Al final del mes, la cuenta de facturación muestra el uso de OwnSand correspondiente a todo este trabajo. OwnSand no cobra por los dispositivos, los miembros ni el tiempo de ejecución de los entornos aislados. Consulta [Precios y uso](/es/guide/accounts-billing/prices).

## Dónde se guardan tus datos

| Datos                                                                     | Ubicación                                                                                                                                                                   |
| ------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Base de datos de la puerta de enlace, identidades y claves de proveedores | Tu instalación de Delino Gateway.                                                                                                                                           |
| Prompts y sesiones de un agente en BYOA                                   | El equipo del usuario y el proveedor de modelos del agente. Delino no recibe nada.                                                                                          |
| Discos de los entornos aislados e instantáneas locales                    | El dispositivo que ejecuta el entorno aislado.                                                                                                                              |
| Instantáneas exportadas                                                   | Almacenamiento gestionado por Delino. Una instantánea solo sale de un dispositivo cuando la exportas.                                                                       |
| Salida de comandos y contenido de archivos                                | Se transmiten directamente entre tu equipo y el dispositivo cuando la red lo permite. De lo contrario, un servidor de retransmisión de Delino los reenvía sin almacenarlos. |
| Organizaciones, miembros, dispositivos y lista de entornos aislados       | Los planos de control de OwnSand y SandRun, alojados por Delino.                                                                                                            |
| Cuentas de facturación, uso, crédito y facturas                           | Delino Accounts. Paddle procesa los pagos y conserva los datos de pago.                                                                                                     |

## Código fuente y licencias

El código fuente se encuentra en el repositorio [delinoio/mono](https://github.com/delinoio/mono).

| Componente                                                                    | Licencia                                   |
| ----------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                                                | Licencia Apache 2.0                        |
| CLI de OwnSand, CLI de SandRun y los SDK                                      | Licencia Apache 2.0                        |
| BYOA                                                                          | Licencia Apache 2.0                        |
| Consolas web                                                                  | Licencia Apache 2.0                        |
| Servidores alojados                                                           | Functional Source License (`FSL-1.1-ALv2`) |
| Agente de dispositivo de OwnSand y su programa auxiliar en un entorno aislado | Functional Source License (`FSL-1.1-ALv2`) |

Cada versión sujeta a la Functional Source License pasa a estar bajo la licencia Apache 2.0 dos años después de que Delino la ponga a disposición del público. El archivo de licencia de cada versión contiene los términos completos.

## Próximos pasos

- Ve a [Primeros pasos](/es/guide/getting-started) para elegir un producto y preparar tu cuenta.
