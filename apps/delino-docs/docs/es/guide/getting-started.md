# Primeros pasos

Seleccione el producto adecuado para su tarea, prepare su cuenta y su hardware y, a continuación, consulte la guía del producto.

## Seleccionar un producto

| Tarea                                                                | Producto                                                                    |
| -------------------------------------------------------------------- | --------------------------------------------------------------------------- |
| Enviar solicitudes a modelos a través de un único endpoint           | [Delino Gateway](/es/guide/gateway)                                         |
| Usar una puerta de enlace alojada o gestionar una híbrida            | [Gateway Cloud](/es/guide/gateway/cloud)                                    |
| Crear sandboxes aislados en sus dispositivos                         | [OwnSand](/es/guide/ownsand)                                                |
| Ejecutar trabajos de CI o sesiones de desarrollo en dispositivos     | Primero [OwnSand](/es/guide/ownsand) y después [SandRun](/es/guide/sandrun) |
| Pedir a un agente de programación que trabaje en un sandbox          | [SandCrew](/es/guide/sandcrew)                                              |
| Programar tareas o esperar una aprobación                            | [SandFlow](/es/guide/sandflow)                                              |
| Gestionar agentes y dispositivos desde el escritorio                 | [DeliDev](/es/guide/delidev)                                                |
| Guardar notas personales y hacer un seguimiento de los recordatorios | [Lino](/es/guide/lino) para usuarios con acceso                             |
| Añadir un agente de programación a una aplicación de escritorio      | [BYOA](/es/guide/byoa)                                                      |

## Comprobar los requisitos

| Producto       | Cuenta de Delino | Cuenta de facturación      | Otros requisitos                                                                                                                                                                                                                                                                        |
| -------------- | ---------------- | -------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | No               | No                         | Un servidor Linux y una base de datos PostgreSQL                                                                                                                                                                                                                                        |
| Gateway Cloud  | Sí               | Para la inferencia alojada | Sus propias credenciales de proveedor para la inferencia alojada o una puerta de enlace local para el modo híbrido                                                                                                                                                                      |
| OwnSand        | Sí               | Sí                         | Un equipo con Linux, macOS o Windows que admita la virtualización por hardware                                                                                                                                                                                                          |
| SandRun        | Sí               | A través de OwnSand        | Una organización de OwnSand con al menos un dispositivo. Los trabajos de GitHub Actions también requieren una organización de GitHub y [servicios vinculados](/es/guide/accounts-billing#set-up-billing).                                                                               |
| SandCrew       | Sí               | A través de OwnSand        | Una credencial del proveedor, además de un perfil de sesión de desarrollo de SandRun autorizado o un sandbox de OwnSand (a través de la CLI o MCP)                                                                                                                                      |
| SandFlow       | Sí               | A través de OwnSand        | [Servicios vinculados](/es/guide/accounts-billing#set-up-billing), un perfil de ejecutor de Linux (con el entorno de ejecución de JavaScript SJE en la imagen de Linux para flujos de trabajo de TypeScript) o OwnSand directamente, y SandCrew configurado para el trabajo con agentes |
| DeliDev        | Sí               | Según el producto          | Un instalador de la aplicación de escritorio y acceso a los productos que utilice                                                                                                                                                                                                       |
| Lino           | Sí               | Para tareas de IA          | Una compilación de Lino. La configuración de un equipo para tareas de IA requiere la facturación de OwnSand.                                                                                                                                                                            |
| BYOA           | No               | No                         | Un agente de programación instalado. Para crear una aplicación también se necesitan Rust, Node.js y Tauri 3.                                                                                                                                                                            |

Una cuenta de facturación requiere una suscripción que cuesta 10 USD al mes. En [Cuentas y facturación](/es/guide/accounts-billing) se describe la cuenta de facturación y en [Precios y uso](/es/guide/accounts-billing/prices) se indican los precios.

Si utiliza Gateway autoalojado o BYOA, vaya directamente a la guía del producto. Para los productos alojados, consulte [Acceso a Delino Console](/es/guide/getting-started/console). Siga los pasos de facturación solo si su organización utiliza OwnSand, SandRun, SandFlow o la inferencia alojada de Gateway Cloud.

## Iniciar sesión {#sign-in}

Inicie sesión en [Delino Console](https://console.delino.io). Delino crea automáticamente su organización personal.

Una vez que inicie sesión, la consola abrirá su organización personal. Consulte [Cuenta de Delino](/es/guide/accounts-billing/account) para conocer los métodos de inicio de sesión.

## Crear una organización o unirse a una {#organization}

Cada organización tiene una única lista de miembros para todos los productos. OwnSand gestiona los dispositivos y los sandboxes. SandRun gestiona los perfiles de ejecutor y las integraciones. Los enlaces a los productos abren su organización personal. Para trabajar con un equipo, seleccione primero la organización del equipo en Delino Console y, a continuación, abra el producto desde allí.

- Para crear una organización de equipo, seleccione **Crear organización** e introduzca un nombre y una URL. Usted pasará a ser el propietario.
- En **Configuración** → **Miembros**, el propietario o un administrador de la organización del equipo introduce la dirección de correo electrónico del miembro y comparte el enlace de invitación. El destinatario debe iniciar sesión con esa dirección de correo electrónico principal verificada y aceptar la invitación en un plazo de 7 días.
- El propietario tiene acceso de administrador a todos los productos. Para los demás miembros, incluidos los administradores de la organización, el propietario concede acceso a cada producto en **Configuración** → **Permisos**.

Una organización de OwnSand necesita una cuenta de facturación desde el principio. Sin ella, OwnSand rechaza los nuevos dispositivos, sandboxes e instantáneas. Para configurarla:

1. En [Delino Accounts](https://accounts.delino.io), cree una cuenta de facturación e inicie la suscripción.
2. En Delino Accounts, abra **Organizaciones** en la cuenta de facturación. Introduzca el slug de la organización y seleccione **Vincular servicios**.

Consulte [Cuentas y facturación](/es/guide/accounts-billing#set-up-billing) para ver el procedimiento completo.

## Instalar las herramientas de línea de comandos

Puede realizar la mayoría de las tareas en Delino Console. Descargue estas herramientas cuando las necesite.

- **Agente de dispositivo de OwnSand:** En cada equipo que ejecute sandboxes.
- **[Delino CLI](/es/guide/getting-started/cli):** Para scripts, transferencias de archivos, sesiones de desarrollo, sesiones de SandCrew, flujos de trabajo de SandFlow y el servidor MCP de Delino.
- **Delino Gateway:** En el servidor que ejecute la puerta de enlace.

En [Descargas](/es/guide/getting-started/downloads) se enumeran los archivos y se explica cómo verificarlos, instalarlos, actualizarlos y eliminarlos.

## Continuar con un producto

1. **OwnSand:** [Añadir un dispositivo y crear un sandbox](/es/guide/ownsand).
2. **SandRun:** [Crear un perfil de ejecutor](/es/guide/sandrun).
3. **Delino Gateway:** [Iniciar la puerta de enlace y enviar una solicitud de prueba](/es/guide/gateway).
4. **BYOA:** [Crear una pequeña aplicación que ejecute un agente](/es/guide/byoa/quickstart).
5. **SandCrew:** [Autorizar un perfil y conectar un agente de programación](/es/guide/sandcrew/setup).
6. **SandFlow:** [Ejecutar un flujo de trabajo](/es/guide/sandflow).
7. **DeliDev:** [Instalar la aplicación de escritorio](/es/guide/delidev/installation).
8. **Lino:** [Guardar su primera nota](/es/guide/lino).
9. **Gateway Cloud:** [Configurar la inferencia alojada o el modo híbrido](/es/guide/gateway/cloud).

## Obtener ayuda {#get-help}

Para informar de un problema, [abra una incidencia en GitHub](https://github.com/delinoio/mono/issues/new). Las incidencias de GitHub son públicas. Incluya la siguiente información:

- El producto y su versión, o el nombre de la consola.
- El sistema operativo y la arquitectura del procesador, si utiliza una herramienta de línea de comandos o un agente.
- Los pasos, el resultado esperado y el resultado obtenido.
- El mensaje de error completo.

No incluya claves de API, tokens, enlaces de invitación, facturas ni otros datos privados.

No abra una incidencia pública para informar de un problema de seguridad. En su lugar, [envíe un informe privado en GitHub](https://github.com/delinoio/mono/security/advisories/new).
