---
title: Privacidad y hardware
description: Dónde se guardan sus datos en Lino y las herramientas para desarrolladores de Delino, y cómo Delino separa los permisos del control del hardware.
sidebar: false
outline: false
---

# Privacidad y límites de acceso al hardware

El software de Delino se ha diseñado siguiendo una regla sencilla: mantener la ejecución de sus tareas y sus datos confidenciales en equipos que usted controla y dejar explícitos todos los límites de los permisos.

## Dónde se guardan sus datos

| Datos                                                               | Dónde se guardan                                                                                                                                                                                                          |
| ------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Notas, enlaces y archivos guardados en Lino y documentos generados  | Se almacenan en la cuenta con la que ha iniciado sesión y solo el propietario puede acceder a ellos. Al eliminar un recuerdo, se eliminan su contenido, sus notas, sus inferencias y sus enlaces en una sola transacción. |
| Ejecución de tareas de Lino en segundo plano                        | Las tareas se ejecutan en un entorno aislado temporal de solo lectura en su dispositivo OwnSand. Los entornos aislados no tienen acceso a su escritorio ni a otros archivos locales.                                      |
| Discos de los entornos aislados de OwnSand e instantáneas locales   | Permanecen en el dispositivo que ejecuta el entorno aislado. Una instantánea solo sale de su dispositivo si usted la exporta explícitamente.                                                                              |
| Salida de comandos y transferencias de archivos del entorno aislado | Se envían directamente entre su equipo y su dispositivo cuando la red lo permite; de lo contrario, un servidor de retransmisión de Delino los reenvía sin almacenarlos.                                                   |
| Base de datos, claves y registros de Delino Gateway autoalojado     | Permanecen íntegramente en su propia instalación de Delino Gateway.                                                                                                                                                       |
| Instrucciones y sesiones de los agentes BYOA                        | Permanecen en el equipo del usuario y en los sistemas del proveedor del modelo del propio agente. Delino no recibe nada.                                                                                                  |
| Cuentas de facturación, crédito y facturas                          | Se gestionan en [Delino Accounts](https://accounts.delino.io). Polar procesa los pagos y conserva los datos de pago.                                                                                                      |

## Límites explícitos en Lino

- **Guardar nunca activa tareas ocultas:** Al guardar una nota, un archivo o un enlace, se almacena el original sin acceder a la URL ni iniciar una tarea de IA.
- **Solo lectura por diseño:** Lino ejecuta los turnos del modelo en un entorno aislado de solo lectura. No puede controlar su escritorio, modificar sus aplicaciones locales, realizar compras ni enviar mensajes externos en su nombre.
- **El origen de la información siempre está visible:** Los archivos originales, sus notas personales y las interpretaciones de Lino se almacenan por separado, y los informes incluyen enlaces a las fuentes en las que se basan.
- **Sin eliminaciones locales sin previo aviso:** Al desinstalar Lino Desktop, el servicio OwnSand existente se mantiene intacto de forma predeterminada. Antes de eliminar OwnSand, siempre se muestran los datos locales que se verán afectados.

## Seguridad y transparencia

- La documentación pública de todos los servicios alojados y autoalojados para desarrolladores está disponible en [Delino Docs](https://docs.delino.io).
- El código fuente y las sumas de verificación de las versiones (`SHA256SUMS`) se publican en [GitHub](https://github.com/delinoio/mono).

Obtenga más información [sobre Delino](/es/about), explore [Lino](/es/lino) o consulte las [herramientas para desarrolladores](/es/developers).
