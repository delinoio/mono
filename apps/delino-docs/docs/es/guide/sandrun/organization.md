# Organización

Una organización de SandRun tiene sus propios miembros, claves, ajustes e historial. Puede gestionarlos en la [consola de SandRun](https://sandrun.delino.io).

## Roles

| Acción                                                                                              | Propietario | Administrador | Miembro          |
| --------------------------------------------------------------------------------------------------- | ----------- | ------------- | ---------------- |
| Ver miembros, perfiles, integraciones, solicitudes, ejecutores, dispositivos y eventos de auditoría | Sí          | Sí            | Sí               |
| Crear sesiones de desarrollo y claves de API personales                                             | Sí          | Sí            | Sí               |
| Ejecutar comandos y copiar archivos en una sesión de desarrollo                                     | Propias     | Propias       | Propias          |
| Pausar y reanudar una sesión de desarrollo                                                          | Propias     | Propias       | Propias          |
| Eliminar una sesión de desarrollo                                                                   | Todas       | Todas         | Solo las propias |
| Cancelar solicitudes y eliminar ejecutores                                                          | Sí          | Sí            | No               |
| Modificar perfiles de ejecutor                                                                      | Sí          | Sí            | No               |
| Modificar el vínculo con OwnSand, las instalaciones de GitHub y las integraciones de agentes        | Sí          | Sí            | No               |
| Invitar y eliminar miembros y cambiar roles                                                         | Sí          | Sí            | No               |
| Modificar el límite de sesiones de desarrollo                                                       | Sí          | Sí            | No               |
| Transferir la propiedad y eliminar la organización                                                  | Sí          | No            | No               |

Cada organización tiene exactamente un propietario. El rol en OwnSand no afecta al rol en SandRun.

Nadie puede leer una credencial guardada. La consola solo muestra cuándo se configuró.

## Invitar a un miembro

1. Abra **Miembros** y seleccione **Invitar a alguien**.
2. Seleccione el **Rol**: **Administrador** o **Miembro**. Seleccione **Crear enlace**.
3. Copie el enlace y envíeselo a la persona. La consola solo muestra el enlace una vez.

El enlace es válido para una sola persona y caduca a los 7 días. La persona abre el enlace, inicia sesión con una cuenta de Delino y selecciona **Unirse a la organización**. SandRun no envía ningún correo electrónico.

Para cancelar una invitación, seleccione **Revocar** en la lista de invitaciones pendientes. SandRun también revoca las invitaciones pendientes que creó una persona cuando esa persona abandona la organización o deja de ser administrador o propietario.

## Cambiar un rol o eliminar a un miembro

En la página **Miembros**, seleccione un rol en la fila del miembro o seleccione **Eliminar**. Para salir de la organización, seleccione **Salir de la organización**.

Cuando una persona abandona la organización o se la elimina, SandRun realiza de inmediato las siguientes acciones:

- Revoca las claves de API personales y las invitaciones pendientes de esa persona en esta organización.
- Finaliza las sesiones de desarrollo de esa persona y elimina sus entornos aislados.

Los perfiles de ejecutor, las integraciones y el resto del trabajo no se ven afectados. Si la persona conocía la clave de API de OwnSand o alguna credencial de un proveedor, sustitúyala.

El propietario no puede abandonar la organización ni ser eliminado. Primero debe transferir la propiedad.

## Claves de API personales

Una clave de API personal permite que un programa, como la [CLI](/es/guide/sandrun/cli) o el [servidor MCP](/es/guide/sandrun/mcp), utilice sesiones de desarrollo en su nombre. Solo funciona para las sesiones de desarrollo de una organización. No permite leer ni modificar otros datos.

1. Abra **Claves de API** y seleccione **Crear clave de API**.
2. Introduzca un nombre de hasta 64 caracteres, por ejemplo, el nombre del equipo.
3. En **Caduca después de**, seleccione 30 días, 90 días, 365 días o **Nunca**. El valor predeterminado es 90 días.
4. Seleccione **Crear clave** y copie la clave. La consola solo la muestra una vez.

Solo puede ver sus propias claves. Un administrador no puede ver ni revocar las claves de otros miembros, pero al eliminar a un miembro se revocan todas sus claves. La lista muestra cuándo se utilizó cada clave por última vez.

Para sustituir una clave, cree una nueva, haga que sus programas la usen y, a continuación, seleccione **Revocar** en la clave anterior. Los programas no pueden utilizar una clave revocada.

## Limitar las sesiones de desarrollo de cada usuario

De forma predeterminada, un miembro puede crear un número ilimitado de sesiones de desarrollo. Para establecer un límite, abra **Configuración**, introduzca un número en **Límite por usuario** y seleccione **Guardar límite**. El límite incluye todas las sesiones que no han finalizado, también las que están en cola o en pausa. Reducir el límite no finaliza las sesiones existentes. Para eliminar el límite, borre el contenido del campo y guarde los cambios.

## Eventos de auditoría

**Eventos de auditoría** muestra los cambios en la organización, con los más recientes primero. Todos los miembros pueden consultarlos. SandRun los conserva durante 90 días. Cada evento incluye la fecha y la hora, la acción, la persona que la realizó, el objetivo y, si corresponde, el usuario afectado. En el caso de las acciones realizadas con una clave de API, también se muestra la clave.

SandRun registra las siguientes acciones:

- la creación y eliminación de la organización, las transferencias de propiedad y los cambios de configuración
- las invitaciones, las incorporaciones de miembros, los cambios de rol y las eliminaciones de miembros
- los cambios en el vínculo con OwnSand, las instalaciones de GitHub, las integraciones de agentes y sus credenciales
- los cambios en los perfiles de ejecutor
- las solicitudes canceladas por un usuario y los ejecutores eliminados por un usuario
- la creación y revocación de claves de API personales
- la creación y eliminación de sesiones de desarrollo

SandRun no registra los comandos ni las transferencias de archivos de las sesiones de desarrollo. Los eventos de auditoría nunca contienen credenciales, comandos, resultados de comandos ni archivos.

## Transferir la propiedad

1. El nuevo propietario debe ser miembro de la organización.
2. Abra **Configuración**, seleccione a la persona en **Nuevo propietario** y seleccione **Transferir**.

Usted pasa a ser administrador. Solo el nuevo propietario puede devolverle la propiedad.

## Eliminar la organización

**Advertencia:** Esta acción no se puede deshacer. SandRun cancela todas las solicitudes en espera, elimina todos los ejecutores y elimina todos los miembros, claves, integraciones y perfiles.

1. Abra **Configuración** y seleccione **Eliminar organización**.
2. En cada organización de GitHub, desinstale la aplicación de GitHub de SandRun. SandRun no puede desinstalarla.
3. Revoque la clave de API de OwnSand en la consola de OwnSand y las credenciales de los proveedores en sus respectivas plataformas.

Si un dispositivo está sin conexión o un proveedor no responde, la eliminación puede fallar porque SandRun debe eliminar primero los entornos aislados y devolver las sesiones al proveedor. Vuelva a intentarlo más tarde.

La organización de OwnSand, sus dispositivos y sus plantillas no se ven afectados.

## Próximos pasos

- [Seguridad y datos](/es/guide/sandrun/security)
- [Vínculo con OwnSand](/es/guide/sandrun/ownsand-link)
