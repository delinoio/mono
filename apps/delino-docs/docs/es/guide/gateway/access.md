# Usuarios y acceso

Las personas y los programas administran la puerta de enlace con cuentas de la instalación. Estas cuentas son locales de tu instalación. No son cuentas de Delino.

## Ámbitos

- El **propietario de la instalación** es la cuenta que creó `bootstrap`. Solo esta cuenta puede crear organizaciones, crear tokens de recuperación, ver el registro de auditoría de toda la instalación y consultar el estado de Hybrid. No puedes transferir esta condición a otra cuenta.
- Una **organización** contiene equipos y un **equipo** contiene espacios de trabajo.
- Puedes asignar un rol en una organización o en un equipo. Un rol en una organización se aplica a todos sus equipos. Si una persona también tiene un rol en un equipo, en ese equipo se aplica el rol del equipo.

Los espacios de trabajo no tienen roles propios. Para separar los permisos de acceso, utiliza otro equipo.

## Roles {#roles}

| Permiso        | `viewer` | `member` | `admin` | `owner` | Permite                                                                                                                                  |
| -------------- | -------- | -------- | ------- | ------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| `view`         | Sí       | Sí       | Sí      | Sí      | Consultar la configuración, las solicitudes, el uso y el estado del sistema.                                                             |
| `use`          | No       | Sí       | Sí      | Sí      | Tener una clave virtual operativa, realizar simulaciones, usar el Playground e iniciar ejecuciones.                                      |
| `manage`       | No       | No       | Sí      | Sí      | Modificar alias, políticas, claves virtuales, modelos y alertas. Consultar el registro de auditoría.                                     |
| `manage_keys`  | No       | No       | Sí      | Sí      | Modificar proveedores y claves de proveedor, conectar cuentas propias y modificar grupos propios, crear y restaurar copias de seguridad. |
| `manage_roles` | No       | No       | Sí      | Sí      | Invitar a personas y asignar roles.                                                                                                      |

Un administrador solo puede asignar los roles `viewer` y `member`. Un propietario puede asignar todos los roles. No puedes cambiar tu propio rol y cada organización debe conservar al menos un propietario.

En la consola, abre **Acceso** para ver los miembros, los ámbitos, las cuentas de servicio y tus sesiones. En la CLI, `identity.list` muestra las organizaciones, los equipos, los espacios de trabajo, las personas y los roles que puedes ver, junto con sus ID.

## Crear un equipo o un espacio de trabajo

En **Acceso**, abre la pestaña **Organización y espacios de trabajo** y selecciona **+ Crear organización**, **+ Crear equipo** o **+ Crear espacio de trabajo**. Con la CLI:

```bash
printf '%s\n' '{"Name":"Research","Organization":"<organization-id>"}' |
  delino-gateway rpc team.create --input -
printf '%s\n' '{"Name":"Staging","Team":"<team-id>"}' |
  delino-gateway rpc workspace.create --input -
```

Cada equipo nuevo contiene un espacio de trabajo llamado `Default`. En esta versión, no puedes cambiar el nombre de una organización, un equipo o un espacio de trabajo ni eliminarlos.

Para trabajar en otro espacio de trabajo, selecciónalo en la lista **Espacio de trabajo** de la consola o configura `DELINO_GATEWAY_WORKSPACE` o `--workspace`.

## Invitar a una persona

1. En **Acceso**, selecciona **+ Invitar usuario**. Introduce la dirección de correo electrónico, el ID del equipo o de la organización y el rol. Con la CLI:

   ```bash
   printf '%s\n' '{"Email":"dev@example.org","Scope":"<team-id>","Role":"member"}' |
     delino-gateway rpc invite --input - --json
   ```

2. El resultado contiene un token de invitación que empieza por `dgi_`. La puerta de enlace no envía ningún correo electrónico. Entrega el token a la persona por un canal privado.
3. En un plazo de 24 horas, la persona debe abrir la consola, seleccionar **Aceptar un token de invitación** e introducir el token y una contraseña de al menos 12 caracteres.

Las invitaciones solo funcionan con direcciones de correo electrónico que no tengan una cuenta asociada. Si la persona ya tiene una cuenta, asígnale un rol en su lugar.

## Cambiar o quitar un rol

En la pestaña **Miembros y roles**, utiliza **Asignar rol**, **Transferir** o **Quitar rol** en la fila de la persona. Con la CLI:

```bash
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>","Role":"admin"}' |
  delino-gateway rpc role.bind --input -
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>"}' |
  delino-gateway rpc role.remove --input -
```

`team.transfer` traslada a una persona a otro equipo en un solo paso. Requiere `User`, el equipo actual en `Scope`, el nuevo equipo en `Team` y `Role`. La operación falla si la persona también tiene un rol en la organización o ya tiene acceso al nuevo equipo.

Cuando una persona pierde el permiso `use`, las claves virtuales de las que es propietaria dejan de funcionar. Emite nuevas claves con otro propietario antes de quitarle el rol.

## Cuentas de servicio {#service-accounts}

Utiliza una cuenta de servicio para la integración continua (CI), la automatización, los [agentes de IA](/es/guide/gateway/ai-agents) y las aplicaciones.

1. En la pestaña **Cuentas de servicio**, selecciona **+ Crear cuenta de servicio**. Con la CLI:

   ```bash
   printf '%s\n' '{
     "Name": "deploy",
     "Scope": "<team-id>",
     "Role": "admin",
     "Permissions": ["view", "use", "manage"]
   }' | delino-gateway rpc service.create --input - --json
   ```

2. Copia el token, que empieza por `dgsa_`. La puerta de enlace no volverá a mostrarlo.
3. Proporciónaselo al programa mediante `DELINO_GATEWAY_TOKEN`, junto con `DELINO_GATEWAY_WORKSPACE`.

- `Permissions` puede incluir `view`, `use`, `manage` y `manage_keys`, siempre que tanto el rol como tú tengáis esos permisos. Selecciona solo los que necesite el programa. Una cuenta de servicio no puede administrar personas, roles, equipos, espacios de trabajo, sesiones ni otras cuentas de servicio.
- La cuenta de servicio te pertenece. Si pierdes un permiso, la cuenta también lo pierde.
- `Scope` es el ID de una organización, un equipo o un único espacio de trabajo.
- `ExpiresAt` es opcional: indica una fecha y hora, como `2027-01-31T00:00:00Z`, que no puede estar a más de 365 días en el futuro. Si se omite, el token no caduca. `identity.list` muestra la fecha de caducidad.
- No puedes rotar el token. Para sustituirlo, crea una cuenta de servicio nueva, actualiza el programa y revoca la cuenta anterior con `service.revoke` y su `ID`. Las claves virtuales que pertenecen a la cuenta anterior dejan de funcionar al mismo tiempo.

## Sesiones y contraseñas

- Una sesión personal dura 12 horas. Recargar la página de la consola no prolonga la sesión. Tras iniciar sesión con una contraseña, la consola mantiene la sesión al recargar la página. Tras aceptar una invitación, restablecer la contraseña o iniciar sesión con OIDC, al recargar la página se vuelve a abrir la página de inicio de sesión.
- La pestaña **Mis sesiones** muestra tus sesiones. Selecciona **Revocar** para cerrar una. Las acciones de la CLI son `session.list` y `session.revoke`.
- No puedes cambiar una contraseña directamente. El propietario de la instalación crea un token de recuperación con **Recuperar** o `recover`, y el token empieza por `dgr_`. En un plazo de 15 minutos, la persona debe seleccionar **Restablecer contraseña con token de recuperación** en la página de inicio de sesión. El restablecimiento cierra todas las sesiones de la persona y elimina la vinculación con OIDC. Después, la persona debe [volver a confirmar sus cuentas](/es/guide/gateway/account-pools#manage).
- El propietario de la instalación también puede crear un token de recuperación para su propia cuenta mientras tenga una sesión iniciada. Sin una sesión y sin la contraseña, no hay posibilidad de recuperación. Guarda esta contraseña en un gestor de contraseñas.

## Iniciar sesión con OpenID Connect {#oidc}

El operador puede permitir el inicio de sesión con un token de ID de tu proveedor de identidad:

1. En cada proceso de la puerta de enlace, configura `OIDC_ISSUER` con el emisor HTTPS y `OIDC_CLIENT_ID` con el ID de cliente. Reinicia la puerta de enlace.
2. Cada persona debe iniciar sesión una vez con su contraseña y vincular la cuenta: en **Mis sesiones**, selecciona **Vincular OIDC** y pega un token de ID. La acción de la CLI es `oidc.link`.
3. A partir de ese momento, la persona puede seleccionar **OIDC** en la página de inicio de sesión y pegar un nuevo token de ID. La acción de la CLI es `oidc.login`.

El token debe estar destinado exclusivamente a este ID de cliente y contener una dirección de correo electrónico verificada que coincida con la de la cuenta. La puerta de enlace no redirige al proveedor de identidad: debes obtener el token de ID por tu cuenta. OIDC no crea cuentas.

## Registro de auditoría {#audit}

La puerta de enlace registra cada operación de administración, incluidas las operaciones de lectura y las rechazadas, con la hora, el actor, la acción, el destino, el resultado y el ID de la solicitud. No registra los datos de entrada.

- En la consola, abre **Estado** y luego **Registro de auditoría**. Con la CLI, utiliza `audit.list`. Necesitas el permiso `manage`.
- Para consultar el registro de toda la instalación, el propietario de la instalación utiliza `audit.list` sin especificar un espacio de trabajo:

  ```bash
  env -u DELINO_GATEWAY_WORKSPACE delino-gateway rpc audit.list --json
  ```

La puerta de enlace conserva las entradas durante 365 días. Puedes cambiar este plazo con el [ajuste `AUDIT_TTL`](/es/guide/gateway/settings).

## Próximos pasos

- [Claves virtuales](/es/guide/gateway/virtual-keys) explica cómo dar a las aplicaciones acceso a los modelos.
- [Seguridad y datos](/es/guide/gateway/security) enumera todas las credenciales y explica cómo rotarlas.
