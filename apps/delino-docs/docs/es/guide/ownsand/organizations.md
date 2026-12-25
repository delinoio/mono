# Organizaciones y acceso

Una organización contiene dispositivos, sandboxes, instantáneas, miembros y claves de API. Los miembros y las claves de API de una organización no pueden ver otras organizaciones. Puedes ser miembro de más de una organización.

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
| Invitar y eliminar miembros, cambiar roles                                           | Sí          | Sí            | No      | No           |
| Ver el saldo y el uso                                                                | Sí          | Sí            | No      | No           |
| Vincular y desvincular una cuenta de facturación                                     | Sí          | No            | No      | No           |
| Transferir la propiedad y eliminar la organización                                   | Sí          | No            | No      | No           |

Una organización tiene exactamente un propietario. Un administrador no puede eliminar al propietario ni cambiar su rol.

Los sandboxes, las instantáneas y las plantillas pertenecen a la organización, no a la persona que los creó. Cualquier miembro puede usarlos y eliminarlos. Si los miembros no deben ver los sandboxes de los demás, utiliza organizaciones separadas.

## Invitar a un miembro {#invite}

1. En la consola, abre **Miembros**.
2. En **Invitaciones**, selecciona **Invitar a alguien**, elige el rol y selecciona **Crear enlace**.
3. Copia el enlace y envíaselo a la persona. La consola solo lo muestra una vez.
4. La persona abre el enlace, inicia sesión y selecciona **Aceptar invitación**.

El enlace es de un solo uso y tiene una validez de 7 días. OwnSand no envía ningún correo electrónico ni comprueba quién usa el enlace, así que envíalo por un canal privado. Para cancelarlo, selecciona **Revocar** en la lista de invitaciones pendientes.

## Cambiar el rol de un miembro o eliminarlo {#members}

En **Miembros**, el propietario o un administrador puede cambiar el rol en la lista o seleccionar **Eliminar**. Puedes salir de una organización con **Salir de la organización**. El propietario debe transferir la propiedad primero.

Cuando eliminas a un miembro:

- La persona pierde inmediatamente el acceso a la organización. Se cierran las conexiones abiertas a los sandboxes.
- Se revocan las invitaciones pendientes que haya creado esa persona.
- Los sandboxes de esa persona siguen en ejecución.
- Las claves de API y los tokens de registro que haya creado esa persona siguen funcionando. Revoca las claves que conozca esa persona.

## Claves de API {#api-keys}

Los programas, los trabajos de CI y la CLI usan una clave de API. La clave pertenece a la organización, no a una persona. Permite usar dispositivos, sandboxes, instantáneas y plantillas. No permite administrar miembros, dispositivos ni otras claves.

1. En la consola, abre **Claves de API** y selecciona **Crear clave de API**.
2. Introduce un nombre que indique qué programa usa la clave y selecciona **Crear clave**.
3. Copia la clave. Empieza por `osk_`. La consola solo la muestra una vez.
4. Guárdala en el almacén de secretos del programa y proporciónala como `OWNSAND_API_KEY`.

Las claves no tienen fecha de caducidad y no es posible restringir sus permisos. Usa una clave por programa para poder sustituir una sin tener que sustituir las demás.

Para sustituir una clave:

1. Crea una clave nueva y proporciónasela al programa.
2. Asegúrate de que el programa funcione con la clave nueva.
3. Selecciona **Revocar** junto a la clave anterior y confirma la acción. Los programas que usen la clave anterior dejarán de funcionar inmediatamente.

No puedes restaurar una clave revocada.

## Configuración de la organización {#settings}

| Pestaña de **Configuración** | Contenido                                                                                                       |
| ---------------------------- | --------------------------------------------------------------------------------------------------------------- |
| **General y políticas**      | ID de la organización, tu rol y la [política de versiones del agente](/es/guide/ownsand/manage-devices#updates) |
| **Facturación y uso**        | Cuenta de facturación, saldo y uso del mes. Para propietarios y administradores                                 |
| **Zona de peligro**          | Transferir la propiedad y eliminar la organización. Para el propietario                                         |

### Transferir la propiedad

El nuevo propietario ya debe ser miembro de la organización. En **Zona de peligro**, elige al miembro en **Nuevo propietario** y selecciona **Transferir**. Pasarás a ser administrador.

**Advertencia:** La transferencia desvincula la cuenta de facturación. La organización queda bloqueada hasta que el nuevo propietario vincule una cuenta de facturación. Si pasan 3 días sin que se vincule una cuenta, OwnSand pausa los sandboxes en ejecución.

### Eliminar la organización

En **Zona de peligro**, selecciona **Eliminar organización**. Esta acción finaliza todos los sandboxes, elimina todos los dispositivos, las claves de API y los miembros, y borra las instantáneas exportadas. No puedes deshacerla. El uso pendiente de pago sigue asociado a la cuenta de facturación.

## Eventos de auditoría {#audit}

OwnSand registra los cambios en los miembros, las invitaciones, los dispositivos, los tokens de registro, las claves de API y las políticas, así como el inicio y la finalización de los sandboxes. Conserva estos registros durante 90 días. No contienen comandos, resultados, archivos ni etiquetas. Esta versión no dispone de ninguna página, comando ni API para consultarlos.

## Próximos pasos

- [Seguridad y datos](/es/guide/ownsand/security): cómo almacena OwnSand las credenciales.
- [Cuentas y facturación](/es/guide/accounts-billing): cuentas de facturación y precios.
