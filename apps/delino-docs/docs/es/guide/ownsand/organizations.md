# Organizaciones y acceso

Una organización contiene dispositivos, sandboxes, instantáneas, miembros y claves de API. Los miembros y las claves de API de una organización no pueden ver otras organizaciones. Usted puede ser miembro de más de una organización.

## Roles {#roles}

| Acción                                                                               | Propietario | Administrador | Miembro | Clave de API |
| ------------------------------------------------------------------------------------ | ----------- | ------------- | ------- | ------------ |
| Crear, usar, pausar y eliminar sandboxes                                             | Sí          | Sí            | Sí      | Sí           |
| Crear, exportar y eliminar instantáneas y plantillas                                 | Sí          | Sí            | Sí      | Sí           |
| Ver los dispositivos y la política de versiones del agente                           | Sí          | Sí            | Sí      | Sí           |
| Ver el estado de facturación                                                         | Sí          | Sí            | Sí      | Sí           |
| Ver la organización y sus miembros                                                   | Sí          | Sí            | Sí      | No           |
| Crear tokens de registro, establecer límites de dispositivos y eliminar dispositivos | Sí          | Sí            | No      | No           |
| Cambiar la política de versiones del agente                                          | Sí          | Sí            | No      | No           |
| Crear y revocar claves de API                                                        | Sí          | Sí            | No      | No           |
| Ver el saldo y el uso                                                                | Sí          | Sí            | No      | No           |
| Vincular y desvincular una cuenta de facturación                                     | Sí          | No            | No      | No           |
| Transferir la propiedad y eliminar la organización                                   | Sí          | No            | No      | No           |

El propietario administra todos los productos. En **Configuración** → **Permisos**, el propietario concede acceso a cada producto a los demás miembros, incluidos los administradores de la organización.

Los sandboxes, las instantáneas y las plantillas pertenecen a la organización, no a la persona que los creó. Cualquier miembro puede usarlos y eliminarlos. Si los miembros no deben ver los sandboxes de los demás, utilice organizaciones separadas.

## Invitar a un miembro {#invite}

En **Configuración** → **Miembros**, el propietario o un administrador del equipo introduce el correo del miembro y comparte el enlace de invitación. El destinatario debe iniciar sesión con ese correo principal verificado y aceptar en 7 días.

## Cambiar el rol de un miembro o eliminarlo {#members}

Gestione los miembros del equipo en [Delino Console](https://console.delino.io), en **Configuración** → **Miembros**. Solo el propietario puede nombrar administradores o transferir la propiedad. Un administrador puede eliminar miembros ordinarios.

Cuando usted elimina a un miembro:

- La persona pierde inmediatamente el acceso a la organización. Se cierran las conexiones abiertas a los sandboxes.
- Se revocan las invitaciones pendientes que haya creado esa persona.
- Los sandboxes de esa persona siguen en ejecución.
- Las claves de API y los tokens de registro que haya creado esa persona siguen funcionando. Revoque las claves que conozca esa persona.

## Claves de API {#api-keys}

Los programas, los trabajos de CI y la CLI usan una clave de API. La clave pertenece a la organización, no a una persona. Permite usar dispositivos, sandboxes, instantáneas y plantillas, pero no administrar miembros, dispositivos ni otras claves.

1. En la consola, abra **Claves de API** y seleccione **Crear clave de API**.
2. Introduzca un nombre que indique qué programa usa la clave y seleccione **Crear clave**.
3. Copie la clave. Empieza por `osk_`. La consola solo la muestra una vez.
4. Guárdela en el almacén de secretos del programa y proporciónela como `OWNSAND_API_KEY`.

Las claves no caducan y no es posible restringir sus permisos. Use una clave distinta para cada programa, de modo que pueda sustituir una sin afectar a los demás.

Para sustituir una clave:

1. Cree una clave nueva y proporciónesela al programa.
2. Asegúrese de que el programa funcione con la clave nueva.
3. Seleccione **Revocar** junto a la clave anterior y confirme la acción. Los programas que usen la clave anterior dejarán de funcionar inmediatamente.

No puede restaurar una clave revocada.

## Configuración de la organización {#settings}

| Pestaña de **Configuración** | Contenido                                                                                                       |
| ---------------------------- | --------------------------------------------------------------------------------------------------------------- |
| **General y política**       | ID de la organización, su rol y la [política de versiones del agente](/es/guide/ownsand/manage-devices#updates) |
| **Facturación y uso**        | Cuenta de facturación, saldo y uso del mes. Para propietarios y administradores                                 |

### Transferir la propiedad

En **Configuración** → **Miembros**, el propietario puede transferir el equipo a otro miembro. El propietario anterior pasa a ser administrador de la organización. Compruebe los permisos de los productos tras la transferencia.

**Advertencia:** Al transferir la propiedad, se desvincula la cuenta de facturación. La organización queda bloqueada hasta que el nuevo propietario vincule una cuenta de facturación. Si pasan 3 días sin que se vincule una cuenta, OwnSand pausa los sandboxes en ejecución.

### Eliminar la organización

Solo el propietario puede eliminar el equipo en **Configuración** → **Miembros**. Se pierde definitivamente el acceso a la organización en todos los productos. No se puede eliminar una organización personal por separado.

## Eventos de auditoría {#audit}

OwnSand registra los cambios en los miembros, las invitaciones, los dispositivos, los tokens de registro, las claves de API y las políticas, así como el inicio y la finalización de los sandboxes. Conserva estos registros durante 90 días. No contienen comandos, resultados, archivos ni etiquetas. En esta versión no hay ninguna página, comando ni API para consultarlos.

## Próximos pasos

- [Seguridad y datos](/es/guide/ownsand/security): cómo almacena OwnSand las credenciales.
- [Cuentas y facturación](/es/guide/accounts-billing): cuentas de facturación y precios.
