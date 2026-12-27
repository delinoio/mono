# Primeros pasos

Seleccione el producto adecuado para su tarea, prepare su cuenta y su hardware, y después siga la guía de ese producto.

## Seleccione un producto

| Tarea                                                            | Producto                                                                    |
| ---------------------------------------------------------------- | --------------------------------------------------------------------------- |
| Enviar solicitudes a modelos a través de un único endpoint       | [Delino Gateway](/es/guide/gateway)                                         |
| Crear sandboxes aislados en sus dispositivos                     | [OwnSand](/es/guide/ownsand)                                                |
| Ejecutar trabajos de CI o sesiones de desarrollo en dispositivos | Primero [OwnSand](/es/guide/ownsand) y después [SandRun](/es/guide/sandrun) |
| Añadir un agente de programación a una aplicación de escritorio  | [BYOA](/es/guide/byoa)                                                      |

## Compruebe los requisitos

| Producto       | Cuenta de Delino | Cuenta de facturación | Otros requisitos                                                                                                                      |
| -------------- | ---------------- | --------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | No               | No                    | Un servidor Linux y una base de datos PostgreSQL                                                                                      |
| OwnSand        | Sí               | Sí                    | Un equipo con Linux, macOS o Windows que admita la virtualización por hardware                                                        |
| SandRun        | Sí               | A través de OwnSand   | Una organización de OwnSand con al menos un dispositivo. Los trabajos de GitHub Actions también necesitan una organización de GitHub. |
| BYOA           | No               | No                    | Un agente de programación instalado. Para crear una aplicación, también Rust, Node.js y Tauri 3                                       |

Una cuenta de facturación requiere una suscripción de 10 $ al mes. Consulte [Cuentas y facturación](/es/guide/accounts-billing) para saber cómo funciona y [Precios y uso](/es/guide/accounts-billing/prices) para ver los precios.

Si ha seleccionado Delino Gateway o BYOA, vaya ahora a la [guía de Delino Gateway](/es/guide/gateway) o a la [guía de BYOA](/es/guide/byoa). Las siguientes secciones se aplican a OwnSand y SandRun.

## Inicie sesión {#sign-in}

Inicie sesión en [Delino Console](https://console.delino.io). Su organización personal se crea automáticamente.

Una vez que inicie sesión, la consola mostrará sus organizaciones. Consulte [Cuenta de Delino](/es/guide/accounts-billing/account) para conocer los métodos de inicio de sesión.

## Cree una organización o únase a una {#organization}

La organización comparte una lista de miembros entre productos. OwnSand gestiona dispositivos y sandboxes. SandRun gestiona perfiles de runner e integraciones. Los enlaces de productos abren su organización personal. Para trabajar en equipo, seleccione primero la organización del equipo en Delino Console y abra el producto desde allí.

- Para un equipo, seleccione **Crear organización** e indique un nombre y una URL. Usted será el propietario.
- En **Configuración** → **Miembros**, el propietario o un administrador del equipo introduce el correo del miembro y comparte el enlace de invitación. El destinatario debe iniciar sesión con ese correo principal verificado y aceptar en 7 días.
- El propietario administra todos los productos. En **Configuración** → **Permisos**, el propietario concede acceso a cada producto a los demás miembros, incluidos los administradores de la organización.

Una organización de OwnSand necesita una cuenta de facturación desde el principio. Sin ella, OwnSand rechaza los nuevos dispositivos, sandboxes e instantáneas. Para prepararla:

1. En [Delino Accounts](https://accounts.delino.io), cree una cuenta de facturación e inicie la suscripción.
2. En la consola de OwnSand, abra **Configuración**, luego **Facturación y uso** y seleccione **Vincular una cuenta de facturación**.

Consulte el procedimiento completo en [Cuentas y facturación](/es/guide/accounts-billing#set-up-billing).

## Instale las herramientas de línea de comandos

Puede realizar la mayoría de las tareas en Delino Console. Descargue estas herramientas cuando las necesite.

- **Agente de dispositivo de OwnSand:** en cada equipo que ejecute sandboxes.
- **CLI de Delino:** para scripts, transferencias de archivos, sesiones de desarrollo y el servidor MCP de SandRun.
- **Delino Gateway:** en el servidor que ejecuta la puerta de enlace.

En [Descargas](/es/guide/getting-started/downloads) encontrará los archivos y los pasos para verificarlos, instalarlos, actualizarlos y eliminarlos.

## Continúe con un producto

1. **OwnSand:** [Añada un dispositivo y cree un sandbox](/es/guide/ownsand).
2. **SandRun:** [Crear un perfil de runner](/es/guide/sandrun).
3. **Delino Gateway:** [Inicie la puerta de enlace y envíe una solicitud de prueba](/es/guide/gateway).
4. **BYOA:** [Cree una pequeña aplicación que ejecute un agente](/es/guide/byoa/quickstart).

## Obtenga ayuda {#get-help}

Para informar de un problema, [abra una incidencia en GitHub](https://github.com/delinoio/mono/issues/new). Las incidencias de GitHub son públicas. Incluya la siguiente información:

- El producto y su versión o el nombre de la consola.
- El sistema operativo y la arquitectura del procesador, si utiliza una herramienta de línea de comandos o un agente.
- Los pasos que siguió, el resultado esperado y el resultado obtenido.
- El mensaje de error completo.

No incluya claves de API, tokens, enlaces de invitación, facturas ni otros datos privados.

No abra una incidencia pública para informar de un problema de seguridad. En su lugar, [envíe un informe privado en GitHub](https://github.com/delinoio/mono/security/advisories/new).
