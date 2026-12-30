# Cuenta de Delino

Una cuenta de Delino le identifica en [Delino Console](https://console.delino.io) y [Delino Accounts](https://accounts.delino.io).

## Crear una cuenta

1. Abra [Delino Console](https://console.delino.io) y seleccione **Iniciar sesión con Delino**.
2. En la página de inicio de sesión, cree una cuenta. Puede usar una cuenta de Google o introducir un nombre de usuario, una contraseña y una dirección de correo electrónico.
3. Si ha introducido una dirección de correo electrónico, confírmela con el código que reciba.

Cuando la cuenta esté lista, usted volverá a la consola.

La dirección de correo electrónico es importante para la facturación. Las invitaciones a una cuenta de facturación solo funcionan con la dirección de correo electrónico principal de su cuenta, y los correos de facturación se envían a esa dirección.

## Iniciar sesión

Inicie sesión en [Delino Console](https://console.delino.io). Su organización personal se crea automáticamente.

Use uno de estos métodos:

- Su nombre de usuario o dirección de correo electrónico y su contraseña.
- Su dirección de correo electrónico y un código que le envía la página de inicio de sesión.
- Google.
- Una clave de acceso que haya añadido a su cuenta.

La página de inicio de sesión también puede pedirle que configure un segundo factor de autenticación: una aplicación de autenticación, una clave de acceso o códigos de respaldo.

Si ha olvidado su contraseña, inicie sesión con su dirección de correo electrónico y un código. En la página de inicio de sesión no puede restablecer la contraseña. Después de iniciar sesión, puede definir una contraseña nueva en la página **Seguridad** de [Delino Accounts](https://accounts.delino.io).

## Cerrar sesión

Seleccione **Cerrar sesión** en la parte superior de la página. En Delino Console, desde un teléfono o una ventana estrecha, abra primero el menú **Cuenta e idioma**. Si la página indica que no se ha iniciado el cierre de sesión compartido, seleccione **Volver a intentar cerrar sesión**. Hasta que se complete, su sesión de Delino puede seguir activa en el navegador.

## Cambiar el idioma

Delino Console y Delino Accounts tienen un menú **Idioma** en la parte superior de la página. En Delino Console, desde un teléfono o una ventana estrecha, el menú está dentro de **Cuenta e idioma** después de iniciar sesión. Los idiomas disponibles son inglés, coreano, japonés, chino simplificado, español, francés, alemán y portugués de Brasil.

- Al principio, Delino Console y Delino Accounts usan el idioma de su navegador si está disponible y, en caso contrario, el inglés.
- El navegador guarda la selección por separado para Delino Console y para Delino Accounts. La selección no se transfiere a otros navegadores ni dispositivos.
- En Delino Accounts también puede guardar un idioma en su cuenta en la página **Preferencias**.
- La página de pago de Polar se abre en el idioma que usted use en Delino Accounts. Polar no admite el chino simplificado, por lo que en ese idioma la página de pago aparece en inglés.
- Los correos electrónicos sobre invitaciones y facturación siempre están en inglés. Algunos mensajes de error del servidor también están en inglés.

El formato de los importes y las fechas se ajusta al idioma seleccionado. Introduzca los créditos en múltiplos de 10, por ejemplo `25000` o `25,000`.

## Gestionar su cuenta {#manage-account}

Seleccione **Gestionar cuenta** en la página de inicio de [Delino Accounts](https://accounts.delino.io). El grupo **Cuenta** de la barra lateral tiene estas páginas:

| Página                 | Qué puede hacer                                                                                                                 |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| **Perfil**             | Cambiar su nombre para mostrar, nombre de usuario y foto. Para cambiar su dirección, seleccione **Cambiar correo electrónico**. |
| **Seguridad**          | Gestionar claves de acceso, la contraseña, una aplicación de autenticación y códigos de recuperación.                           |
| **Sesiones**           | Cerrar la sesión en otros dispositivos y revocar el acceso de aplicaciones autorizadas.                                         |
| **Cuentas vinculadas** | Conectar o desconectar los proveedores con los que puede iniciar sesión.                                                        |
| **Preferencias**       | Configurar el idioma, la zona horaria, el tema de color y las notificaciones por correo.                                        |
| **Zona de peligro**    | Exportar los datos de su cuenta o eliminar la cuenta.                                                                           |

Algunas de estas tareas abren la configuración de inicio de sesión de Delino, que puede pedirle que verifique su identidad de nuevo.

## Exportar sus datos o eliminar su cuenta {#delete-account}

Para exportar sus datos, abra **Zona de peligro** y seleccione **Solicitar exportación de datos**. Delino envía su perfil, sus preferencias y sus membresías de cuentas de facturación en formato JSON a su dirección de correo electrónico principal. Puede solicitar hasta tres exportaciones en 24 horas.

Antes de eliminar su cuenta, haga lo siguiente:

- Transfiera o elimine cada cuenta de facturación de la que sea propietario. Consulte [Miembros y roles](/es/guide/accounts-billing/members#transfer).
- Transfiera o elimine cada organización de equipo de la que sea propietario en [Delino Console](https://console.delino.io), en **Configuración** → **Miembros**.
- Si SandRun, SandFlow y Gateway Cloud están vinculados a su organización personal, desvincúlelos. En la cuenta de facturación, abra **Organizaciones**, introduzca el slug de su organización personal y seleccione **Desvincular servicios**. Si no puede administrar esa cuenta de facturación, pida a su propietario o a un administrador que lo haga.

Después, en **Zona de peligro**, seleccione **Eliminar cuenta**, escriba `DELETE` y confirme.

**Advertencia:** La eliminación no se puede deshacer. Elimina su perfil, preferencias, claves de acceso, sesiones y organización personal, y pone fin a su pertenencia a equipos y cuentas de facturación compartidas.

## Salir de una cuenta de facturación o gestionar un equipo

- **Salir de una cuenta de facturación:** Consulte [Miembros y roles](/es/guide/accounts-billing/members#leave).
- **Eliminar una cuenta de facturación:** Consulte [Miembros y roles](/es/guide/accounts-billing/members#delete).
- **Gestionar los miembros del equipo:** En [Delino Console](https://console.delino.io), abra **Configuración** → **Miembros**. Solo el propietario puede nombrar administradores o transferir la propiedad. Un administrador puede eliminar miembros ordinarios.

## Datos en Delino Accounts

- Los miembros de una cuenta de facturación ven su nombre para mostrar, su rol y la fecha en que usted se unió. Si su cuenta no tiene un nombre para mostrar, ven su ID de usuario.
- Usted solo introduce los datos de pago en la página de pago de Polar. Delino no recibe números de tarjeta.
- Delino conserva los registros de uso, el historial del saldo, los registros de crédito y los eventos de auditoría de facturación durante 7 años, incluso después de que usted elimine una cuenta de facturación o una organización.

## Siguientes pasos

- [Configurar la facturación](/es/guide/accounts-billing#set-up-billing).
- En [Miembros y roles](/es/guide/accounts-billing/members) se explica cómo aceptar una invitación.
