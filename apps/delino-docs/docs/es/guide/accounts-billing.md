# Cuentas y facturación

Usas una sola cuenta de Delino para todos los servicios alojados de Delino. Gestionas las cuentas de facturación, el crédito y las facturas en [Delino Accounts](https://accounts.delino.io).

## Cuentas de facturación

Una cuenta de facturación contiene crédito prepago en dólares estadounidenses. Puede pagar más de una organización, y cada organización tiene como máximo una cuenta de facturación.

- **Suscripción:** Los servicios necesitan una suscripción activa de $10 al mes. Cada pago añade hasta $10 de crédito.
- **Recargas:** Puedes añadir entre $25 y $10,000 cada vez. También puedes activar la recarga automática.
- **Caducidad:** El crédito caduca 12 meses después de la compra. El uso de OwnSand consume primero el crédito que caduca antes.
- **Impuestos:** Los precios no incluyen impuestos. Paddle procesa los pagos y añade los impuestos.

Un propietario o administrador de la cuenta de facturación puede invitar a otras personas por correo electrónico.

## Configurar la facturación

1. Inicia sesión en [Delino Accounts](https://accounts.delino.io) y selecciona **Crear cuenta de facturación**.
2. Abre la cuenta de facturación e inicia la suscripción.
3. En la [consola de OwnSand](https://ownsand.delino.io), abre **Configuración** y después **Facturación y uso**. Vincula la cuenta de facturación. Debes ser el propietario de la organización y propietario o administrador de la cuenta de facturación.

## Precios de OwnSand

| Uso                                                                                                  | Precio                       |
| ---------------------------------------------------------------------------------------------------- | ---------------------------- |
| Datos que envía el relay de Delino                                                                   | $0.09 por GiB                |
| Almacenamiento de snapshots exportados                                                               | $0.03 por GiB al mes         |
| Llamadas a la API que inician un comando, leen o escriben un archivo, o crean o modifican un recurso | $4.50 por millón de llamadas |
| Llamadas a la API que solo obtienen o enumeran recursos, como dispositivos y sandboxes               | $0.36 por millón de llamadas |

OwnSand no cobra por los dispositivos, los miembros ni el tiempo de ejecución de los sandboxes. No hay nivel gratuito ni periodo de prueba. Los datos que van directamente entre tu ordenador y un dispositivo no usan el relay.

SandRun no te cobra en esta versión. Un Delino Gateway autoalojado no necesita una cuenta de facturación.

## Cuando se agota el crédito

Una organización necesita una cuenta de facturación vinculada, una suscripción activa y un saldo superior a $0.

1. Si falta alguno de estos elementos, OwnSand rechaza de inmediato los nuevos sandboxes, snapshots, plantillas y dispositivos. Los sandboxes en ejecución continúan.
2. Después de 3 días, OwnSand pausa los sandboxes en ejecución. También rechaza los comandos y las transferencias de archivos.
3. Cuando el saldo y la suscripción vuelven a ser correctos, OwnSand elimina las restricciones. Reanuda los sandboxes que había pausado.

Para comprobar el estado, ejecuta `ownsand billing status` o abre **Facturación y uso** en la consola.
