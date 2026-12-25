# Primeros pasos

Selecciona el producto adecuado para tu tarea, prepara tu cuenta y tu hardware y, a continuación, sigue la guía del producto.

## Selecciona un producto

| Tarea                                                                                     | Producto                                                                    |
| ----------------------------------------------------------------------------------------- | --------------------------------------------------------------------------- |
| Enviar solicitudes a modelos a través de un único punto de conexión                       | [Delino Gateway](/es/guide/gateway)                                         |
| Crear entornos aislados en tus dispositivos                                               | [OwnSand](/es/guide/ownsand)                                                |
| Ejecutar trabajos de CI, agentes de programación o sesiones de desarrollo en dispositivos | Primero [OwnSand](/es/guide/ownsand) y después [SandRun](/es/guide/sandrun) |
| Añadir un agente de programación a una aplicación de escritorio                           | [BYOA](/es/guide/byoa)                                                      |

## Comprueba los requisitos

| Producto       | Cuenta de Delino | Cuenta de facturación | Otros requisitos                                                                                                                  |
| -------------- | ---------------- | --------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | No               | No                    | Un servidor Linux y una base de datos PostgreSQL                                                                                  |
| OwnSand        | Sí               | Sí                    | Un equipo con Linux, macOS o Windows que admita la virtualización por hardware                                                    |
| SandRun        | Sí               | A través de OwnSand   | Una organización de OwnSand con al menos un dispositivo. Para los trabajos de GitHub Actions, también una organización de GitHub. |
| BYOA           | No               | No                    | Un agente de programación instalado. Para una aplicación, Rust, Node.js y Tauri 3                                                 |

Una cuenta de facturación requiere una suscripción de 10 $ al mes. En [Cuentas y facturación](/es/guide/accounts-billing) se describe la cuenta de facturación y en [Precios y uso](/es/guide/accounts-billing/prices) se indican los precios.

Si has seleccionado Delino Gateway o BYOA, ve ahora a la [guía de Delino Gateway](/es/guide/gateway) o a la [guía de BYOA](/es/guide/byoa). Las siguientes secciones se aplican a OwnSand y SandRun.

## Inicia sesión {#sign-in}

1. Abre la [consola de OwnSand](https://ownsand.delino.io) o la [consola de SandRun](https://sandrun.delino.io).
2. Si no se abre la página de inicio de sesión, selecciona **Iniciar sesión con Delino**.
3. Inicia sesión o crea una cuenta. La misma cuenta funciona en ambas consolas y en [Delino Accounts](https://accounts.delino.io).

Una vez que inicies sesión, la consola mostrará tus organizaciones. Consulta [Cuenta de Delino](/es/guide/accounts-billing/account) para conocer los métodos de inicio de sesión.

## Crea una organización o únete a una {#organization}

Una organización agrupa los dispositivos o los ejecutores y sus miembros. OwnSand y SandRun tienen organizaciones y listas de miembros independientes.

- **Para crear una organización:** selecciona **Crear organización** e introduce un nombre. Pasarás a ser el propietario de la organización.
- **Para unirte a una organización:** abre el enlace de invitación que te haya enviado un administrador y acepta la invitación. También puedes pegar el enlace en la lista de organizaciones de la consola.

En OwnSand, la organización necesita una cuenta de facturación desde el primer momento. Sin ella, OwnSand rechaza los nuevos dispositivos, entornos aislados e instantáneas. Para configurarla:

1. En [Delino Accounts](https://accounts.delino.io), crea una cuenta de facturación e inicia la suscripción.
2. En la consola de OwnSand, abre **Configuración** y, a continuación, **Facturación y uso**. Selecciona **Vincular una cuenta de facturación**.

En [Cuentas y facturación](/es/guide/accounts-billing#set-up-billing) se detalla el procedimiento completo.

## Instala las herramientas de línea de comandos

Las consolas permiten realizar la mayoría de las tareas sin herramientas de línea de comandos. Necesitas descargar software en los siguientes casos:

- **Agente de dispositivo de OwnSand:** en cada equipo que ejecute entornos aislados.
- **CLI de OwnSand y CLI de SandRun:** para scripts, transferencias de archivos, sesiones de desarrollo y el servidor MCP de SandRun.
- **Delino Gateway:** en el servidor que ejecuta la puerta de enlace.

En [Descargas](/es/guide/getting-started/downloads) se enumeran los archivos y se indican los pasos para verificarlos, instalarlos, actualizarlos y eliminarlos.

## Continúa con un producto

1. **OwnSand:** [Añade un dispositivo y crea un entorno aislado](/es/guide/ownsand).
2. **SandRun:** [Vincula OwnSand y crea un perfil de ejecutor](/es/guide/sandrun).
3. **Delino Gateway:** [Inicia la puerta de enlace y envía una solicitud de prueba](/es/guide/gateway).
4. **BYOA:** [Crea una pequeña aplicación que ejecute un agente](/es/guide/byoa/quickstart).

## Obtén ayuda {#get-help}

Para informar de un problema, [abre una incidencia en GitHub](https://github.com/delinoio/mono/issues/new). Las incidencias de GitHub son públicas. Incluye la siguiente información:

- El producto y su versión o el nombre de la consola.
- El sistema operativo y la arquitectura del procesador, si utilizas una herramienta de línea de comandos o un agente.
- Los pasos que seguiste, el resultado esperado y el resultado obtenido.
- El mensaje de error completo.

No incluyas claves de API, tokens, enlaces de invitación, facturas ni otros datos privados.

No abras una incidencia pública para informar de un problema de seguridad. En su lugar, [envía un informe privado en GitHub](https://github.com/delinoio/mono/security/advisories/new).
