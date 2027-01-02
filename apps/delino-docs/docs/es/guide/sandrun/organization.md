# Organización

La organización comparte una lista de miembros entre productos. OwnSand gestiona los dispositivos y los sandboxes, y SandRun gestiona los perfiles de ejecutor y las integraciones. SandRun utiliza los dispositivos de OwnSand de la misma organización, por lo que no necesita compartir con él una clave de API de OwnSand.

## Roles

La gestión de miembros, la transferencia de propiedad y la eliminación de la organización son acciones a nivel de organización en [Delino Console](https://console.delino.io).

| Acción                                                                                              | Propietario | Administrador | Miembro          |
| --------------------------------------------------------------------------------------------------- | ----------- | ------------- | ---------------- |
| Ver miembros, perfiles, integraciones, solicitudes, ejecutores, dispositivos y eventos de auditoría | Sí          | Sí            | Sí               |
| Crear sesiones de desarrollo y claves de API personales                                             | Sí          | Sí            | Sí               |
| Ejecutar comandos y copiar archivos en una sesión de desarrollo                                     | Propias     | Propias       | Propias          |
| Pausar y reanudar una sesión de desarrollo                                                          | Propias     | Propias       | Propias          |
| Eliminar una sesión de desarrollo                                                                   | Todas       | Todas         | Solo las propias |
| Cancelar solicitudes y eliminar ejecutores                                                          | Sí          | Sí            | No               |
| Modificar perfiles de ejecutor                                                                      | Sí          | Sí            | No               |
| Gestionar instalaciones de GitHub                                                                   | Sí          | Sí            | No               |
| Modificar el límite de sesiones de desarrollo                                                       | Sí          | Sí            | No               |
| Transferir la propiedad y eliminar la organización                                                  | Sí          | No            | No               |

El propietario administra todos los productos. En **Configuración** → **Permisos**, el propietario concede acceso a cada producto a los demás miembros, incluidos los administradores de la organización.

## Invitar a un miembro

En **Configuración** → **Miembros**, el propietario o un administrador del equipo introduce el correo del miembro y comparte el enlace de invitación. El destinatario debe iniciar sesión con ese correo principal verificado y aceptar en 7 días.

## Cambiar un rol o eliminar a un miembro

Gestione los miembros del equipo en [Delino Console](https://console.delino.io), en **Configuración** → **Miembros**. Solo el propietario puede nombrar administradores o transferir la propiedad. Un administrador puede eliminar miembros ordinarios.

Cuando una persona abandona la organización o se la elimina, SandRun realiza de inmediato las siguientes acciones:

- Revoca las claves de API personales de esa persona en esta organización.
- Finaliza las sesiones de desarrollo de esa persona y elimina sus sandboxes.

El resto del trabajo, los perfiles de runner y las integraciones se conservan.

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

**Eventos de auditoría** muestra los cambios en la organización, con los más recientes primero. Todos los miembros pueden consultarlos. SandRun los conserva durante 90 días. Cada evento incluye la fecha y la hora, la acción, la persona que la realizó, el objetivo y, si corresponde, el usuario afectado. En el caso de las acciones realizadas con una clave de API, también se muestra la clave. Cuando otro servicio de Delino, como SandCrew o SandFlow, actúa en nombre de la persona, el evento también muestra el ID de cliente de ese servicio.

SandRun registra las siguientes acciones:

- cambios en la configuración y las instalaciones de GitHub
- los cambios en los perfiles de ejecutor
- las solicitudes canceladas por un usuario y los ejecutores eliminados por un usuario
- la creación y revocación de claves de API personales
- la creación, la pausa, la reanudación y la eliminación de sesiones de desarrollo

SandRun no registra los comandos ni las transferencias de archivos de las sesiones de desarrollo. Los eventos de auditoría nunca contienen credenciales, comandos, resultados de comandos ni archivos.

## Transferir la propiedad

En **Configuración** → **Miembros**, el propietario puede transferir el equipo a otro miembro. El propietario anterior pasa a ser administrador de la organización. Compruebe los permisos de los productos tras la transferencia.

## Eliminar la organización

Solo el propietario puede eliminar el equipo en **Configuración** → **Miembros**. Se pierde definitivamente el acceso a la organización en todos los productos. No se puede eliminar una organización personal por separado.

En cada organización de GitHub, desinstale la aplicación de GitHub de SandRun. SandRun no puede desinstalarla.

## Próximos pasos

- [Seguridad y datos](/es/guide/sandrun/security)
- [Usar dispositivos de OwnSand](/es/guide/sandrun/ownsand-link)
