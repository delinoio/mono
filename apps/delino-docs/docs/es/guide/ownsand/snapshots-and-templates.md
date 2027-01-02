# Instantáneas y plantillas

Una instantánea guarda el disco de un sandbox. Una plantilla asigna un nombre a una instantánea. Puede crear muchos sandboxes a partir de una sola instantánea o plantilla, y cada uno recibe su propia copia del disco.

Úselas para instalar las herramientas una sola vez y tenerlas listas en todos los sandboxes posteriores.

## Preparar una plantilla {#prepare}

Para este ejemplo necesita una [imagen de Linux con un gestor de paquetes](/es/guide/ownsand/larger-linux-image).

1. Cree un sandbox e instale sus herramientas:

   ```sh
   delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 4h
   delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y nodejs npm'
   ```

2. Elimine las credenciales y los datos a los que no deban tener acceso los futuros usuarios. Una instantánea contiene todos los archivos del disco.
3. Cree la instantánea:

   ```sh
   delino ownsand snapshot create <sandbox-id>
   ```

   La salida incluye un `snapshot_id` y el estado `SNAPSHOT_STATE_CREATING`.

4. Espere a que la instantánea esté lista. Vuelva a ejecutar este comando hasta que el estado sea `SNAPSHOT_STATE_READY`:

   ```sh
   delino ownsand snapshot get <snapshot-id>
   ```

5. Cree la plantilla:

   ```sh
   delino ownsand template create --snapshot <snapshot-id> --name node-tools
   ```

6. Cree sandboxes a partir de la plantilla. El disco debe tener al menos el mismo tamaño que el disco de la instantánea.

   ```sh
   delino ownsand sandbox create --template <template-id> --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 8h
   ```

Después puede eliminar el primer sandbox. La instantánea se conserva.

En la consola, abra el sandbox y seleccione **Crear instantánea**. Luego abra **Instantáneas**. Cada instantánea lista ofrece las acciones **Exportar**, **Crear plantilla** y **Eliminar**. La plantilla aparece en la lista **Plantillas** y está disponible como origen en el formulario **Crear un sandbox**.

## Qué contiene una instantánea {#contents}

- Una instantánea contiene el disco completo. Un sandbox nuevo creado a partir de ella arranca desde el disco, como cuando se enciende un equipo, así que al principio no hay ningún programa en ejecución.
- En un sandbox de Linux, `/tmp`, `/run` y `/dev/shm` se almacenan en la memoria, por lo que sus archivos desaparecen al volver a arrancar.
- Un sandbox en ejecución se pausa brevemente mientras el dispositivo copia el disco y luego reanuda su actividad. En dispositivos Linux en modo `OUTBOUND`, las instantáneas de solo disco ejecutan una sincronización de mejor esfuerzo y congelan el sistema de archivos raíz del invitado mediante `ownsand-guest`. Esto requiere una imagen de Linux con un asistente invitado compatible; de lo contrario, la captura falla con `FAILED_PRECONDITION`. Aún pueden faltar archivos que un programa no haya escrito todavía en el disco. Para garantizar coherencia a nivel de aplicación en bases de datos, detenga primero el programa.
- Puede crear una instantánea de un sandbox en ejecución o en pausa.

### Estado de la memoria

En el caso de un sandbox con el modo de red `none` en un dispositivo Linux o un Mac, la instantánea también puede incluir la memoria. En ese caso, el nuevo sandbox reanuda la ejecución de los programas. Deben cumplirse todas estas condiciones:

- El nuevo sandbox se ejecuta en el dispositivo que creó la instantánea.
- Tiene el mismo número de vCPU, la misma cantidad de memoria y el mismo tamaño de disco que la instantánea, y usa el modo de red `none`.
- El hipervisor del dispositivo puede leer la memoria guardada.

Si no se cumple alguna de estas condiciones, OwnSand inicia el sandbox desde el disco de la forma habitual. El campo `restore_path` del sandbox indica qué ocurrió: `SANDBOX_RESTORE_PATH_MEMORY_STATE` o `SANDBOX_RESTORE_PATH_DISK_COLD_BOOT`.

**Advertencia:** La memoria puede contener contraseñas y claves de los programas que se ejecutaron. Trate una instantánea de este tipo como un secreto.

## Instantáneas locales y exportadas {#export}

Una instantánea nueva permanece en el dispositivo que la creó. Solo este dispositivo puede crear sandboxes a partir de ella. Si usted la necesita en otros dispositivos, expórtela. OwnSand guardará una copia en el almacenamiento en la nube de Delino.

1. En la consola, abra **Instantáneas** y seleccione **Exportar**. En la CLI:

   ```sh
   delino ownsand snapshot export <snapshot-id>
   ```

2. Espere a que la consola muestre **Exportado**. En la CLI, el valor de `export_state` es `SNAPSHOT_EXPORT_STATE_EXPORTED`.
3. Cree un sandbox a partir de la instantánea o de su plantilla. Si el dispositivo seleccionado no tiene una copia, primero descarga la instantánea. El sandbox permanece en el estado de creación durante la descarga. La descarga debe finalizar en un plazo de 2 horas y antes de que venza el TTL máximo del sandbox, si lo tiene.

| Estado de exportación      | Significado                                                                                                                                            |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **Solo en su dispositivo** | La instantánea es local                                                                                                                                |
| **Exportando**             | El dispositivo está subiendo la instantánea                                                                                                            |
| **Exportado**              | La copia está completa                                                                                                                                 |
| **Error de exportación**   | La subida se interrumpió, por ejemplo, porque el dispositivo estaba desconectado o la exportación quedó incompleta durante 7 días. Vuelva a exportarla |

Antes de exportar, tenga en cuenta lo siguiente:

- Una instantánea exportada solo se puede ejecutar en dispositivos con el mismo sistema operativo y la misma arquitectura que el dispositivo original. Una instantánea de macOS también necesita un Mac compatible con su modelo de hardware.
- El tamaño de la exportación corresponde al tamaño total del disco, no solo a la parte utilizada. Una instantánea de un sandbox con un disco de 20 GiB ocupa al menos 20 GiB. Usted paga por el [almacenamiento](/es/guide/accounts-billing/prices) hasta que elimine la instantánea, y como mínimo por 24 horas en cada exportación. Para las plantillas que vaya a exportar, use un disco pequeño.
- El dispositivo necesita espacio libre en el disco para guardar una copia temporal durante la exportación o la descarga.
- Las exportaciones de instantáneas que quedan incompletas fallan automáticamente tras 7 días, y OwnSand limpia las partes subidas.
- Una instantánea exportada se conserva cuando se elimina su dispositivo. Una instantánea local se pierde al eliminar su dispositivo.

No puede eliminar solo la copia exportada. En su lugar, elimine la instantánea.

## Eliminar instantáneas y plantillas {#delete}

```sh
delino ownsand template delete <template-id>
delino ownsand snapshot delete <snapshot-id>
```

- No puede eliminar una instantánea mientras una plantilla la esté usando. Elimine primero la plantilla.
- No puede eliminar una instantánea ni una plantilla mientras un grupo precalentado activo la esté usando (`an active warm pool references this source`). Elimine primero el grupo precalentado.
- Al eliminar una plantilla, se conserva su instantánea.
- Los sandboxes que usted creó a partir de la instantánea siguen en ejecución.
- Si un dispositivo que tiene una copia está desconectado, eliminará la copia cuando vuelva a conectarse.

OwnSand no elimina automáticamente las instantáneas antiguas. Ocupan espacio en el disco del dispositivo, pero no cuentan para su límite de disco.

## Actualizar una plantilla

No puede modificar una plantilla ni cambiarle el nombre. En su lugar, cree un sandbox a partir de ella, modifíquelo y cree una nueva instantánea y una nueva plantilla. El nombre de una plantilla es único en la organización y tiene una longitud máxima de 100 bytes, así que use un nombre nuevo, como `node-tools-2`. Proporcione el nuevo ID a los programas que usan el ID de la plantilla.

## Próximos pasos

- [Sandboxes](/es/guide/ownsand/sandboxes): todas las opciones de creación.
- [SandRun](/es/guide/sandrun): use una plantilla para los ejecutores.
