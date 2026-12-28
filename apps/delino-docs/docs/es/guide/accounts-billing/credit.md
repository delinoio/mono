# Suscripción y crédito

Una cuenta de facturación paga el uso con crédito prepago. La suscripción mensual añade crédito y usted puede añadir más con recargas. Ambas cosas se gestionan en [Delino Accounts](https://accounts.delino.io) como propietario o administrador de la cuenta de facturación.

| Compra             | Importe                                         | Crédito                             |
| ------------------ | ----------------------------------------------- | ----------------------------------- |
| Suscripción        | $10 al mes                                      | Hasta 10.000 créditos por cada pago |
| Recarga            | De $25 a $10,000, en centavos enteros           | 25.000 – 10.000.000 créditos        |
| Recarga automática | De $25 a $10,000, en centavos enteros, cada vez | 25.000 – 10.000.000 créditos        |

Los impuestos se añaden aparte y no generan créditos. 1 USD antes de impuestos equivale a 1.000 créditos. El saldo y los costes se muestran en créditos exactos con hasta tres decimales.

## Iniciar la suscripción {#start}

1. Abra la cuenta de facturación y, a continuación, **Resumen**.
2. Seleccione **Iniciar suscripción**.
3. Complete el pago en la página de pago de Polar. Polar guarda el método de pago para los próximos pagos y las recargas.

El estado es **Pendiente de pago** hasta que Polar confirma el pago y luego pasa a **Activa**. El crédito puede aparecer poco después del cambio de estado. Si cerró la página de pago antes de pagar, seleccione **Continuar con el pago**.

El crédito que genera un pago de la suscripción equivale al importe que usted pagó, antes de impuestos y después de aplicar los descuentos, hasta un máximo de 10.000 créditos. Un pago con un descuento del 100 % no genera crédito.

| Estado                   | Significado                                                       | Organizaciones vinculadas                   |
| ------------------------ | ----------------------------------------------------------------- | ------------------------------------------- |
| **Sin suscripción**      | Usted no ha iniciado una suscripción.                             | Bloqueadas                                  |
| **Pendiente de pago**    | El primer pago aún no se ha confirmado.                           | Bloqueadas                                  |
| **Activa**               | La suscripción está pagada.                                       | Funcionan si el saldo supera los 0 créditos |
| **Suscripción inactiva** | La suscripción está en pausa o hay un pago de renovación vencido. | Bloqueadas                                  |
| **Cancelada**            | La suscripción ha finalizado. Puede iniciar una nueva.            | Bloqueadas                                  |

## Cancelar o reanudar la suscripción {#cancel}

Para cancelar la suscripción, seleccione **Cancelar suscripción** en **Resumen** y confirme. La suscripción permanece activa hasta el final del período pagado y la página muestra la fecha de finalización. Antes de esa fecha, puede seleccionar **Reanudar suscripción** para mantenerla.

Después de la fecha de finalización, las organizaciones vinculadas quedan bloqueadas, incluso si la cuenta de facturación aún tiene crédito. El crédito permanece en la cuenta de facturación hasta que caduca. Puede volver a utilizarlo cuando inicie una nueva suscripción.

## Añadir crédito con una recarga {#top-up}

Las recargas requieren una suscripción activa y se cobran en el método de pago de la suscripción.

1. En **Resumen**, seleccione **Recargar saldo**.
2. 25.000 – 10.000.000 créditos. Introduzca un múltiplo de 10 créditos. Compruebe el pago antes de impuestos.
3. Seleccione **Recargar** para pagar.

La página confirma que Polar ha aceptado la recarga. El crédito aparece en **Saldo** cuando Polar confirma el pago.

Si la página indica que su banco le pide que confirme el pago, todavía no se ha hecho ningún cargo. Seleccione **Confirmar el pago** y confírmelo en la página de Polar que se abre. Después, el crédito aparece en **Saldo**. El enlace funciona durante una hora. Si deja de funcionar, seleccione **Reintentar recarga** para obtener uno nuevo.

Si se desconoce el resultado del pago, vuelva a abrir **Recargar saldo** y seleccione **Reintentar recarga**. El reintento comprueba la misma recarga y no vuelve a cobrarle. La página ofrece esta opción durante 24 horas y solo mientras usted permanezca en ella. Después, consulte **Facturas** antes de seleccionar **Hacer otra recarga**, porque otra recarga supone un nuevo cargo. A veces un reintento indica que la recarga ya no se puede reintentar. Ese reintento no ha iniciado ningún cargo, pero consulte **Facturas** antes de hacer otra recarga.

## Configurar la recarga automática {#automatic-top-up}

La recarga automática compra crédito cuando el uso deja el saldo bajo. Está desactivada de forma predeterminada.

1. Abra **Configuración** de la cuenta de facturación.
2. Active **Recarga automática** e introduzca estos valores: Introduzca un múltiplo de 10 créditos.

   | Ajuste                               | Límite                                | Efecto                                                                                     |
   | ------------------------------------ | ------------------------------------- | ------------------------------------------------------------------------------------------ |
   | **Umbral (créditos)**                | Al menos 10.000 créditos              | Se inicia una recarga cuando un cargo por uso deja el saldo por debajo de este importe.    |
   | **Importe de la recarga (créditos)** | 25.000 – 10.000.000 créditos          | El crédito que se compra con cada recarga. Se añaden los impuestos.                        |
   | **Límite mensual (créditos)**        | Como mínimo, el importe de la recarga | El máximo para todas las recargas automáticas de un mes natural (UTC), antes de impuestos. |

3. Seleccione **Guardar**.

**Ejemplo:** El umbral es de 20.000 créditos, el importe es de 50.000 créditos y el límite es de 150.000 créditos. Cuando un cargo por uso reduce el saldo de 20.100 créditos a 19.900 créditos, Delino compra 50.000 créditos y el saldo pasa a ser de 69.900 créditos. Esto puede ocurrir tres veces en un mes. Una cuarta recarga superaría el límite, por lo que no se inicia, y el saldo puede bajar a 0 créditos o menos.

- La suscripción y las recargas manuales no cuentan para el límite. **Uso del límite mensual** muestra el importe del mes en curso.
- Solo se realiza una recarga automática a la vez.
- Después de 2 recargas fallidas consecutivas, Delino desactiva la recarga automática y envía un correo electrónico. Corrija el método de pago y vuelva a activarla.

## Caducidad del crédito y orden de uso {#expiry}

El crédito caduca 12 meses después de que usted lo pague. La sección **Crédito** de **Resumen** muestra cada compra con la fecha en que se añadió el crédito, la fecha de caducidad y el importe restante.

- El uso consume primero el crédito que caduca antes.
- Cuando el crédito caduca, la parte no utilizada se descuenta del saldo. El historial del saldo la muestra como **Crédito caducado**.
- Los propietarios y administradores reciben un correo electrónico en los 7 días anteriores a la caducidad del crédito.

**Ejemplo:** Usted recibe 10.000 créditos el 10 de enero y compra 25.000 créditos el 20 de enero. El uso hasta marzo asciende a 18.000 créditos. Primero consume los 10.000 créditos del 10 de enero y luego 8000 créditos del 20 de enero. Los 17.000 créditos restantes caducan el 20 de enero del año siguiente.

El saldo también puede quedar en negativo, porque OwnSand informa del uso unos minutos después de que se produzca. Un saldo negativo es una deuda. El crédito nuevo salda primero la deuda. Por ejemplo, con un saldo de -4000 créditos y una recarga de 25.000 créditos, el nuevo saldo es de 21.000 créditos.

## Método de pago {#payment-method}

Delino Accounts no tiene una página para cambiar el método de pago, que guarda Polar. Los correos electrónicos de Polar sobre su suscripción contienen un enlace al portal de clientes de Polar, donde usted puede añadir un método de pago y establecerlo como predeterminado. Polar envía estos correos a la persona que inició la suscripción.

## Facturas y recibos {#invoices}

Los propietarios y administradores pueden abrir **Facturas** para ver los pagos, del más reciente al más antiguo. Cada fila muestra el tipo, el importe sin impuestos, la fecha y el ID de la transacción. Seleccione **Abrir factura** para obtener el archivo PDF de Polar. El enlace solo funciona durante un breve período, así que ábralo desde esta página cada vez.

Si el navegador bloquea la ventana nueva, el PDF se abre en la pestaña actual.

## Reembolsos y contracargos {#refunds}

El crédito no es reembolsable. Esto incluye el crédito que queda cuando usted cancela la suscripción o elimina la cuenta de facturación.

Si, a pesar de ello, se reembolsa un pago o se produce un contracargo, el crédito de esa compra se descuenta del saldo y aparece como **Reembolso** en el historial del saldo. El saldo puede quedar en negativo, en cuyo caso las organizaciones vinculadas quedan bloqueadas. Si un contracargo se resuelve a favor de Delino, el crédito se restituye como **Reversión de contracargo**. Mientras haya un contracargo abierto, usted no puede hacer recargas.

## Correos electrónicos de facturación {#emails}

Los propietarios y administradores reciben estos correos electrónicos. Están en inglés.

| Asunto                                                      | Motivo                                                                                                 |
| ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `A Delino payment failed`                                   | Ha fallado una renovación de la suscripción, una recarga o una recarga automática.                     |
| `Delino turned off automatic top-up`                        | Han fallado dos recargas automáticas consecutivas.                                                     |
| `Your Delino credit balance fell below its alert threshold` | El saldo ha caído por debajo del umbral de alerta de saldo bajo con la recarga automática desactivada. |
| `Your Delino credit expires soon`                           | El crédito caduca en los próximos 7 días.                                                              |
| `A linked organization was blocked for non-payment`         | Una organización está bloqueada. El correo electrónico indica cuándo se producirá la suspensión.       |
| `A linked organization was suspended for non-payment`       | Una organización ha estado bloqueada durante 3 días.                                                   |

Para cambiar el importe de la alerta de saldo bajo, abra **Configuración** e introduzca el **Umbral de alerta (créditos)**. Introduzca un múltiplo de 10 créditos. El valor predeterminado es de 10.000 créditos y el mínimo es de 0 créditos. Mientras la recarga automática esté desactivada, usted recibe un correo electrónico cada vez que el saldo cae por debajo del umbral.

Cada propietario y administrador puede dejar de recibir estos correos: desactive **Avisos de facturación y de la cuenta** en la página **Preferencias** de Delino Accounts. Los correos de invitación se envían siempre.

## Próximos pasos

- [Precios y uso](/es/guide/accounts-billing/prices) le ayuda a calcular el crédito que necesita.
- [Cuando se agota el crédito](/es/guide/accounts-billing/non-payment) describe qué deja de funcionar y cómo restablecer el servicio.
