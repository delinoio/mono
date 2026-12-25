# Introducción

Delino crea herramientas para desarrolladores destinadas a equipos que ejecutan cargas de trabajo de IA, sandboxes y trabajos de CI en hardware propio.

## Productos

| Producto                            | Finalidad                                                                                                                                           |
| ----------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/es/guide/gateway) | Ofrece a las aplicaciones un único endpoint para tus proveedores de modelos. Tú gestionas las rutas, las claves y los presupuestos.                 |
| [OwnSand](/es/guide/ownsand)        | Convierte tus dispositivos Linux, macOS y Windows en una nube privada de sandboxes.                                                                 |
| [SandRun](/es/guide/sandrun)        | Ejecuta trabajos de GitHub Actions, sesiones de agentes de programación y sesiones de desarrollo en los dispositivos de tu organización de OwnSand. |

## Cómo funcionan juntos los productos

- Delino Gateway funciona por sí solo. Lo alojas tú y no necesita una cuenta de Delino.
- OwnSand ejecuta cada sandbox como una máquina virtual en uno de tus dispositivos. Delino aloja el plano de control, que selecciona un dispositivo y gestiona el acceso.
- SandRun utiliza OwnSand. Mantiene una única cola para todo su trabajo, de modo que un trabajo de CI y una sesión de agente pueden usar los mismos dispositivos.

## Dónde permanecen tus datos

- Un Delino Gateway autoalojado guarda su base de datos, las identidades y las credenciales de los proveedores en tu instalación.
- Los discos de los sandboxes y los snapshots locales permanecen en tus dispositivos. Un snapshot sale de un dispositivo solo cuando lo exportas.
- OwnSand envía la salida de los comandos y el contenido de los archivos directamente entre tu ordenador y el dispositivo cuando la red lo permite. En caso contrario, un relay de Delino los reenvía y no los almacena.

## Código fuente y licencias

El código fuente está en el repositorio [delinoio/mono](https://github.com/delinoio/mono). Delino Gateway, las herramientas de línea de comandos y los SDK usan la Apache License 2.0. Los servidores alojados, el agente de dispositivo de OwnSand y su asistente para el sistema invitado usan la Functional Source License (`FSL-1.1-ALv2`).

## Siguiente paso

Ve a [Primeros pasos](/es/guide/getting-started) para elegir un producto.
