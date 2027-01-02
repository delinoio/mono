---
title: Privacidad y hardware
description: Dónde se almacenan sus datos en Lino y las herramientas para desarrolladores de Delino, y cómo Delino separa los permisos del control del hardware.
sidebar: false
outline: false
---

# Privacidad y límites de acceso al hardware

Al ejecutar un sandbox en su equipo, el disco del sandbox se mantiene en el almacenamiento local. Esto no significa que todos los registros permanezcan en ese equipo. Los servicios de Delino almacenan la información necesaria para coordinar su trabajo y los proveedores de modelos procesan las solicitudes que usted les envía.

## Dónde se almacenan sus datos

| Datos                                                                       | Dónde se almacenan                                                                                                                                                                                                                                                                                                                                                                                             |
| --------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Notas, enlaces y archivos guardados en Lino y documentos generados          | Los originales y los documentos generados se conservan en el almacenamiento alojado de Delino, en la cuenta con la que ha iniciado sesión, y solo esa cuenta puede acceder a ellos. Al eliminar un recuerdo, se eliminan su contenido, sus notas, sus inferencias y sus enlaces a la vez.                                                                                                                      |
| Conversaciones, tareas y estado del asistente de Lino                       | El estado del asistente se conserva en el almacenamiento alojado de Delino. El proveedor de modelos que usted seleccione procesa las interacciones de Lino con el modelo. Según la interacción, esto incluye sus mensajes, resúmenes recientes de conversaciones y tareas, y metadatos, extractos de texto y texto extraído (como la transcripción de una captura de pantalla) del material que haya guardado. |
| Ejecución de tareas en segundo plano de Lino                                | Las tareas se ejecutan dentro de un sandbox temporal de solo lectura en su dispositivo OwnSand. Los sandboxes no tienen acceso a su escritorio ni a otros archivos locales.                                                                                                                                                                                                                                    |
| Discos de los sandboxes e instantáneas locales de OwnSand                   | Permanecen en el dispositivo que ejecuta el sandbox. Una instantánea solo sale de su dispositivo si usted la exporta explícitamente.                                                                                                                                                                                                                                                                           |
| Salida de comandos y transferencias de archivos de los sandboxes de OwnSand | Se transmiten directamente entre su equipo y su dispositivo cuando la red lo permite; de lo contrario, un servidor de retransmisión de Delino reenvía los datos sin almacenarlos.                                                                                                                                                                                                                              |
| Trabajos y sesiones de desarrollo de SandRun                                | SandRun gestiona la cola y el estado de las sesiones. El trabajo se ejecuta en máquinas virtuales en sus dispositivos OwnSand.                                                                                                                                                                                                                                                                                 |
| Conversaciones con agentes de SandCrew                                      | SandCrew almacena la transcripción de la sesión. El agente se ejecuta en un sandbox y envía solicitudes al proveedor de modelos seleccionado.                                                                                                                                                                                                                                                                  |
| Flujos de trabajo de SandFlow                                               | SandFlow almacena las definiciones de los flujos de trabajo, los activadores, las revisiones de la memoria y el historial de ejecuciones, incluidas las aprobaciones y los resultados de los pasos.                                                                                                                                                                                                            |
| Base de datos, claves y registros de Delino Gateway autoalojado             | Permanecen íntegramente dentro de su propia instalación de Delino Gateway.                                                                                                                                                                                                                                                                                                                                     |
| Gateway Cloud                                                               | El servicio alojado almacena la configuración del espacio de trabajo, las credenciales cifradas de los proveedores, los metadatos de las solicitudes, los registros de uso y los registros de auditoría.                                                                                                                                                                                                       |
| Prompts y sesiones de agentes de BYOA                                       | Permanecen en el equipo del usuario y en los sistemas del proveedor de modelos del propio agente. Delino no recibe nada.                                                                                                                                                                                                                                                                                       |
| Cuentas de facturación, crédito y facturas                                  | Se gestionan en [Delino Accounts](https://accounts.delino.io). Paddle procesa los pagos y conserva los datos de pago.                                                                                                                                                                                                                                                                                          |

## Acceso a los distintos productos

[Delino Accounts](https://accounts.delino.io) gestiona la pertenencia a las organizaciones y los roles de cada producto. Iniciar sesión en Delino Console o DeliDev no le da acceso a todos los productos. La Delino CLI utiliza una clave de API distinta para cada servicio. Cada servicio comprueba sus permisos antes de devolver datos.

## Límites explícitos en Lino

- **Guardar nunca activa tareas ocultas:** Al guardar una nota, un archivo o un enlace, se almacena el original sin acceder a la URL ni iniciar una tarea de IA.
- **Solo lectura por diseño:** Lino realiza su trabajo de IA dentro de un sandbox de solo lectura. No puede controlar su escritorio, modificar sus aplicaciones locales, realizar compras ni enviar mensajes externos en su nombre.
- **La procedencia siempre está visible:** Los archivos originales, sus notas personales y las interpretaciones de Lino se almacenan por separado, y los informes incluyen enlaces a las fuentes en las que se basan.
- **No se eliminan datos locales sin previo aviso:** Al desinstalar Lino Desktop, el servicio de OwnSand existente se conserva intacto de forma predeterminada. Al eliminar OwnSand, siempre se muestran primero los datos locales afectados.

## Seguridad y transparencia

- [Delino Docs](https://docs.delino.io) ofrece guías públicas de Lino y de las herramientas de Delino para desarrolladores.
- El código fuente y las sumas de comprobación de las versiones (`SHA256SUMS`) se publican en [GitHub](https://github.com/delinoio/mono).
- Para informar de un problema o hacer una consulta, envíe un correo electrónico a [support@delino.io](mailto:support@delino.io).

Obtenga más información [sobre Delino](/es/about), explore [Lino](/es/lino) o consulte las [herramientas para desarrolladores](/es/developers).
