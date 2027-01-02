# Miembros y roles

Una cuenta de facturación tiene un propietario y puede tener más miembros. Sus miembros son independientes de los miembros de las organizaciones cuyos gastos paga.

## Crear una cuenta de facturación

1. En [Delino Accounts](https://accounts.delino.io), abra **Facturación** y seleccione **Crear cuenta de facturación**.
2. Introduzca un nombre de entre 1 y 100 caracteres. No tiene que ser único.
3. Seleccione **Crear**.

Usted se convierte en el propietario. Una cuenta de facturación nueva no tiene crédito y no puede cubrir los gastos de uso hasta que usted [inicie la suscripción](/es/guide/accounts-billing/credit#start). Puede crear más de una cuenta de facturación, pero cada una necesita su propia suscripción.

Los propietarios y administradores pueden cambiar el nombre en **Configuración**.

## Roles {#roles}

| Acción                                                                                                                | Propietario | Administrador | Solo lectura |
| --------------------------------------------------------------------------------------------------------------------- | ----------- | ------------- | ------------ |
| Consultar el saldo, el crédito, el historial del saldo, el uso, la suscripción, la configuración y las organizaciones | Sí          | Sí            | Sí           |
| Ver los miembros                                                                                                      | Sí          | Sí            | Sí           |
| Abrir las facturas                                                                                                    | Sí          | Sí            | No           |
| Iniciar, cancelar y reanudar la suscripción                                                                           | Sí          | Sí            | No           |
| Añadir crédito y modificar la recarga automática y la alerta de saldo bajo                                            | Sí          | Sí            | No           |
| Vincular una organización de la que sean propietarios                                                                 | Sí          | Sí            | No           |
| Cambiar el nombre                                                                                                     | Sí          | Sí            | No           |
| Invitar a personas, cambiar roles y eliminar administradores y miembros de solo lectura                               | Sí          | Sí            | No           |
| Salir de la cuenta de facturación                                                                                     | No          | Sí            | Sí           |
| Transferir la propiedad                                                                                               | Sí          | No            | No           |
| Eliminar la cuenta de facturación                                                                                     | Sí          | No            | No           |

Los propietarios y administradores también reciben los [correos electrónicos de facturación](/es/guide/accounts-billing/credit#emails).

## Invitar a una persona {#invite}

1. Abra la cuenta de facturación y luego **Miembros**.
2. Seleccione **Invitar por correo electrónico**.
3. Introduzca la dirección de correo electrónico. Debe ser la dirección de correo electrónico principal de la cuenta de Delino que usará la persona.
4. Seleccione el rol, **Solo lectura** o **Administrador**, y seleccione **Enviar invitación**.

La persona recibe un correo electrónico con un enlace. La invitación aparece en **Invitaciones pendientes** hasta que la acepte.

- El enlace solo se puede usar una vez y caduca a los 7 días.
- Una dirección de correo electrónico solo puede tener una invitación pendiente por cuenta de facturación.
- Puede crear un máximo de 30 invitaciones en 24 horas. Una dirección de correo electrónico puede recibir un máximo de 5 invitaciones en 24 horas. Estos límites incluyen las invitaciones a todas las cuentas de facturación, incluso las que usted haya revocado.

Para cancelar una invitación, seleccione **Revocar** junto a ella. Para enviar un nuevo enlace a la misma persona, revoque primero la invitación pendiente.

## Aceptar una invitación {#accept}

1. Abra el enlace del correo electrónico de invitación.
2. Seleccione **Iniciar sesión para aceptar** e inicie sesión con la dirección de correo electrónico que recibió la invitación.
3. Seleccione **Aceptar invitación**.

Se abre la cuenta de facturación. Si ha iniciado sesión con una cuenta que tiene otra dirección de correo electrónico, cierre la sesión, vuelva a abrir el enlace y use la cuenta correcta.

## Cambiar un rol o eliminar a un miembro

En **Miembros**, los propietarios y administradores pueden seleccionar **Administrador** o **Solo lectura** para cualquier otro miembro. El cambio se aplica de inmediato. Para eliminar a una persona, seleccione **Eliminar** y luego **Eliminar miembro**.

Al eliminar a un miembro (incluido cuando sale de la cuenta) o cambiar el rol de un administrador a **Solo lectura**, también se revocan las invitaciones pendientes y no caducadas de ese miembro en la cuenta de facturación. Volver a ascenderlo más adelante no restaura las invitaciones revocadas.

Los cambios en la lista de miembros no afectan a las organizaciones vinculadas. Siguen vinculadas aunque la persona que las vinculó salga de la cuenta.

Nadie puede cambiar el rol del propietario ni eliminarlo.

## Salir de una cuenta de facturación {#leave}

Los administradores y los miembros de solo lectura pueden seleccionar **Salir de la cuenta de facturación** en **Miembros**. Usted pierde el acceso de inmediato, pero el propietario o un administrador puede volver a invitarle. El propietario debe transferir la propiedad antes de salir.

## Transferir la propiedad {#transfer}

1. Si el nuevo propietario aún no es miembro, invítelo.
2. En **Miembros**, seleccione **Nombrar propietario** junto a la persona y luego **Transferir propiedad**.

La persona se convierte en propietaria de inmediato y usted pasa a ser administrador. Solo el nuevo propietario puede devolverle la propiedad.

## Eliminar una cuenta de facturación {#delete}

**Advertencia:** La eliminación no se puede deshacer. La suscripción finaliza de inmediato y Delino no reembolsa el crédito restante.

Solo el propietario puede eliminar una cuenta de facturación. Deben cumplirse todas estas condiciones:

- La deuda de la cuenta es inferior a 0,01 USD (10 créditos).
- No hay ninguna organización vinculada. En **Organizaciones**, introduzca el slug de cada organización y seleccione **Desvincular servicios**. OwnSand bloquea las organizaciones que no tienen una cuenta de facturación.
- No hay ninguna recarga pendiente de confirmación del pago.

Para eliminar la cuenta de facturación, abra **Configuración**, seleccione **Eliminar cuenta de facturación** y confirme la eliminación. Todos los miembros pierden el acceso y las invitaciones pendientes dejan de funcionar. Descargue las facturas que necesite antes de eliminar la cuenta de facturación, ya que sus páginas dejarán de estar disponibles.

## Próximos pasos

- [Iniciar la suscripción](/es/guide/accounts-billing/credit#start).
- [Vincular una organización](/es/guide/accounts-billing#set-up-billing).
