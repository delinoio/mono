# Cuentas y facturación

Utilice una sola cuenta de Delino para todos los servicios alojados de Delino y gestione las cuentas de facturación, el crédito y las facturas en [Delino Accounts](https://accounts.delino.io). Actualmente, OwnSand es el único servicio que cobra por el uso.

## Conceptos

- Una sola cuenta de Delino le identifica en [Delino Console](https://console.delino.io) y [Delino Accounts](https://accounts.delino.io).
- Cada organización tiene una lista de miembros común a todos los productos. OwnSand gestiona los dispositivos y los sandboxes. SandRun gestiona los perfiles de ejecutor y las integraciones.
- Una **cuenta de facturación** contiene créditos prepagados (1 USD equivale a 1000 créditos) y tiene sus propios miembros. Cubre los gastos de las organizaciones de OwnSand vinculadas a ella.
- El **crédito** es dinero que se paga por adelantado. El uso de las organizaciones vinculadas reduce el crédito disponible.

Cada cuenta de facturación tiene sus propios miembros y roles, independientes de los de las organizaciones. Los miembros de su equipo solo pueden ver la cuenta de facturación si usted los invita a ella.

Una cuenta de facturación puede cubrir los gastos de varias organizaciones, pero cada organización puede tener como máximo una cuenta de facturación.

## Qué servicios tienen coste

| Producto                    | Cargos de Delino                                                                                                                                      |
| --------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                     | Tráfico de retransmisión, almacenamiento de instantáneas exportadas y llamadas a la API. Consulte [Precios y uso](/es/guide/accounts-billing/prices). |
| SandRun                     | Ninguno en esta versión. OwnSand aplica sus tarifas habituales a los sandboxes y las llamadas a la API de SandRun.                                    |
| SandCrew y SandFlow         | El trabajo en sus dispositivos se contabiliza como uso de OwnSand. El trabajo de los agentes también puede generar cargos de su proveedor de modelos. |
| Gateway Cloud               | Delino no cobra durante la [versión preliminar](/es/guide/gateway/cloud). Usted paga directamente a los proveedores.                                  |
| Delino Gateway, autoalojado | Ninguno. No necesita una cuenta de facturación.                                                                                                       |

[DeliDev](/es/guide/delidev) utiliza los servicios de la organización seleccionada. La [configuración del equipo de Lino](/es/guide/lino/computer) también utiliza OwnSand. Compruebe la organización antes de empezar a trabajar. No necesita una cuenta de facturación distinta para cada aplicación.

Cada cuenta de facturación requiere una suscripción de 10 USD al mes. Cada pago añade hasta 10 000 créditos, por lo que puede gastar el importe de la suscripción en el uso de los servicios. No hay un plan gratuito ni un periodo de prueba.

Los precios no incluyen impuestos. Polar es el vendedor oficial. Procesa los pagos, añade los impuestos y emite las facturas.

## Configurar la facturación {#set-up-billing}

Necesita una cuenta de Delino. Para vincular una organización, debe ser el propietario de la organización de OwnSand y propietario o administrador de la cuenta de facturación.

1. Inicie sesión en [Delino Accounts](https://accounts.delino.io) y abra **Facturación**.
2. Seleccione **Crear cuenta de facturación**, introduzca un nombre y seleccione **Crear**. Se abrirá la página de la nueva cuenta de facturación y usted será su propietario.
3. En **Resumen**, seleccione **Iniciar suscripción**. Complete el pago en la página de pago de Polar.
4. Espere hasta que la suscripción muestre el estado **Activa**. La página se actualiza cuando Polar confirma el pago. El crédito aparece en **Saldo**, a veces poco después de que cambie el estado.
5. En la [consola de OwnSand](https://console.delino.io/products/ownsand), abra la organización, luego **Configuración** y, a continuación, **Facturación y uso**. Los enlaces a los productos abren su organización personal. Para trabajar con un equipo, seleccione primero la organización del equipo en Delino Console y abra el producto desde allí.
6. Seleccione **Vincular una cuenta de facturación**, elija la cuenta de facturación y seleccione **Vincular**.

Ahora, en **Facturación y uso** se muestran el estado **Activa**, el nombre de la cuenta de facturación y el saldo. En Delino Accounts, la organización aparece en **Organizaciones**.

Si en la organización aparece el mensaje **Esta organización está bloqueada**, la cuenta de facturación no tiene una suscripción activa o no dispone de crédito. Consulte [Cuando se agota el crédito](/es/guide/accounts-billing/non-payment).

## Cambiar o eliminar la vinculación

Una organización que ya está vinculada no se puede vincular a otra cuenta de facturación. Para cambiar la cuenta de facturación:

1. En la consola de OwnSand, abra **Configuración** y, a continuación, **Facturación y uso**.
2. Seleccione **Desvincular cuenta de facturación** y confirme. OwnSand bloquea la organización de inmediato.
3. Seleccione **Vincular una cuenta de facturación** y elija la nueva cuenta de facturación. Si tiene una suscripción activa y crédito disponible, OwnSand desbloquea la organización.

El uso anterior al cambio sigue registrado en la cuenta de facturación anterior.

Al transferir la propiedad de la organización, también se elimina la vinculación. El nuevo propietario debe vincular una cuenta de facturación propia o una de la que sea administrador.

## Páginas de esta sección

| Tarea                                                                                 | Página                                                                             |
| ------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| Iniciar sesión, cambiar el idioma                                                     | [Cuenta de Delino](/es/guide/accounts-billing/account)                             |
| Invitar a personas, cambiar roles, transferir o eliminar una cuenta de facturación    | [Miembros y roles](/es/guide/accounts-billing/members)                             |
| Iniciar o cancelar la suscripción, añadir crédito, abrir una factura                  | [Suscripción y crédito](/es/guide/accounts-billing/credit)                         |
| Estimar un coste, consultar el uso mensual                                            | [Precios y uso](/es/guide/accounts-billing/prices)                                 |
| Saber qué deja de funcionar cuando se agota el crédito y cómo restablecer el servicio | [Cuando se agota el crédito](/es/guide/accounts-billing/non-payment)               |
| Identificar la causa de un mensaje de error                                           | [Solución de problemas de facturación](/es/guide/accounts-billing/troubleshooting) |
