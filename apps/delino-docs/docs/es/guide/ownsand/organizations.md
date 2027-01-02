# Organizaciones y acceso

Una organización contiene dispositivos, sandboxes, instantáneas, miembros y claves de API. Los miembros y las claves de API de una organización no pueden ver otras organizaciones. Usted puede ser miembro de más de una organización.

## Roles {#roles}

El propietario administra todos los productos. Los demás, incluidos los administradores de la organización, solo pueden usar OwnSand si el propietario les concede acceso en **Configuración** → **Permisos** de Delino Console. El propietario elige **Administrador** o **Miembro**. La tabla siguiente se refiere a estos roles.

| Acción                                                                                        | Propietario | Administrador | Miembro | Clave de API |
| --------------------------------------------------------------------------------------------- | ----------- | ------------- | ------- | ------------ |
| Crear, usar, pausar y eliminar sandboxes                                                      | Sí          | Sí            | Sí      | Sí           |
| Administrar grupos precalentados                                                              | Sí          | Sí            | Sí      | Sí           |
| Crear, exportar y eliminar instantáneas y plantillas                                          | Sí          | Sí            | Sí      | Sí           |
| Ver los dispositivos y la política de versiones del agente                                    | Sí          | Sí            | Sí      | Sí           |
| Ver el estado de facturación                                                                  | Sí          | Sí            | Sí      | Sí           |
| Ver la organización y sus miembros                                                            | Sí          | Sí            | Sí      | No           |
| Añadir y eliminar dispositivos, crear tokens de registro y establecer límites de dispositivos | Sí          | Sí            | No      | No           |
| Cambiar la política de versiones del agente                                                   | Sí          | Sí            | No      | No           |
| Crear y revocar claves de API de la organización                                              | Sí          | Sí            | No      | No           |
| Crear y revocar sus propias claves de API personales                                          | Sí          | Sí            | Sí      | No           |
| Ver el saldo y el uso                                                                         | Sí          | Sí            | No      | No           |
| Vincular una cuenta de facturación                                                            | Sí          | No            | No      | No           |
| Transferir la propiedad y eliminar la organización                                            | Sí          | No            | No      | No           |

Los sandboxes, las instantáneas y las plantillas pertenecen a la organización, no a la persona que los creó. Todas las personas con acceso a OwnSand, y todas las claves de API, pueden usarlos y eliminarlos. La excepción son los sandboxes que [SandRun](/es/guide/sandrun) crea para sus ejecutores y sesiones de desarrollo, a los que solo puede acceder SandRun. Si los miembros no deben ver los sandboxes de los demás, utilice organizaciones separadas.

## Invitar a un miembro {#invite}

En **Configuración** → **Miembros**, el propietario o un administrador del equipo introduce el correo de la persona y comparte el enlace de invitación. El destinatario debe iniciar sesión con ese correo principal verificado y aceptar en 7 días.

## Cambiar el rol de un miembro o eliminarlo {#members}

Gestione los miembros del equipo en [Delino Console](https://console.delino.io), en **Configuración** → **Miembros**. Solo el propietario puede nombrar administradores o transferir la propiedad. Un administrador puede eliminar miembros ordinarios.

Cuando usted elimina a un miembro:

- La persona pierde inmediatamente el acceso a la organización. Sus conexiones abiertas a los sandboxes se cierran poco después.
- Se revocan las invitaciones pendientes que haya creado esa persona.
- Los sandboxes ordinarios de OwnSand de esa persona siguen en ejecución (los sandboxes creados para SandCrew se eliminan cuando su propietario pierde el acceso).
- Las claves de API personales y los tokens de registro sin usar de esa persona dejan de funcionar.
- Las claves de API de la organización que haya creado esa persona siguen funcionando. Revoque las claves que conozca esa persona.

## Claves de API {#api-keys}

Los programas, los trabajos de CI y la CLI usan una clave de API. Hay dos tipos:

- Una **clave de la organización** pertenece a la organización. Los propietarios y administradores gestionan estas claves. Sigue funcionando cuando la persona que la creó deja la organización.
- Una **clave personal** es suya. Todas las personas con acceso a OwnSand pueden crear y revocar las propias. Solo funciona mientras usted tenga ese acceso, y OwnSand la revoca cuando usted deja la organización.

Ambos tipos permiten usar sandboxes, instantáneas y plantillas, y consultar dispositivos. No permiten administrar miembros, dispositivos ni otras claves.

1. En la consola, abra **Claves de API**. Los propietarios y administradores ven primero las claves de la organización y pueden seleccionar **Claves de API personales** para gestionar las suyas. Los miembros solo ven sus claves personales.
2. Seleccione **Crear clave de API**.
3. Introduzca un nombre que indique qué programa usa la clave y seleccione **Crear clave**.
4. Copie la clave. Empieza por `osk_`. La consola solo la muestra una vez.
5. Guárdela en el almacén de secretos del programa y proporciónela como `OWNSAND_API_KEY`.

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

En **Configuración** → **Miembros**, el propietario puede transferir el equipo a otro miembro. El propietario anterior pasa a ser administrador de la organización y pierde el acceso a los productos hasta que el nuevo propietario se lo vuelva a conceder en **Configuración** → **Permisos**.

**Advertencia:** Antes de transferir o eliminar un equipo, desvincule la cuenta de facturación en Delino Accounts: abra **Organizaciones** en la cuenta de facturación, introduzca el slug de la organización y seleccione **Desvincular servicios**. La organización queda bloqueada hasta que el nuevo propietario vincule una cuenta de facturación. Si se vuelve a desvincular una cuenta de facturación antes de que pasen 30 días desde la última desvinculación, la organización se suspende de inmediato. En los demás casos, una organización al día con sus pagos dispone de 72 horas antes de la suspensión. Cuando OwnSand suspende la organización, pone en pausa los sandboxes en ejecución y rechaza los comandos y las transferencias de archivos.

### Eliminar la organización

Solo el propietario puede eliminar el equipo en **Configuración** → **Miembros**. Se pierde definitivamente el acceso a la organización en todos los productos. No se puede eliminar una organización personal por separado.

## Eventos de auditoría {#audit}

OwnSand registra los cambios en los dispositivos, los tokens de registro, las claves de API y las políticas, así como el inicio y la finalización de los sandboxes. Conserva estos registros durante 90 días. No contienen comandos, resultados, archivos ni etiquetas. En esta versión no puede ver los eventos de auditoría en la consola, la CLI ni la API.

## Próximos pasos

- [Seguridad y datos](/es/guide/ownsand/security): cómo almacena OwnSand las credenciales.
- [Cuentas y facturación](/es/guide/accounts-billing): cuentas de facturación y precios.
