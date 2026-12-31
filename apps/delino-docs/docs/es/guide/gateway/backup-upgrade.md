# Copias de seguridad y actualización

Hay dos tipos de copias de seguridad. Una copia de seguridad de la base de datos guarda toda la instalación. Un archivo de un espacio de trabajo guarda la configuración y el uso de un espacio de trabajo para que usted pueda restaurarlo o trasladarlo.

|              | Copia de seguridad de la base de datos | Archivo de un espacio de trabajo                                          |
| ------------ | -------------------------------------- | ------------------------------------------------------------------------- |
| Se crea con  | Herramientas de PostgreSQL             | La consola o `backup.create`                                              |
| Contiene     | El estado completo                     | Configuración, registros de uso, presupuestos y roles                     |
| No contiene  | La clave de instalación                | Claves de proveedor utilizables, claves virtuales, sesiones y solicitudes |
| Se cifra con | La clave de instalación                | Una contraseña que usted elige                                            |
| Uso          | Recuperación del servidor              | Corregir un error en un espacio de trabajo o trasladarlo a otro           |

## Crear una copia de seguridad de la instalación {#database}

1. Cree una copia de seguridad de la base de datos de PostgreSQL todos los días, por ejemplo, con `pg_dump`. El estado se almacena en la tabla `delino_gateway_state`, cuyo contenido está cifrado.
2. Guarde `MASTER_KEY` en un lugar distinto. La copia de seguridad no sirve de nada sin la clave, y con la clave se puede leer su contenido.

### Recuperar la instalación {#disaster}

Una copia de seguridad de la base de datos refleja el estado en un momento del pasado. No incluye información sobre las claves que usted revocó, las solicitudes que se ejecutaron ni los costes que se generaron después de crearla.

1. Restaure la base de datos y mantenga la puerta de enlace inaccesible para las aplicaciones.
2. Inicie un solo proceso de la puerta de enlace con la misma `MASTER_KEY`. Compruebe `GET /readyz`.
3. Vuelva a revocar las claves, los roles y las cuentas de servicio que revocó después de crear la copia de seguridad.
4. Compare el uso con los registros de los proveedores y ajuste los presupuestos para tener en cuenta los costes que faltan.
5. Envíe una solicitud a través de un alias simulado. Después, vuelva a dar acceso a la puerta de enlace.

## Archivar un espacio de trabajo {#archive}

Necesita los permisos `view` y `manage_keys`. La contraseña debe tener entre 12 y 1024 bytes. Sin ella, no se puede abrir el archivo.

Si una tarea de copia de seguridad usa una cuenta de servicio sin el permiso `view`, use `service.create` para crear una cuenta de reemplazo con `view` y `manage_keys`. Actualice `DELINO_GATEWAY_TOKEN` en la tarea y compruebe que puede crear un archivo. Antes de revocar la cuenta anterior, migre los demás programas que usen su token y sustituya las claves virtuales que le pertenezcan.

En la consola, abra **Configuración**, seleccione **Crear copia de seguridad** e introduzca una contraseña. Copie el valor de `Archive`.

Con la CLI:

```bash
read -rs -p 'Backup password: ' backup_password
printf '%s' "$backup_password" | jq -Rs '{Password: .}' |
  delino-gateway rpc backup.create --input - --json > workspace-backup.json
```

El archivo JSON contiene el archivo del espacio de trabajo como texto en Base64. No contiene la contraseña. Las claves de proveedor del archivo también están cifradas con la clave de instalación y nunca se usan durante una restauración.

Un archivo puede tener hasta 63 MiB de texto Base64. Si el espacio de trabajo tiene más datos, `backup.create` falla con el código `resource_exhausted` y el mensaje `archive_too_large`. Haga en su lugar una [copia de seguridad de la base de datos](#database).

## Restaurar un espacio de trabajo {#restore}

La restauración requiere los permisos `manage` y `manage_keys`. Consta de dos pasos: una vista previa y una confirmación.

Una solicitud de `backup.restore` puede tener hasta 64 MiB, lo que admite cualquier archivo que devuelva `backup.create`. La puerta de enlace rechaza una solicitud mayor con el código `resource_exhausted` y no cambia nada.

En la consola, abra la pestaña **Importación y copias de seguridad** y seleccione **Previsualizar restauración**. Introduzca la contraseña y el archivo, revise los cambios y seleccione **Restaurar copia de seguridad**.

Con la CLI:

```bash
preview="$(printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json '{Password: ., Archive: $backup[0].Archive}' |
  delino-gateway rpc backup.restore --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'

confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json --arg confirm "$confirmation" \
    '{Password: ., Archive: $backup[0].Archive, Confirmation: $confirm}' |
  delino-gateway rpc backup.restore --input -
unset backup_password
```

En el mismo espacio de trabajo, la restauración tiene los siguientes efectos:

- La configuración del archivo sustituye a la configuración actual.
- Los registros de uso del archivo se añaden a los actuales.
- Los roles, las claves virtuales, los contadores de presupuesto y las reservas activas no cambian.
- Se eliminan las rutas que usan una clave de proveedor que se sustituyó o revocó después de crear la copia de seguridad. Vuelva a vincularlas.
- Los [grupos](/es/guide/gateway/account-pools#pool) de otras personas se quedan como están ahora. Si un grupo de otra persona se eliminó después de crear la copia de seguridad, no se restauran ni el grupo ni las rutas hacia él.
- La restauración falla si una clave de proveedor actual pertenece a un proveedor que no figura en el archivo o que tiene una URL base distinta en él. Antes, revoque esa clave.

Si otra persona modifica el espacio de trabajo entre los dos pasos, la puerta de enlace rechaza la confirmación. Genere una nueva vista previa. Si la contraseña es incorrecta, se devuelve el código `invalid_argument`.

### Trasladar un espacio de trabajo {#move}

Puede restaurar un archivo en otro espacio de trabajo, incluso en otra instalación.

1. Detenga el tráfico al espacio de trabajo de origen y [liquide](/es/guide/gateway/usage#settle) todas las solicitudes de resultado incierto. No se puede trasladar un archivo con reservas abiertas o solicitudes sin precio.
2. Cree el archivo.
3. Cree un espacio de trabajo. No debe tener proveedores, alias, claves de proveedor ni registros de uso.
4. Restaure el archivo en el nuevo espacio de trabajo. Añada `SourceWorkspace` con el ID del espacio de trabajo de origen en ambos pasos. La consola incluye el campo **ID del espacio de trabajo de origen para un destino vacío**.
5. Añada las claves de proveedor, vincule las rutas y emita nuevas claves virtuales. El archivo no las contiene.

La restauración también traslada los costes liquidados de los presupuestos. De forma predeterminada, no traslada ningún rol. Para copiar los roles, use un equipo nuevo que solo tenga su espacio de trabajo predeterminado y añada `GrantMappings` en ambos pasos:

```json
[
  {
    "SourceUser": "<old-user-id>",
    "SourceScope": "<old-team-or-organization-id>",
    "Role": "member",
    "User": "<new-user-id>"
  }
]
```

La persona ya debe tener una cuenta en la nueva instalación y no debe tener acceso al nuevo equipo.

## Actualizar {#upgrade}

No se garantiza la compatibilidad entre versiones preliminares. Lea primero las notas de la [versión](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true).

La versión 0.9.0 y las posteriores comprueban al arrancar los registros almacenados de enrutamiento, cuentas y supervisión, y no arrancan si algún registro está incompleto o no es válido. Antes de actualizar desde una versión anterior, [liquide todas las solicitudes de resultado incierto](/es/guide/gateway/usage#settle).

1. Anote la versión actual con `delino-gateway version` y conserve el ejecutable o la imagen de esa versión.
2. Cree una copia de seguridad de la base de datos.
3. Pruebe la nueva versión con una copia de la base de datos en un host independiente.
4. Detenga **todos** los procesos de la puerta de enlace. Nunca ejecute dos versiones a la vez con la misma base de datos.
5. Instale la nueva versión e iníciela con la misma configuración.
6. Compruebe `GET /readyz`, inicie sesión en la consola y envíe una solicitud a través de un alias simulado. Después, envíe una solicitud a un proveedor real.

Si la nueva versión no funciona, deténgala e inicie la versión anterior. Si la nueva versión ha modificado el estado almacenado de tal forma que la versión anterior no puede iniciarse, restaure la copia de seguridad de la base de datos y siga las instrucciones de [Recuperar la instalación](#disaster).

## Pasos siguientes

- [Seguridad y datos](/es/guide/gateway/security) describe qué contiene el estado.
