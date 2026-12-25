# Introducción

Delino desarrolla herramientas para equipos que ejecutan cargas de trabajo de IA, entornos aislados y trabajos de CI en su propio hardware. Delino Gateway y OwnSand funcionan de forma independiente. SandRun utiliza OwnSand para ejecutar sus tareas.

## Productos

| Producto                                            | Finalidad                                                                                                                                           |
| --------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/es/guide/gateway)                 | Ofrece a tus aplicaciones un único punto de conexión para tus proveedores de modelos. Tú gestionas las rutas, las claves y los presupuestos.        |
| [OwnSand](/es/guide/ownsand)                        | Convierte tus dispositivos Linux, macOS y Windows en una nube privada de entornos aislados.                                                         |
| [SandRun](/es/guide/sandrun)                        | Ejecuta trabajos de GitHub Actions, sesiones de agentes de programación y sesiones de desarrollo en los dispositivos de tu organización de OwnSand. |
| [Cuentas y facturación](/es/guide/accounts-billing) | Usa una sola cuenta para los servicios alojados y paga por su uso con saldo prepago.                                                                |

### Delino Gateway

Usa Delino Gateway cuando varias aplicaciones o equipos hagan llamadas a proveedores de modelos. Cada aplicación recibe una clave de espacio de trabajo y utiliza un alias de modelo para las llamadas. Puedes cambiar el proveedor, el modelo o las credenciales asociados a un alias sin modificar las aplicaciones. También puedes establecer presupuestos y consultar cada solicitud.

Delino Gateway está en versión preliminar de desarrollo. Lo alojas en un servidor Linux con una base de datos PostgreSQL. Delino también ofrece una versión preliminar alojada, [Gateway Cloud](/es/guide/gateway), que requiere una cuenta de Delino.

### OwnSand

Usa OwnSand cuando las personas o los programas necesiten máquinas aisladas durante un breve período y dispongas de equipos con capacidad libre. Cada entorno aislado es una máquina virtual que se ejecuta en uno de tus dispositivos. Puedes crear, usar y eliminar entornos aislados desde la consola, con la herramienta de línea de comandos o con un SDK.

Delino aloja el plano de control. Este selecciona un dispositivo para cada entorno aislado y controla el acceso. Los entornos aislados siempre se ejecutan en tus dispositivos.

### SandRun

Usa SandRun cuando los dispositivos deban procesar una cola de tareas: trabajos de CI, agentes de programación y compilaciones en otro sistema operativo. SandRun crea un entorno aislado de OwnSand para cada trabajo o sesión y lo elimina cuando termina la tarea.

## Cómo funcionan juntos los productos

- Delino Gateway funciona de forma independiente. Si alojas tu propia instancia de Delino Gateway, no necesitas una cuenta de Delino.
- OwnSand también funciona de forma independiente. Necesitas una cuenta de Delino, una organización, una cuenta de facturación y al menos un dispositivo.
- SandRun utiliza OwnSand. Mantiene una única cola para todas sus tareas, de modo que un trabajo de CI y una sesión de agente pueden usar los mismos dispositivos.

### Ejemplo: un servidor Linux y dos Mac

Un equipo tiene un servidor Linux y dos ordenadores Mac. Quiere usarlos para la CI, los agentes de programación y las pruebas de una aplicación de escritorio.

1. Un administrador crea una organización de OwnSand, vincula una cuenta de facturación y añade los tres ordenadores como dispositivos. El administrador determina qué cantidad de los recursos de cada ordenador pueden usar los entornos aislados.
2. El administrador crea una organización de SandRun, la vincula a la organización de OwnSand y conecta GitHub.
3. El administrador crea perfiles de ejecutor, por ejemplo, `linux-build` con prioridad alta y `mac-test` con una prioridad menor.
4. Un desarrollador envía un commit al repositorio remoto. El flujo de trabajo usa la etiqueta `sandrun-linux-build`, por lo que SandRun crea un entorno aislado en el servidor Linux y ejecuta el trabajo en él.
5. Un agente de programación que se ejecuta en un portátil necesita probar un cambio en macOS. Crea una sesión de desarrollo, copia el proyecto en el entorno aislado y ejecuta las pruebas en uno de los Mac.
6. Los Mac están ocupados. Las siguientes solicitudes esperan en la misma cola y SandRun procesa primero la solicitud de mayor prioridad.
7. El equipo también ejecuta una instancia de Delino Gateway en su propio servidor. Los agentes de programación usan un único alias de modelo para sus llamadas y el administrador les asigna un presupuesto. SandRun y OwnSand no necesitan Delino Gateway, y Delino Gateway tampoco los necesita.

Al final del mes, la cuenta de facturación muestra el uso de OwnSand correspondiente a todas estas tareas. OwnSand no cobra por los dispositivos, los miembros ni el tiempo de ejecución de los entornos aislados. Consulta [Precios y uso](/es/guide/accounts-billing/prices).

## Dónde se guardan tus datos

| Datos                                                                | Ubicación                                                                                                                                                                  |
| -------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Base de datos, identidades y claves de proveedores de Delino Gateway | Tu instalación de Delino Gateway.                                                                                                                                          |
| Discos de los entornos aislados e instantáneas locales               | El dispositivo que ejecuta el entorno aislado.                                                                                                                             |
| Instantáneas exportadas                                              | Almacenamiento gestionado por Delino. Una instantánea solo sale de un dispositivo cuando la exportas.                                                                      |
| Salida de los comandos y contenido de los archivos                   | Se envían directamente entre tu ordenador y el dispositivo cuando la red lo permite. De lo contrario, un servidor de retransmisión de Delino los reenvía sin almacenarlos. |
| Organizaciones, miembros, dispositivos y lista de entornos aislados  | Los planos de control de OwnSand y SandRun, alojados por Delino.                                                                                                           |
| Cuentas de facturación, uso, saldo y facturas                        | Delino Accounts. Paddle procesa los pagos y conserva los datos de pago.                                                                                                    |

## Código fuente y licencias

El código fuente está en el repositorio [delinoio/mono](https://github.com/delinoio/mono).

| Componente                                                                    | Licencia                                   |
| ----------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                                                | Licencia Apache 2.0                        |
| CLI de OwnSand, CLI de SandRun y los SDK                                      | Licencia Apache 2.0                        |
| Consolas web                                                                  | Licencia Apache 2.0                        |
| Servidores alojados                                                           | Functional Source License (`FSL-1.1-ALv2`) |
| Agente de dispositivo de OwnSand y su programa auxiliar en un entorno aislado | Functional Source License (`FSL-1.1-ALv2`) |

Cada versión sujeta a la Functional Source License pasa a regirse por la licencia Apache 2.0 dos años después de que Delino la ponga a disposición del público. El archivo de licencia de cada versión contiene los términos completos.

## Próximos pasos

- Ve a [Primeros pasos](/es/guide/getting-started) para elegir un producto y preparar tu cuenta.
