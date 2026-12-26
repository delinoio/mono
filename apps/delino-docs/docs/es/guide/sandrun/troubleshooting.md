# Solución de problemas

Busque el estado o el mensaje que ve. Las páginas **Solicitudes** y **Ejecutores** de la [consola de SandRun](https://sandrun.delino.io) muestran el **Motivo de finalización** de los trabajos que fallaron. En [Cola y ejecutores](/es/guide/sandrun/queue) se explican todos los estados y motivos.

## Configuración

| Mensaje o problema                                                                              | Causa y solución                                                                                                                                                                                 |
| ----------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)`                    | Usted introdujo otro tipo de clave. Cree una clave en la consola de OwnSand, no en SandRun.                                                                                                      |
| `invalid ownsand_api_key: OwnSand rejected the key`                                             | La clave es incorrecta o se revocó. Cree una clave nueva.                                                                                                                                        |
| `invalid ownsand_api_key: the key does not belong to OwnSand organization ...`                  | El ID de la organización y la clave pertenecen a organizaciones distintas.                                                                                                                       |
| `this OwnSand organization is already linked to another SandRun organization`                   | Una organización de OwnSand solo puede vincularse a una organización de SandRun. Elimine primero el otro vínculo.                                                                                |
| **Se ha detenido la asignación de solicitudes**                                                 | OwnSand rechazó la clave de API guardada. [Sustituya la clave](/es/guide/sandrun/ownsand-link).                                                                                                  |
| **No hay dispositivos** en **Grupo de dispositivos**                                            | La organización de OwnSand no tiene ningún dispositivo. [Añada un dispositivo](/es/guide/ownsand/quickstart).                                                                                    |
| `invalid state: unknown, expired, already used or created by another user or organization; ...` | El enlace de instalación de GitHub tiene más de 10 minutos o ya se utilizó. Vuelva a seleccionar **Conectar GitHub**.                                                                            |
| **No tiene permiso para realizar esta acción.** después de que GitHub le devuelva a la consola  | Su cuenta de GitHub no tiene acceso de administrador a la organización de GitHub. Una persona con ese acceso debe desinstalar la aplicación en GitHub y después seleccionar **Conectar GitHub**. |
| `the installation is on a personal account; ...`                                                | Instale la aplicación en una organización de GitHub.                                                                                                                                             |
| `the installation is linked to another SandRun organization`                                    | Desvincúlela primero de la otra organización de SandRun.                                                                                                                                         |
| `invalid source.ownsand_template_id: the linked OwnSand organization has no such template`      | El ID de la plantilla es incorrecto o la plantilla pertenece a otra organización de OwnSand. Introduzca el ID de la plantilla, no el de la instantánea.                                          |

## Una solicitud permanece en la cola

1. Si la consola muestra **Se ha detenido la asignación de solicitudes**, sustituya la clave de API de OwnSand.
2. En la página **Vista general**, revise el **Grupo de dispositivos**. Debe haber un dispositivo **En línea** con suficientes vCPU, memoria y espacio en disco disponibles para el perfil. Los entornos aislados que no creó SandRun también consumen recursos.
3. Para macOS, cuente los entornos aislados de macOS que hay en el Mac. El límite es de dos. Con una plantilla de macOS, solo puede ejecutarse un entorno aislado de ese origen, y el entorno a partir del cual usted creó la plantilla también cuenta. Consulte [Imágenes de ejecutor](/es/guide/sandrun/images).
4. Si un ejecutor permanece en el estado **Creando**, revise el estado de facturación en OwnSand. Si no tiene saldo ni una suscripción activa, OwnSand rechaza la creación de nuevos entornos aislados. La solicitud continúa cuando usted soluciona el problema de [facturación](/es/guide/accounts-billing/non-payment).
5. Si otras solicitudes tienen mayor prioridad, espere o cambie la prioridad en el perfil. El cambio solo se aplica a las solicitudes nuevas.

## Ningún dispositivo cumple los requisitos

Ningún dispositivo puede ejecutar el perfil, ni siquiera cuando está inactivo. Las causas habituales son:

- El perfil necesita más vCPU, memoria o espacio en disco de lo que permiten los límites de cada dispositivo.
- Usted no ha establecido límites para el dispositivo en OwnSand. Un dispositivo nuevo no ejecuta ningún entorno aislado hasta que un administrador establece los límites.
- El sistema operativo invitado es macOS, pero ningún Mac con chip de Apple tiene la imagen base de macOS.
- La plantilla procede de una instantánea que no se exportó y el dispositivo que contiene la instantánea ya no está disponible en la organización.
- La arquitectura de la plantilla es distinta de la de los dispositivos.

## Error al iniciar el ejecutor

SandRun lo intentó tres veces. La consola no muestra la causa detallada. Cree un entorno aislado a partir del mismo origen en OwnSand y compruebe lo siguiente:

1. La imagen tiene todas las [herramientas para este tipo de trabajo](/es/guide/sandrun/images).
2. El entorno aislado puede conectarse a internet y descargar archivos de `github.com`.
3. El disco del perfil es al menos tan grande como el de la plantilla y tiene espacio para el programa del ejecutor.
4. En las sesiones de desarrollo, la ruta del espacio de trabajo no corresponde a un archivo existente.
5. Si usa una plantilla de OwnSand, la plantilla sigue existiendo.

## GitHub Actions

| Problema                                                                                   | Causa y solución                                                                                                                                                                                                                                              |
| ------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| El trabajo está en la cola de GitHub, pero SandRun no muestra ninguna solicitud            | La aplicación no está instalada en el repositorio, `runs-on` contiene etiquetas distintas de una etiqueta de SandRun y `self-hosted`, ningún perfil tiene ese nombre o la instalación no está **Activa**. Corrija el problema y vuelva a ejecutar el trabajo. |
| Un ejecutor está **A la espera de tareas**, pero el trabajo permanece en la cola           | El grupo de ejecutores no permite el acceso al repositorio. Cambie el grupo en la configuración de la organización de GitHub.                                                                                                                                 |
| La solicitud está **Caducada** y el trabajo permanece en la cola                           | La solicitud esperó demasiado tiempo. Cancele el trabajo en GitHub y vuelva a ejecutarlo, o aumente el tiempo máximo de espera en cola del perfil.                                                                                                            |
| El trabajo se detiene y GitHub informa de que ha perdido la conexión con el ejecutor       | Revise el motivo de finalización del ejecutor. Si es `MAX_TTL_EXPIRED`, aumente el TTL máximo. Si es otro, revise el dispositivo.                                                                                                                             |
| Un paso falla con `command not found`                                                      | La herramienta no está en la imagen. Añádala a la [plantilla](/es/guide/sandrun/images) o instálela durante el trabajo.                                                                                                                                       |
| No puede guardar un perfil: `a previous runner profile still holds this GitHub label; ...` | Un ejecutor de un perfil anterior con este nombre sigue en ejecución. Espere a que termine y vuelva a intentarlo.                                                                                                                                             |

## CLI y sesiones de desarrollo

| Mensaje                                                                            | Causa y solución                                                                                                                                                                                                         |
| ---------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `not signed in: run 'delino login' or set SANDRUN_API_KEY`                         | La variable `SANDRUN_API_KEY` no está definida en este terminal.                                                                                                                                                         |
| `logto: the tenant endpoint and the application ID are required ...`               | `delino login` no está disponible en esta versión. Use una clave de API. Consulte la [Referencia de la CLI](/es/guide/sandrun/cli).                                                                                      |
| `unauthenticated: invalid personal API key`                                        | La clave es incorrecta, ha caducado o se revocó. Cree una clave nueva.                                                                                                                                                   |
| `permission_denied: a personal API key is accepted only on DevSessionService RPCs` | El comando requiere que usted inicie sesión. Use la consola.                                                                                                                                                             |
| `not_found: organization not found`                                                | La clave pertenece a otra organización o usted ya no es miembro. Compruebe `--org` y `SANDRUN_ORG`.                                                                                                                      |
| `this command needs an organization: ...`                                          | Ejecute `delino sandrun org use <organization-id>`.                                                                                                                                                                      |
| `no dev session profile is named "..."`                                            | Use uno de los nombres que muestra `delino sandrun session profiles`. Los perfiles de otros tipos de trabajo no aparecen ahí.                                                                                            |
| `the per-user dev session limit of the organization is reached`                    | Elimine una sesión que no necesite o pida a un administrador que aumente el límite.                                                                                                                                      |
| `the dev session is not RUNNING`                                                   | La sesión está en espera, se está iniciando, está en pausa o ha finalizado. Ejecute `delino sandrun session get <session-id>`. Para continuar una sesión en pausa, ejecute `delino sandrun session resume <session-id>`. |
| `only the session owner can run commands and transfer files`                       | No puede usar la sesión de otro miembro. Cree la suya.                                                                                                                                                                   |
| `the command could not start (program-not-found): ...`                             | El programa no está en la imagen o en `PATH`. Para comandos de shell, use `sh -c`.                                                                                                                                       |
| `rate limit exceeded; retry in ... s`                                              | Se han producido demasiados intentos fallidos con una clave de API. Compruebe la clave, espere y vuelva a intentarlo.                                                                                                    |

## Sincronización y descarga

| Mensaje                                                                   | Causa y solución                                                                                                                               |
| ------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `the local directory is not in a Git working tree`                        | `sync` solo funciona en un repositorio de Git. Si el directorio es nuevo, ejecute `git init`. No es necesario hacer un commit de los archivos. |
| `sandrun: sync needs git on the local machine`                            | Instale Git y asegúrese de que esté en `PATH`.                                                                                                 |
| `another sync is running in this dev session (the sync lock exists); ...` | Espere a que termine el otro proceso de `sync`. Si no hay ninguno en ejecución, añada `--force`.                                               |
| `sync limit exceeded (at most 100 MiB per file and 2 GiB in total): ...`  | Añada el archivo a `.gitignore` o descárguelo en la sesión mediante un comando.                                                                |
| `paths differ only in case, and the guest file system ignores case: ...`  | Cambie el nombre de uno de los archivos. macOS no puede guardar ambos.                                                                         |
| Falta un archivo en el espacio de trabajo                                 | Git lo ignora o está en un submódulo. `git status --ignored` muestra los archivos ignorados.                                                   |
| `the guest path ... does not exist`                                       | Las rutas relativas parten de la ruta del espacio de trabajo. Compruebe el archivo con `delino sandrun session exec <session-id> -- ls`.       |

## Servidor MCP

| Problema                                                    | Causa y solución                                                                                                                                                                                  |
| ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| El agente no encuentra `delino`                             | Use la ruta completa del programa en `command`.                                                                                                                                                   |
| Las herramientas devuelven `unauthenticated: not signed in` | El agente no pasó `SANDRUN_API_KEY` al servidor. Compruebe `env` o `env_vars` en la [configuración](/es/guide/sandrun/mcp) e inicie el agente en un terminal en el que esté definida la variable. |
| `exec` devuelve el nombre de la variable en `missing_env`   | La variable indicada en `--pass-env` no está definida en el entorno del servidor.                                                                                                                 |
| `transfer_status` devuelve `not_found`                      | El servidor se reinició o la transferencia es demasiado antigua. Vuelva a iniciar `sync` o `download`.                                                                                            |

## Obtener ayuda

Si el problema persiste, abra una incidencia en el [repositorio de Delino en GitHub](https://github.com/delinoio/mono/issues). Indique la versión de la CLI, el ID de la solicitud o del ejecutor y la hora. La página **Ejecutores** y `delino sandrun session get` muestran los ID. No incluya claves ni salidas con datos confidenciales.
