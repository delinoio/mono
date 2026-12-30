# Usar dispositivos de OwnSand

SandRun utiliza los dispositivos de OwnSand de la misma organización. No necesita compartir una clave de API de OwnSand con SandRun.

Inicie sesión en [Delino Console](https://console.delino.io). Su organización personal se crea automáticamente. Seleccione la organización propietaria de los dispositivos.

El propietario administra todos los productos. En **Configuración** → **Permisos**, el propietario concede acceso a cada producto a los demás miembros, incluidos los administradores de la organización.

1. Vincule la cuenta de facturación en Delino Accounts y añada un dispositivo en OwnSand. Consulte el [inicio rápido de OwnSand](/es/guide/ownsand/quickstart) y [Cuentas y facturación](/es/guide/accounts-billing).
2. Abra **SandRun** → **Vista general** y compruebe el grupo de dispositivos.

## Cómo usa SandRun los dispositivos

- OwnSand selecciona el dispositivo para cada ejecutor. SandRun no puede seleccionar un dispositivo por su nombre.
- SandRun contabiliza los recursos de todos los sandboxes de la organización de OwnSand, incluidos los que hayan creado otras personas o programas. SandRun nunca elimina los sandboxes que no ha creado.
- Puede cambiar los límites de los dispositivos y la sobreasignación de vCPU en la consola de OwnSand. SandRun muestra estos valores en **Grupo de dispositivos** en la página **Vista general**.
- Los sandboxes de los ejecutores están separados de los suyos. OwnSand no los muestra en sus listas, y los miembros y las claves de API de la organización no pueden ejecutar comandos en ellos.

**Advertencia:** Una persona con acceso de administrador a un dispositivo puede leer el contenido de sus sandboxes, incluidos los de los ejecutores de SandRun. Conceda este acceso solo a quienes estén autorizados a ver todas las tareas.

## Próximos pasos

- [Imágenes de ejecutor](/es/guide/sandrun/images)
- [Perfiles de ejecutor](/es/guide/sandrun/profiles)
