# Vínculo con OwnSand

Una organización de SandRun ejecuta sus tareas en los dispositivos de una organización de OwnSand. El vínculo con OwnSand conecta ambas organizaciones mediante una clave de API de OwnSand.

Una organización de OwnSand solo puede vincularse a una organización de SandRun. Los miembros de ambas organizaciones se gestionan por separado, así que un miembro de SandRun no necesita una cuenta en OwnSand.

## Antes de empezar

- Debe ser propietario o administrador de la organización de SandRun.
- Necesita una organización de OwnSand con al menos un dispositivo y una cuenta de facturación. La [guía de inicio rápido de OwnSand](/es/guide/ownsand/quickstart) explica ambos requisitos.
- Un propietario o administrador de la organización de OwnSand debe crear la clave de API. Todas las claves de API de una organización de OwnSand tienen los mismos permisos, por lo que no hay que seleccionar ninguno.

Cree una clave independiente para SandRun. Así podrá revocarla sin afectar a otros programas.

## Crear el vínculo

1. En la [consola de OwnSand](https://ownsand.delino.io), abra **Claves de API** y seleccione **Crear clave de API**. Copie la clave.
2. Copie el ID de la organización de OwnSand. Es el UUID que aparece en la dirección de la consola de OwnSand después de `/orgs/`.
3. En la [consola de SandRun](https://sandrun.delino.io), abra **Integraciones** y seleccione **Vincular OwnSand**.
4. Introduzca el **ID de la organización de OwnSand** y la **Clave de API de OwnSand** y seleccione **Vincular**.

SandRun comprueba primero la clave con una llamada a OwnSand. Si OwnSand rechaza la clave o esta pertenece a otra organización, SandRun muestra el error y no guarda nada.

Cuando el vínculo está **Activo**, SandRun inicia los ejecutores para las solicitudes en espera y la página **Vista general** muestra los dispositivos.

## Estados del vínculo

| Estado        | Significado                                                                                                            |
| ------------- | ---------------------------------------------------------------------------------------------------------------------- |
| **Activo**    | SandRun puede crear entornos aislados.                                                                                 |
| **No válido** | OwnSand ha rechazado la clave guardada, por ejemplo, porque alguien la ha revocado. SandRun no inicia ningún ejecutor. |

Cuando el estado del vínculo es **No válido**, todas las páginas muestran el mensaje **Se ha detenido la asignación de solicitudes**. Las solicitudes nuevas y las que ya estaban en espera permanecen en la cola hasta que se agota su tiempo máximo de espera. Sustituya la clave para continuar.

## Sustituir la clave de API

Sustituya la clave si se ha revocado, si alguien que la conocía deja la organización o de forma periódica.

1. Cree una clave nueva en la consola de OwnSand.
2. En la consola de SandRun, abra **Integraciones** y seleccione **Reemplazar clave de API**. Introduzca la clave nueva y seleccione **Reemplazar clave**.
3. Compruebe que el vínculo esté **Activo**.
4. Revoque la clave anterior en la consola de OwnSand.

Siga los pasos en este orden. Las tareas en ejecución continúan cuando usted sustituye la clave. Si revoca primero la clave anterior, los comandos y las transferencias de archivos de las sesiones de desarrollo fallarán hasta que introduzca la clave nueva.

No puede cambiar la organización de OwnSand de un vínculo de esta manera. Para usar otra organización de OwnSand, elimine el vínculo y cree uno nuevo.

## Eliminar el vínculo

**Advertencia:** Esta acción detiene todas las tareas de la organización. SandRun finaliza todas las solicitudes en cola, en proceso de inicio y en ejecución, y elimina todos los ejecutores y la clave de API guardada.

1. Abra **Integraciones** y seleccione **Quitar vínculo**. Confirme la acción.
2. En la consola de OwnSand, revoque la clave de API que usaba SandRun.

SandRun elimina los entornos aislados antes de eliminar el vínculo. Si un dispositivo está desconectado, la eliminación puede fallar y aparecerá un mensaje que indica que está pendiente. Vuelva a intentarlo cuando el dispositivo vuelva a estar en línea.

Se conservan los perfiles de ejecutor, las instalaciones de GitHub y las integraciones de agentes. Los perfiles que usan una plantilla conservan el ID de la plantilla de la organización de OwnSand anterior, así que modifíquelos antes de usar un vínculo nuevo.

## Cómo usa SandRun los dispositivos

- OwnSand selecciona el dispositivo para cada ejecutor. SandRun no puede seleccionar un dispositivo por su nombre.
- SandRun contabiliza los recursos de todos los entornos aislados de la organización de OwnSand, incluidos los que hayan creado otras personas o programas. SandRun nunca elimina los entornos aislados que no ha creado.
- Puede cambiar los límites de los dispositivos y la sobreasignación de vCPU en la consola de OwnSand. SandRun muestra estos valores en **Grupo de dispositivos** en la página **Vista general**.
- Los entornos aislados de los ejecutores tienen las etiquetas `sandrun.organization-id`, `sandrun.runner-id` y `sandrun.runner-profile-id` en OwnSand.

**Advertencia:** Los miembros de la organización de OwnSand pueden ejecutar comandos en todos los entornos aislados, incluidos los de los ejecutores de SandRun. Conceda acceso a OwnSand solo a quienes estén autorizados a ver todas las tareas.

## Próximos pasos

- [Imágenes de ejecutor](/es/guide/sandrun/images)
- [Perfiles de ejecutor](/es/guide/sandrun/profiles)
