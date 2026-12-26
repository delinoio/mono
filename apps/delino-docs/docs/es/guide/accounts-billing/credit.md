# Suscripción y crédito

Una cuenta de facturación paga el uso con crédito prepago. La suscripción mensual añade crédito y puedes añadir más con recargas. Puedes realizar estas tareas en [Delino Accounts](https://accounts.delino.io) como propietario o administrador de la cuenta de facturación.

| Compra             | Importe                                         | Crédito                 |
| ------------------ | ----------------------------------------------- | ----------------------- |
| Suscripción        | $10 al mes                                      | Hasta $10 por cada pago |
| Recarga            | De $25 a $10,000, en centavos enteros           | El importe íntegro      |
| Recarga automática | De $25 a $10,000, en centavos enteros, cada vez | El importe íntegro      |

A estos importes se les suman los impuestos. Los impuestos no generan crédito. Todos los precios y saldos se expresan en dólares estadounidenses.

## Iniciar la suscripción {#start}

1. Abre la cuenta de facturación y, a continuación, **Resumen**.
2. Selecciona **Iniciar suscripción**.
3. Completa el pago en la página de pago de Polar. Polar guarda el método de pago para los próximos pagos y las recargas.

El estado es **En espera del pago** hasta que Polar confirma el pago y luego pasa a **Activa**. El crédito puede aparecer poco después del cambio de estado. Si cerraste la página de pago antes de pagar, selecciona **Continuar con el pago**.

El crédito que genera un pago de la suscripción equivale al importe que pagaste, antes de impuestos y después de aplicar los descuentos, hasta un máximo de $10. Un pago con un descuento del 100 % no genera crédito.

| Estado                   | Significado                                                       | Organizaciones vinculadas           |
| ------------------------ | ----------------------------------------------------------------- | ----------------------------------- |
| **Sin suscripción**      | No has iniciado una suscripción.                                  | Bloqueadas                          |
| **En espera del pago**   | El primer pago aún no se ha confirmado.                           | Bloqueadas                          |
| **Activa**               | La suscripción está pagada.                                       | Funcionan si el saldo supera los $0 |
| **Suscripción inactiva** | La suscripción está en pausa o hay un pago de renovación vencido. | Bloqueadas                          |
| **Cancelada**            | La suscripción ha finalizado. Puedes iniciar una nueva.           | Bloqueadas                          |

## Cancelar o reanudar la suscripción {#cancel}

Para cancelar la suscripción, selecciona **Cancelar suscripción** en **Resumen** y confirma. La suscripción permanece activa hasta el final del período pagado y la página muestra **Finaliza el** con la fecha. Antes de esa fecha, puedes seleccionar **Reanudar suscripción** para mantenerla.

Después de la fecha de finalización, las organizaciones vinculadas quedan bloqueadas, incluso si la cuenta de facturación aún tiene crédito. El crédito permanece en la cuenta de facturación hasta que caduca. Puedes volver a utilizarlo cuando inicies una nueva suscripción.

## Añadir crédito con una recarga {#top-up}

Las recargas requieren una suscripción activa. Las recargas se cobran mediante el método de pago de la suscripción.

1. En **Resumen**, selecciona **Recargar**.
2. Introduce un importe de entre $25 y $10,000 en centavos enteros.
3. Selecciona **Recargar** para pagar.

La página confirma que Polar ha aceptado la recarga. El crédito aparece en **Saldo** cuando Polar confirma el pago.

Si la página indica que tu banco te pide que confirmes el pago, todavía no se ha hecho ningún cargo. Selecciona **Confirmar el pago** y confírmalo en la página de Polar que se abre. Después, el crédito aparece en **Saldo**. El enlace funciona durante una hora. Si deja de funcionar, selecciona **Reintentar recarga** para obtener uno nuevo.

Si se desconoce el resultado del pago, vuelve a abrir **Recargar** y selecciona **Reintentar recarga**. El reintento comprueba la misma recarga y no vuelve a cobrarte. La página ofrece esta opción durante 24 horas y solo mientras permanezcas en ella. Después, consulta **Facturas** antes de seleccionar **Hacer otra recarga**, porque otra recarga supone un nuevo cargo.

## Configurar la recarga automática {#automatic-top-up}

La recarga automática compra crédito cuando el uso hace que el saldo sea bajo. Está desactivada de forma predeterminada.

1. Abre **Configuración** de la cuenta de facturación.
2. Activa **Recarga automática** e introduce estos valores:

   | Ajuste                       | Límite                                | Efecto                                                                                     |
   | ---------------------------- | ------------------------------------- | ------------------------------------------------------------------------------------------ |
   | **Umbral (USD)**             | Al menos $10                          | Se inicia una recarga cuando un cargo por uso deja el saldo por debajo de este importe.    |
   | **Importe de recarga (USD)** | De $25 a $10,000                      | El crédito que se compra con cada recarga. Se añaden los impuestos.                        |
   | **Límite mensual (USD)**     | Como mínimo, el importe de la recarga | El máximo para todas las recargas automáticas de un mes natural (UTC), antes de impuestos. |

3. Selecciona **Guardar**.

**Ejemplo:** El umbral es de $20, el importe es de $50 y el límite es de $150. Cuando un cargo por uso reduce el saldo de $20.10 a $19.90, Delino compra $50 de crédito y el saldo pasa a ser de $69.90. Esto puede ocurrir tres veces en un mes. Una cuarta recarga superaría el límite, por lo que no se inicia, y el saldo puede bajar a $0 o incluso quedar en negativo.

- La suscripción y las recargas manuales no cuentan para el límite. **Uso del límite mensual** muestra el importe del mes en curso.
- Solo se realiza una recarga automática a la vez.
- Después de 2 recargas fallidas consecutivas, Delino desactiva la recarga automática y envía un correo electrónico. Corrige el método de pago y vuelve a activarla.

## Caducidad del crédito y orden de uso {#expiry}

El crédito caduca 12 meses después de que lo pagues. La sección **Crédito** de **Resumen** muestra cada compra con la fecha en que se añadió el crédito, la fecha de caducidad y el importe restante.

- El uso consume primero el crédito que caduca antes.
- Cuando el crédito caduca, la parte no utilizada se descuenta del saldo. El registro de movimientos la muestra como **Crédito caducado**.
- Los propietarios y administradores reciben un correo electrónico en los 7 días anteriores a la caducidad del crédito.

**Ejemplo:** Recibes $10 de crédito el 10 de enero y compras $25 el 20 de enero. El uso hasta marzo asciende a $18. Primero consume los $10 del 10 de enero y luego $8 del 20 de enero. Los $17 restantes caducan el 20 de enero del año siguiente.

El uso también puede hacer que el saldo sea negativo, porque OwnSand informa del uso unos minutos después de que se produzca. Un saldo negativo es una deuda. El siguiente crédito salda primero la deuda: con un saldo de -$4 y una recarga de $25, el nuevo saldo es de $21.

## Método de pago {#payment-method}

Delino Accounts no tiene una página para cambiar el método de pago. Polar lo guarda. Los correos electrónicos de Polar sobre tu suscripción contienen un enlace al portal de clientes de Polar, donde puedes añadir un método de pago y establecerlo como predeterminado. Polar envía estos correos a la persona que inició la suscripción.

## Facturas y recibos {#invoices}

Los propietarios y administradores pueden abrir **Facturas** para ver los pagos, del más reciente al más antiguo. Cada fila muestra el tipo, el importe sin impuestos, la fecha y el ID de la transacción. Selecciona **Abrir factura** para obtener el archivo PDF de Polar. El enlace solo funciona durante un breve período, así que ábrelo desde esta página cada vez.

Si el navegador bloquea la ventana nueva, el PDF se abre en la pestaña actual.

## Reembolsos y contracargos {#refunds}

El crédito no es reembolsable. Esto incluye el crédito que queda cuando cancelas la suscripción o eliminas la cuenta de facturación.

Si, a pesar de ello, se reembolsa un pago o se produce un contracargo, el crédito de esa compra se descuenta del saldo y aparece como **Reembolso** en el registro de movimientos. El saldo puede quedar en negativo, en cuyo caso las organizaciones vinculadas quedan bloqueadas. Si un contracargo se resuelve a favor de Delino, el crédito se restituye como **Reversión de contracargo**. Mientras haya un contracargo abierto, no puedes hacer recargas.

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

Para cambiar el importe de la alerta de saldo bajo, abre **Configuración** e introduce el **Umbral de alerta (USD)**. El valor predeterminado es de $10 y el mínimo es de $0. Recibes un correo electrónico cada vez que el saldo cae por debajo del umbral.

## Próximos pasos

- [Precios y uso](/es/guide/accounts-billing/prices) te ayuda a calcular el crédito que necesitas.
- [Cuando se agota el crédito](/es/guide/accounts-billing/non-payment) describe qué deja de funcionar y cómo restablecer el servicio.
