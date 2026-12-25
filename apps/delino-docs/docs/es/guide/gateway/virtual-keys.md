# Claves virtuales

Una clave virtual es el token que utiliza una aplicación para enviar solicitudes de inferencia. Funciona en un solo espacio de trabajo. Puedes limitarla, rotarla y revocarla sin cambiar la clave del proveedor.

Para emitir, rotar o derivar una clave, necesitas los permisos `manage` y `use` en el espacio de trabajo. Para modificar o revocar una clave, basta con `manage`.

## Emitir una clave

En la consola, abre **Claves virtuales** y selecciona **Emitir clave virtual**. Introduce un nombre y los límites opcionales y selecciona **Emitir clave virtual**.

Con la CLI:

```bash
printf '%s\n' '{
  "Name": "checkout-service",
  "Models": ["<upstream-model>"],
  "MicroUSD": 50000000,
  "ExpiresAt": "2027-06-30T00:00:00Z"
}' | delino-gateway rpc key.issue --input - --json
```

El resultado contiene `KeyID`, `VersionID` y `Token`. La puerta de enlace solo almacena un resumen criptográfico del token, así que cópialo ahora. El token empieza por `dgv_`.

| Campo       | Etiqueta de la consola              | Significado                                                                       |
| ----------- | ----------------------------------- | --------------------------------------------------------------------------------- |
| `Name`      | **Nombre**                          | Un nombre fácil de reconocer.                                                     |
| `Owner`     | **ID de cuenta de servicio**        | Usuario o cuenta de servicio titular de la clave. Por defecto, tú.                |
| `ExpiresAt` | **Caducidad**                       | Fin del periodo de validez, en formato RFC 3339. Por defecto, la clave no caduca. |
| `Models`    | **Modelos separados por comas**     | Modelos permitidos.                                                               |
| `Providers` | **Proveedores separados por comas** | Proveedores permitidos.                                                           |
| `Requests`  | **Límite de solicitudes**           | Número máximo de solicitudes durante la vigencia de la clave.                     |
| `Tokens`    | **Límite de tokens**                | Número máximo de tokens durante la vigencia de la clave.                          |
| `MicroUSD`  | **Presupuesto en micro-USD**        | Coste máximo durante la vigencia de la clave. 1 USD equivale a 1000000 micro-USD. |

- `Models` compara el ID del modelo en el proveedor, no el nombre del alias. Una clave que tenga el nombre del alias en esta lista no puede usar el alias.
- Si omites `Models` o `Providers`, la clave no añade ninguna restricción. Una lista vacía no permite nada.
- Un límite de cero indica que no hay límite. Los límites nunca se restablecen. Para establecer un presupuesto diario, semanal o mensual, usa una [política](/es/guide/gateway/policies#budgets).

Una clave solo funciona mientras su titular tenga el permiso `use` en el espacio de trabajo. Si el titular deja el equipo, las solicitudes realizadas con la clave reciben el código de estado 403. Para las aplicaciones, usa una [cuenta de servicio](/es/guide/gateway/access#service-accounts) como titular. La cuenta de servicio necesita el permiso `use`.

Para usar tus [propias cuentas](/es/guide/gateway/account-pools), emite y rota la clave tú mismo. Si otra persona emitió, rotó o derivó la clave para ti, la clave no puede usarlas.

## Modificar una clave

En la fila de la clave, selecciona **Editar**. Con la CLI, envía el `KeyID` y los campos que quieras modificar:

```bash
printf '%s\n' '{"KeyID":"<key-id>","MicroUSD":80000000}' |
  delino-gateway rpc key.update --input -
```

Los campos omitidos conservan su valor. La puerta de enlace comprueba los nuevos valores en la siguiente solicitud. No puedes modificar una clave revocada, caducada o efímera.

Para establecer límites de frecuencia, reglas de acceso y reglas de contenido para una sola clave, configura una [política de clave](/es/guide/gateway/policies).

## Rotar una clave {#rotate}

La rotación crea un nuevo token para la misma clave. Se conservan el ID de la clave, los límites y el uso registrado.

1. En la fila de la clave, selecciona **Rotar**. Introduce un periodo de solapamiento en segundos durante el cual también funcionará el token anterior. Con la CLI:

   ```bash
   printf '%s\n' '{"KeyID":"<key-id>","OverlapSeconds":3600}' |
     delino-gateway rpc key.rotate --input - --json
   ```

2. Copia el nuevo token en la aplicación.
3. Comprueba en **Claves virtuales** o con `key.list` que la nueva versión tenga una fecha y hora de último uso en `LastUsed`.

**Advertencia:** Sin un periodo de solapamiento, el token anterior deja de funcionar de inmediato.

Para finalizar el solapamiento antes de tiempo, revoca solo la versión anterior:

```bash
printf '%s\n' '{"KeyID":"<key-id>","VersionID":"<old-version-id>"}' |
  delino-gateway rpc key.revoke --input -
```

### Programar una rotación {#schedule}

La puerta de enlace puede rotar una clave en un momento determinado y guardar el nuevo token en un almacén de secretos. El operador registra el destino en la [opción de configuración `SECRET_STORES`](/es/guide/gateway/settings#secret-stores) con la finalidad `delivery`.

En la consola, selecciona **Inspeccionar** en la fila de la clave y luego **Programar rotación**. Con la CLI:

```bash
printf '%s\n' '{
  "KeyID": "<key-id>",
  "At": "2027-01-15T03:00:00Z",
  "Destination": "<store-ref>",
  "OverlapSeconds": 86400
}' | delino-gateway rpc key.schedule --input -
```

`key.list` muestra el estado de la rotación:

| Estado        | Significado                                                                                                         |
| ------------- | ------------------------------------------------------------------------------------------------------------------- |
| `scheduled`   | Aún no ha llegado el momento programado.                                                                            |
| `unconfirmed` | La puerta de enlace ha iniciado la entrega, pero no ha recibido confirmación. El nuevo token no funciona.           |
| `delivered`   | El almacén de secretos ha confirmado el nuevo token. Ya está activo y ha comenzado el solapamiento con el anterior. |
| `failed`      | La entrega ha fallado. El token anterior sigue funcionando, pero el nuevo no.                                       |
| `cancelled`   | Alguien ha cancelado la rotación o la clave ya no estaba activa.                                                    |

La puerta de enlace nunca envía el mismo token dos veces. Si el estado es `failed`, corrige el problema del almacén y programa una nueva rotación. Si el estado sigue siendo `unconfirmed`, cancela primero la rotación con **Cancelar rotación** o `key.cancel`. El valor del almacén dejará de ser válido: rota la clave y guarda el nuevo token.

## Revocar una clave

En la fila de la clave, selecciona **Revocar**. Con la CLI:

```bash
printf '%s\n' '{"KeyID":"<key-id>"}' | delino-gateway rpc key.revoke --input -
```

Todos los tokens de la clave y todas sus claves efímeras dejan de funcionar de inmediato y devuelven el código de estado 401. No puedes deshacer una revocación. La clave permanece en la lista y sus datos de uso siguen disponibles.

## Claves efímeras {#ephemeral}

Una clave efímera es una clave hija de una clave virtual. Proporciónasela a una tarea de corta duración en lugar de la clave principal. Su token empieza por `dge_`.

En la consola, selecciona **Inspeccionar** en la fila de la clave y luego **Emitir clave efímera**. Con la CLI:

```bash
printf '%s\n' '{
  "KeyID": "<parent-key-id>",
  "ExpiresAt": "2027-01-15T04:00:00Z",
  "Requests": 100
}' | delino-gateway rpc key.derive --input - --json
```

- `ExpiresAt` es obligatorio y no puede ser posterior a la fecha de caducidad de la clave principal.
- La clave hija no puede tener más modelos ni proveedores que la clave principal.
- El uso de la clave hija también se contabiliza para los límites de la clave principal.
- Con un `RunID`, la clave solo funciona para una [ejecución de agente](/es/guide/gateway/agent-runs).
- No puedes modificar ni rotar una clave efímera, ni derivar otra clave a partir de ella. Sí puedes revocarla.

## Pasos siguientes

- [Conectar una aplicación](/es/guide/gateway/applications) muestra dónde colocar el token.
- [Políticas y presupuestos](/es/guide/gateway/policies) explica cómo añadir límites de frecuencia y presupuestos.
