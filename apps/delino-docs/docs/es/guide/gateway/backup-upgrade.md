# Copias de seguridad y actualización

Hay dos tipos de copias de seguridad. Una copia de seguridad de la base de datos guarda toda la instalación. Un archivo de un espacio de trabajo guarda la configuración y el uso de un espacio de trabajo para que puedas restaurarlo o trasladarlo.

|              | Copia de seguridad de la base de datos | Archivo de un espacio de trabajo                                          |
| ------------ | -------------------------------------- | ------------------------------------------------------------------------- |
| Se crea con  | Herramientas de PostgreSQL             | La consola o `backup.create`                                              |
| Contiene     | El estado completo                     | Configuración, registros de uso, presupuestos y roles                     |
| No contiene  | La clave de instalación                | Claves de proveedor utilizables, claves virtuales, sesiones y solicitudes |
| Se cifra con | La clave de instalación                | Una contraseña que eliges                                                 |
| Uso          | Recuperación del servidor              | Corregir un error en un espacio de trabajo o trasladarlo a otro           |

## Crear una copia de seguridad de la instalación {#database}

1. Crea una copia de seguridad de la base de datos de PostgreSQL todos los días, por ejemplo, con `pg_dump`. El estado se almacena en la tabla `delino_gateway_state`, cuyo contenido está cifrado.
2. Guarda `MASTER_KEY` en un lugar distinto. La copia de seguridad no sirve de nada sin la clave, y la clave permite acceder al contenido de la copia de seguridad.

### Recuperar la instalación {#disaster}

Una copia de seguridad de la base de datos refleja el estado en un momento del pasado. No incluye información sobre las claves que revocaste, las solicitudes que se ejecutaron ni los costes que se generaron después de crearla.

1. Restaura la base de datos y mantén la puerta de enlace inaccesible para las aplicaciones.
2. Inicia un solo proceso de la puerta de enlace con la misma `MASTER_KEY`. Comprueba `GET /readyz`.
3. Vuelve a revocar las claves, los roles y las cuentas de servicio que revocaste después de crear la copia de seguridad.
4. Compara el uso con los registros de los proveedores y ajusta los presupuestos para tener en cuenta los costes que faltan.
5. Envía una solicitud a través de un alias simulado. A continuación, habilita el acceso a la puerta de enlace.

## Archivar un espacio de trabajo {#archive}

Necesitas el permiso `manage_keys`. La contraseña debe tener entre 12 y 1024 bytes. Sin ella, no se puede abrir el archivo.

En la consola, abre **Configuración**, selecciona **Crear copia de seguridad** e introduce una contraseña. Copia el valor de `Archive`.

Con la CLI:

```bash
read -rs -p 'Backup password: ' backup_password
printf '%s' "$backup_password" | jq -Rs '{Password: .}' |
  delino-gateway rpc backup.create --input - --json > workspace-backup.json
```

El archivo JSON contiene el archivo del espacio de trabajo como texto en Base64. No contiene la contraseña. Las claves de proveedor del archivo también están cifradas con la clave de instalación y nunca se usan durante una restauración.

## Restaurar un espacio de trabajo {#restore}

La restauración requiere los permisos `manage` y `manage_keys`. Consta de dos pasos: una vista previa y una confirmación.

En la consola, abre la pestaña **Importación y copias de seguridad** y selecciona **Vista previa de la restauración**. Introduce la contraseña y el archivo, revisa los cambios y selecciona **Restaurar copia de seguridad**.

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
- Los registros de uso del archivo se añaden a los registros actuales.
- Los roles, las claves virtuales, los contadores de presupuesto y las reservas activas no cambian.
- Se eliminan las rutas que usan una clave de proveedor que se sustituyó o revocó después de crear la copia de seguridad. Vuelve a vincularlas.
- Los [grupos](/es/guide/gateway/account-pools#pool) de otras personas se quedan como están ahora. Si un grupo de otra persona se eliminó después de crear la copia de seguridad, ni el grupo ni las rutas hacia él vuelven.
- La restauración falla si una clave de proveedor actual pertenece a un proveedor que no figura en el archivo o que tiene una URL base distinta en él. Revoca primero esa clave.

Si otra persona modifica el espacio de trabajo entre los dos pasos, la puerta de enlace rechaza la confirmación. Genera una nueva vista previa. Si la contraseña es incorrecta, se devuelve el código `invalid_argument`.

### Trasladar un espacio de trabajo {#move}

Puedes restaurar un archivo en otro espacio de trabajo, incluso en otra instalación.

1. Detén el tráfico al espacio de trabajo de origen y [liquida](/es/guide/gateway/usage#settle) todas las solicitudes de resultado incierto. No se puede trasladar un archivo con reservas abiertas o solicitudes sin precio.
2. Crea el archivo.
3. Crea un espacio de trabajo. No debe tener proveedores, alias, claves de proveedor ni registros de uso.
4. Restaura el archivo en el nuevo espacio de trabajo. Añade `SourceWorkspace` con el ID del espacio de trabajo de origen en ambos pasos. La consola incluye el campo **ID del espacio de trabajo de origen para un destino vacío**.
5. Añade las claves de proveedor, vincula las rutas y emite nuevas claves virtuales. El archivo no las contiene.

La restauración también traslada los costes liquidados de los presupuestos. De forma predeterminada, no traslada ningún rol. Para copiar los roles, usa un equipo nuevo que solo tenga su espacio de trabajo predeterminado y añade `GrantMappings` en ambos pasos:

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

No se garantiza la compatibilidad entre versiones preliminares. Lee primero las notas de la [versión](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true).

1. Anota la versión actual con `delino-gateway version` y conserva el ejecutable o la imagen de esa versión.
2. Crea una copia de seguridad de la base de datos.
3. Prueba la nueva versión con una copia de la base de datos en un host independiente.
4. Detén **todos** los procesos de la puerta de enlace. No ejecutes dos versiones con la misma base de datos al mismo tiempo.
5. Instala la nueva versión e iníciala con la misma configuración.
6. Comprueba `GET /readyz`, inicia sesión en la consola y envía una solicitud a través de un alias simulado. Después, envía una solicitud a un proveedor real.

Si la nueva versión no funciona, detenla e inicia la versión anterior. Si la nueva versión ha modificado el estado almacenado de tal forma que la versión anterior no puede iniciarse, restaura la copia de seguridad de la base de datos y sigue las instrucciones de [Recuperar la instalación](#disaster).

## Pasos siguientes

- [Seguridad y datos](/es/guide/gateway/security) muestra qué contiene el estado.
