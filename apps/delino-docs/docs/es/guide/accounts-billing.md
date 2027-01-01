# Cuentas y facturación

Utilice una sola cuenta de Delino para todos los servicios alojados de Delino y gestione las cuentas de facturación, el crédito y las facturas en [Delino Accounts](https://accounts.delino.io).

## Conceptos

- Una sola cuenta de Delino le identifica en [Delino Console](https://console.delino.io) y [Delino Accounts](https://accounts.delino.io).
- Cada organización tiene una lista de miembros común a todos los productos. OwnSand gestiona los dispositivos y los sandboxes. SandRun gestiona los perfiles de ejecutor y las integraciones.
- Una **cuenta de facturación** contiene créditos de prepago (por 1 USD se obtienen 1.000 créditos) y tiene sus propios miembros. Cubre los gastos de las organizaciones que vincule a ella.
- El **crédito** es dinero que se paga por adelantado. El uso de las organizaciones vinculadas reduce el crédito disponible.

Cada cuenta de facturación tiene sus propios miembros y roles, independientes de los de las organizaciones. Los miembros de su equipo solo pueden ver la cuenta de facturación si usted los invita a ella.

Una cuenta de facturación puede pagar los gastos de varias organizaciones. Cada organización vincula OwnSand, SandRun, SandFlow y Gateway Cloud a una sola cuenta.

## Qué servicios tienen coste

| Producto                             | Cargos de Delino                                                                                                                                                                                                                                  |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                              | Tráfico de retransmisión, almacenamiento de instantáneas exportadas y llamadas a la API. Consulte [Precios y uso](/es/guide/accounts-billing/prices).                                                                                             |
| SandRun                              | 5 créditos por cada trabajo de CI que se inicie en un ejecutor de SandRun. OwnSand se cobra por separado.                                                                                                                                         |
| SandCrew y SandFlow                  | 1 crédito por cada paso completado correctamente en SandFlow de comando, agente, mensaje de seguimiento, aprovisionamiento de sandbox, ejecución en sandbox o instantánea. También pueden aplicarse cargos de OwnSand y del proveedor de modelos. |
| Gateway Cloud                        | 0,1 créditos por cada [solicitud a un modelo](/es/guide/gateway/cloud) que se complete correctamente. Usted paga directamente a los proveedores.                                                                                                  |
| Historial de ejecuciones de SandFlow | 30 créditos por GiB al mes por las ejecuciones correctas y canceladas que se archiven en R2.                                                                                                                                                      |
| Delino Gateway, autoalojado          | Ninguno. No necesita una cuenta de facturación.                                                                                                                                                                                                   |

[DeliDev](/es/guide/delidev) utiliza los servicios de la organización seleccionada. La [configuración del equipo de Lino](/es/guide/lino/computer) también utiliza OwnSand. Compruebe la organización antes de empezar a trabajar. No necesita una cuenta de facturación distinta para cada aplicación.

Cada cuenta de facturación requiere una suscripción de 10 USD al mes. Cada pago añade hasta 10 000 créditos, por lo que puede gastar el importe de la suscripción en el uso de los servicios. No hay un plan gratuito ni un periodo de prueba.

Los precios no incluyen impuestos. Paddle es el vendedor oficial. Procesa los pagos, añade los impuestos y emite las facturas.

## Configurar la facturación {#set-up-billing}

Necesita una cuenta de Delino. Para vincular una organización, debe ser propietario de la organización y propietario o administrador de la cuenta de facturación.

1. Inicie sesión en [Delino Accounts](https://accounts.delino.io) y abra **Facturación**.
2. Seleccione **Crear cuenta de facturación**, introduzca un nombre y seleccione **Crear**. Se abrirá la página de la nueva cuenta de facturación y usted será su propietario.
3. En **Resumen**, seleccione **Iniciar suscripción**. Complete el pago en la página de pago de Paddle.
4. Espere hasta que la suscripción muestre el estado **Activa**. La página se actualiza cuando Paddle confirma el pago. El crédito aparece en **Saldo**, a veces poco después de que cambie el estado.
5. Para OwnSand, SandRun, SandFlow y Gateway Cloud, abra **Organizaciones** en la cuenta de facturación. Introduzca el slug de la organización y seleccione **Vincular servicios**. Esta acción vincula los cuatro servicios a la vez. Para iniciar nuevas tareas de pago, se necesita una suscripción activa y crédito disponible.

Si solo hay algunos servicios vinculados, repita el paso 5 para añadir los demás. Si otra cuenta paga un servicio, pida primero a su propietario o administrador que lo desvincule.

En la [consola de OwnSand](https://console.delino.io/products/ownsand), abra la organización, luego **Configuración** y, a continuación, **Facturación y uso**. Los enlaces a los productos abren su organización personal. Para trabajar con un equipo, seleccione primero la organización del equipo en Delino Console y abra el producto desde allí.

Ahora, en **Facturación y uso** se muestran el estado **Activa**, el nombre de la cuenta de facturación y el saldo. En Delino Accounts, la organización aparece en **Organizaciones**.

Si en la organización aparece el mensaje **Esta organización está bloqueada**, la cuenta de facturación no tiene una suscripción activa o no dispone de crédito. Consulte [Cuando se agota el crédito](/es/guide/accounts-billing/non-payment).

## Cambiar o eliminar la vinculación {#change-link}

Para OwnSand, SandRun, SandFlow y Gateway Cloud, abra **Organizaciones** en Delino Accounts. Introduzca el slug de la organización y seleccione **Desvincular servicios** antes de transferir o eliminar un equipo. Para cambiar la cuenta que cubre los gastos, vincule los servicios desde la nueva cuenta de facturación.

El propietario o un administrador de la cuenta de facturación puede desvincular la organización. Esto elimina todos sus vínculos con esa cuenta.

OwnSand bloquea la organización de inmediato. Si se vuelve a desvincular una cuenta de facturación antes de que pasen 30 días desde la última desvinculación, la organización se suspende de inmediato. En los demás casos, una organización al día con sus pagos dispone de 72 horas antes de la suspensión.

El uso anterior al cambio sigue registrado en la cuenta de facturación anterior.

El nuevo propietario debe vincular una cuenta de facturación propia o una de la que sea administrador.

## Páginas de esta sección

| Tarea                                                                                 | Página                                                                             |
| ------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| Iniciar sesión, cambiar el idioma                                                     | [Cuenta de Delino](/es/guide/accounts-billing/account)                             |
| Invitar a personas, cambiar roles, transferir o eliminar una cuenta de facturación    | [Miembros y roles](/es/guide/accounts-billing/members)                             |
| Iniciar o cancelar la suscripción, añadir crédito, abrir una factura                  | [Suscripción y crédito](/es/guide/accounts-billing/credit)                         |
| Estimar un coste, consultar el uso mensual                                            | [Precios y uso](/es/guide/accounts-billing/prices)                                 |
| Saber qué deja de funcionar cuando se agota el crédito y cómo restablecer el servicio | [Cuando se agota el crédito](/es/guide/accounts-billing/non-payment)               |
| Identificar la causa de un mensaje de error                                           | [Solución de problemas de facturación](/es/guide/accounts-billing/troubleshooting) |
