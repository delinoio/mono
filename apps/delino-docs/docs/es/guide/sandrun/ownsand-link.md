# Usar dispositivos de OwnSand

SandRun utiliza los dispositivos de OwnSand de la misma organización. No necesita compartir una clave de API de OwnSand con SandRun.

Inicie sesión en [Delino Console](https://console.delino.io). Su organización personal se crea automáticamente. Seleccione la organización propietaria de los dispositivos.

El propietario administra todos los productos. En **Configuración** → **Permisos**, el propietario concede acceso a cada producto a los demás miembros, incluidos los administradores de la organización.

1. [OwnSand](/es/guide/ownsand/quickstart) → [Facturación](/es/guide/accounts-billing)
2. **SandRun** → **Vista general**. Compruebe el grupo de dispositivos.

## Cómo usa SandRun los dispositivos

- OwnSand selecciona el dispositivo para cada ejecutor. SandRun no puede seleccionar un dispositivo por su nombre.
- SandRun contabiliza los recursos de todos los sandboxes de la organización de OwnSand, incluidos los que hayan creado otras personas o programas. SandRun nunca elimina los sandboxes que no ha creado.
- Puede cambiar los límites de los dispositivos y la sobreasignación de vCPU en la consola de OwnSand. SandRun muestra estos valores en **Grupo de dispositivos** en la página **Vista general**.
- Los sandboxes de los ejecutores tienen las etiquetas `sandrun.organization-id`, `sandrun.runner-id` y `sandrun.runner-profile-id` en OwnSand.

**Advertencia:** Los miembros de la organización de OwnSand pueden ejecutar comandos en todos los sandboxes, incluidos los de los ejecutores de SandRun. Conceda acceso a OwnSand solo a quienes estén autorizados a ver todas las tareas.

## Próximos pasos

- [Imágenes de ejecutor](/es/guide/sandrun/images)
- [Perfiles de ejecutor](/es/guide/sandrun/profiles)
