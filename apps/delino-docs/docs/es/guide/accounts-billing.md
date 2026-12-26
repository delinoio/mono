# Cuentas y facturación

Usas una sola cuenta de Delino para todos los servicios alojados de Delino y gestionas las cuentas de facturación, el crédito y las facturas en [Delino Accounts](https://accounts.delino.io). Actualmente, OwnSand es el único servicio que cobra por el uso.

## Conceptos

- Una **cuenta de Delino** identifica a una persona. Con ella inicias sesión en Delino Accounts, en la consola de OwnSand y en la consola de SandRun.
- Una **organización** pertenece a un solo servicio. Una organización de OwnSand contiene dispositivos y sandboxes. Una organización de SandRun contiene perfiles de ejecutores e integraciones.
- Una **cuenta de facturación** contiene crédito prepago en dólares estadounidenses y tiene sus propios miembros. Paga los costes de las organizaciones de OwnSand vinculadas a ella.
- El **crédito** es el dinero que pagas por adelantado. El uso de las organizaciones vinculadas lo va reduciendo.

Las organizaciones de OwnSand, las de SandRun y las cuentas de facturación tienen cada una sus propios miembros y roles. Un miembro de una organización de OwnSand no puede ver la cuenta de facturación de la organización a menos que también lo invites a la cuenta de facturación.

Una cuenta de facturación puede pagar los costes de varias organizaciones, pero cada organización puede tener como máximo una cuenta de facturación.

## Qué tiene coste

| Producto                    | Cargos de Delino                                                                                                                                      |
| --------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                     | Tráfico de retransmisión, almacenamiento de instantáneas exportadas y llamadas a la API. Consulta [Precios y uso](/es/guide/accounts-billing/prices). |
| SandRun                     | Ninguno en esta versión. OwnSand aplica sus tarifas habituales a los sandboxes y las llamadas a la API de SandRun.                                    |
| Delino Gateway, autoalojado | Ninguno. No necesita una cuenta de facturación.                                                                                                       |

La cuenta de facturación requiere una suscripción de 10 USD al mes. Cada pago añade hasta 10 USD de crédito, por lo que puedes destinar el importe de la suscripción al uso de los servicios. No hay ningún plan gratuito ni periodo de prueba.

Los precios no incluyen impuestos. Polar es el vendedor registrado (Merchant of Record): procesa los pagos, añade los impuestos y emite las facturas.

## Configurar la facturación {#set-up-billing}

Necesitas una cuenta de Delino. Para vincular una organización, debes ser el propietario de la organización de OwnSand y propietario o administrador de la cuenta de facturación.

1. Inicia sesión en [Delino Accounts](https://accounts.delino.io) y abre **Facturación**.
2. Selecciona **Crear cuenta de facturación**, introduce un nombre y selecciona **Crear**. Se abre la página de la nueva cuenta de facturación, de la que eres propietario.
3. En **Resumen**, selecciona **Iniciar suscripción**. Completa el pago en la página de pago de Polar.
4. Espera hasta que la suscripción muestre el estado **Activa**. La página se actualiza cuando Polar confirma el pago. El crédito aparece en **Saldo**, a veces poco después de que se actualice el estado.
5. En la [consola de OwnSand](https://ownsand.delino.io), abre la organización, luego **Configuración** y, a continuación, **Facturación y uso**.
6. Selecciona **Vincular una cuenta de facturación**, elige la cuenta de facturación y selecciona **Vincular**.

Ahora **Facturación y uso** muestra el estado **Activa**, el nombre de la cuenta de facturación y el saldo. En Delino Accounts, la organización aparece en **Organizaciones**.

Si la organización muestra el mensaje **Esta organización está bloqueada**, la cuenta de facturación no tiene una suscripción activa o no tiene crédito. Consulta [Cuando se agota el crédito](/es/guide/accounts-billing/non-payment).

## Cambiar o eliminar la vinculación

Una organización que ya está vinculada a una cuenta de facturación no puede vincularse a otra. Para cambiar de cuenta de facturación:

1. En la consola de OwnSand, abre **Configuración** y, a continuación, **Facturación y uso**.
2. Selecciona **Desvincular cuenta de facturación** y confirma la acción. OwnSand bloquea la organización de inmediato.
3. Selecciona **Vincular una cuenta de facturación** y elige la nueva cuenta de facturación. Si tiene una suscripción activa y crédito, OwnSand desbloquea la organización.

El uso anterior al cambio se queda en la cuenta de facturación anterior.

Transferir la propiedad de la organización también elimina la vinculación. El nuevo propietario debe vincular una cuenta de facturación de la que sea propietario o administrador.

## Páginas de esta sección

| Tarea                                                                              | Página                                                                             |
| ---------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| Iniciar sesión, cambiar el idioma                                                  | [Cuenta de Delino](/es/guide/accounts-billing/account)                             |
| Invitar a personas, cambiar roles, transferir o eliminar una cuenta de facturación | [Miembros y roles](/es/guide/accounts-billing/members)                             |
| Iniciar o cancelar la suscripción, añadir crédito, abrir una factura               | [Suscripción y crédito](/es/guide/accounts-billing/credit)                         |
| Calcular un coste estimado, consultar el uso mensual                               | [Precios y uso](/es/guide/accounts-billing/prices)                                 |
| Saber qué deja de funcionar cuando se agota el crédito y cómo restablecerlo        | [Cuando se agota el crédito](/es/guide/accounts-billing/non-payment)               |
| Identificar la causa de un mensaje de error                                        | [Solución de problemas de facturación](/es/guide/accounts-billing/troubleshooting) |
