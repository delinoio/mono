# Delino Console

Inicie sesión en [Delino Console](https://console.delino.io) para seleccionar una organización y abrir un producto. Delino crea automáticamente una organización personal. Los siguientes enlaces siempre abren esa organización, incluso si la última vez trabajó en un equipo:

- [OwnSand](https://console.delino.io/products/ownsand) para dispositivos y sandboxes.
- [SandRun](https://console.delino.io/products/sandrun) para perfiles de ejecutores, GitHub Actions y sesiones de desarrollo.
- [SandCrew](https://console.delino.io/products/sandcrew) para sesiones de programación y credenciales de agentes.
- [SandFlow](https://console.delino.io/products/sandflow) para flujos de trabajo y sus ejecuciones.
- [Gateway Cloud](https://console.delino.io/products/gateway) para puertas de enlace alojadas e híbridas. Una [puerta de enlace autoalojada](/es/guide/gateway) tiene su propia consola y sus propios usuarios.

## Dar acceso a un compañero de equipo

1. Seleccione el equipo o elija **Crear organización**. Quien crea la organización se convierte en su propietario. Guarde su trabajo antes de cambiar de organización. Al cambiar de organización, la consola se recarga.
2. En **Configuración** → **Miembros**, el propietario o un administrador de la organización introduce la dirección de correo electrónico de la persona y comparte el enlace de invitación en privado. El destinatario debe iniciar sesión con esa dirección de correo electrónico principal verificada y aceptar la invitación en un plazo de siete días.
3. En **Configuración** → **Permisos**, el propietario concede acceso a cada producto necesario. Solo el propietario tiene automáticamente acceso de administrador a todos los productos. Los administradores de la organización también necesitan permisos de acceso a los productos.
4. Pida al destinatario que seleccione el equipo y abra el producto desde el catálogo del equipo. Si faltan recursos, compruebe la cuenta, la organización y el permiso de acceso antes de crear un segundo recurso.

Por ejemplo, conceda a un desarrollador acceso a SandCrew para que pueda usar un ejecutor autorizado. El equipo puede [preparar los dispositivos y los perfiles](/es/guide/sandcrew/setup) en la misma organización sin compartir una clave de API de OwnSand ni conceder permisos de administración de dispositivos.

## Añadir la consola a la pantalla de inicio {#home-screen}

Puede instalar Delino Console desde el menú **Instalar** o **Añadir a pantalla de inicio** de su navegador. El icono abre la consola en su propia ventana, en la página de inicio, aunque la haya instalado desde la página de un producto o un enlace de invitación. Sigue necesitando conexión de red e inicia sesión como de costumbre.

## Gestionar los miembros y la facturación

Un administrador de la organización puede invitar y eliminar a miembros sin privilegios administrativos. El propietario también puede cambiar los roles, transferir la propiedad, cambiar el nombre del equipo o eliminarlo. Si es propietario de un equipo, transfiera la propiedad antes de abandonarlo. Consulte primero [cómo afecta esto a la facturación de OwnSand](/es/guide/ownsand/organizations). Si OwnSand, SandRun, SandFlow y Gateway Cloud están vinculados a una cuenta de facturación, [desvincúlelos](/es/guide/accounts-billing#change-link) antes de transferir la propiedad o eliminar el equipo.

Utilice [Delino Accounts](https://accounts.delino.io) para gestionar su cuenta personal y sus cuentas de facturación. Una invitación a un equipo no es una [invitación a una cuenta de facturación](/es/guide/accounts-billing/members). El mero hecho de abrir la configuración de facturación no basta para [vincular una cuenta de facturación](/es/guide/accounts-billing#set-up-billing).
