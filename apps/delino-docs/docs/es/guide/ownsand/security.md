# Seguridad y datos

En esta página se explica cómo aísla OwnSand los sandboxes, dónde almacena los datos y cómo sustituir las credenciales.

## Aislamiento {#isolation}

- Cada sandbox es una máquina virtual independiente con su propio kernel, disco y memoria. El agente nunca ejecuta un comando de un sandbox directamente en el dispositivo.
- Los comandos tienen todos los permisos dentro del sandbox, pero ninguno en el dispositivo.
- Un sandbox no puede acceder al dispositivo, a otros sandboxes ni a sus redes privadas. Consulte [Redes](/es/guide/ownsand/networking#blocked).
- Un sandbox no recibe ninguna credencial del dispositivo ni de OwnSand.
- En Linux, el proceso de Firecracker de cada sandbox se ejecuta como un usuario independiente sin privilegios de root, dentro de una [jail](/es/guide/ownsand/linux-devices#jail). Para ello se necesita la versión 0.4.0 del agente o una posterior. Las versiones anteriores ejecutan Firecracker como root.

Se aplican las siguientes limitaciones:

- El agente se ejecuta con permisos de administrador porque inicia máquinas virtuales y configura reglas de red. Si ejecuta código que no es de confianza, utilice dispositivos que no se usen para nada más ni contengan datos importantes.
- Un sandbox con acceso saliente puede enviar a Internet todos los datos que contiene. Proporciónele solo los datos que necesita o utilice el modo de red `none`.
- Todas las personas con acceso a OwnSand, y todas las claves de API, pueden ejecutar comandos en todos los sandboxes de la organización, excepto en los que crea SandRun. Utilice organizaciones independientes para los equipos que no deban ver el trabajo de los demás.

## Dónde se almacenan los datos {#data}

| Datos                                                                              | Ubicación                                                                              |
| ---------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------- |
| Discos y memoria de los sandboxes                                                  | En el dispositivo, hasta que finalice el sandbox                                       |
| Instantáneas locales e imágenes base                                               | En el dispositivo, hasta que usted las elimine o retire el dispositivo                 |
| Instantáneas exportadas                                                            | En el almacenamiento en la nube de Delino (Cloudflare R2), hasta que usted las elimine |
| Salida de los comandos                                                             | En la memoria del dispositivo, hasta 10 minutos después de que finalice el comando     |
| Clave privada del dispositivo                                                      | Solo en el dispositivo                                                                 |
| Organización, miembros, roles y nombres de dispositivos y claves                   | Delino Accounts, OwnSand                                                               |
| Estado, recursos, etiquetas y marcas de tiempo de los sandboxes y las instantáneas | Plano de control de OwnSand. Los sandboxes finalizados se conservan durante 30 días    |
| Eventos de auditoría                                                               | Plano de control de OwnSand, durante 90 días                                           |
| Claves de API y tokens de registro                                                 | Plano de control de OwnSand, solo como hashes y prefijos cortos                        |

OwnSand no cifra los discos, las instantáneas ni las imágenes del dispositivo. Active el cifrado de disco del sistema operativo, como LUKS, FileVault o BitLocker.

## Qué datos salen de sus dispositivos {#transfer}

- **Datos de control:** El agente envía al plano de control el estado del dispositivo y de sus sandboxes: el nombre del host, el sistema operativo, la capacidad, la carga actual de la CPU y la memoria disponible, los resultados de las comprobaciones y los estados de los sandboxes. No envía comandos, salidas ni archivos.
- **Comandos, salidas y archivos:** Se transmiten al equipo que utiliza el sandbox. En una conexión directa, se cifran entre este equipo y el dispositivo, y Delino no los recibe.
- **Servidor de retransmisión:** Si no es posible establecer una conexión directa, el servidor de retransmisión reenvía los datos. Las conexiones con este servidor utilizan TLS, pero el servidor puede leer los datos que reenvía. No almacena los datos ni los escribe en los registros. Para no usarlo nunca, establezca `OWNSAND_TRANSPORT=peer-to-peer` para la CLI o `ownsand.TransportPeerToPeer` en el SDK de Go.
- **Instantáneas exportadas:** El dispositivo sube la instantánea completa. OwnSand nunca exporta una instantánea si nadie lo solicita.
- **Direcciones de red:** Para establecer una conexión directa, su equipo y el dispositivo intercambian sus direcciones IP a través del plano de control.

Los registros del agente y de la CLI no contienen comandos, salidas, contenido de archivos ni credenciales.

## Credenciales {#credentials}

| Credencial            | Formato                   | Vigencia                                                                                       | Permisos                                                          |
| --------------------- | ------------------------- | ---------------------------------------------------------------------------------------------- | ----------------------------------------------------------------- |
| Clave de API          | Empieza por `osk_`        | Hasta que se revoque. Una clave personal requiere además que su titular tenga acceso a OwnSand | Usar sandboxes, instantáneas y plantillas; consultar dispositivos |
| Token de registro     | Empieza por `ose_`        | Un solo uso, 24 horas como máximo                                                              | Añadir un dispositivo                                             |
| Clave del dispositivo | Archivo en el dispositivo | Hasta que se retire o restablezca el dispositivo                                               | Conectarse como este dispositivo                                  |

Para invitar a una persona a un equipo, el propietario o un administrador del equipo introduce su correo en **Configuración** → **Miembros** y comparte el enlace de invitación. El destinatario debe iniciar sesión con ese correo principal verificado y aceptar en 7 días.

Copie cada clave de API o token de registro nuevo cuando aparezca. Solo se muestra una vez.

### Sustituir una credencial {#rotate}

- **Clave de API:** Cree una clave nueva, actualice los programas y revoque la clave anterior. Encontrará los [pasos](/es/guide/ownsand/organizations#api-keys) en Organizaciones y acceso.
- **Token de registro o invitación:** Seleccione **Revocar** en la consola. No puede revocar un token que ya haya utilizado un dispositivo. En su lugar, retire el dispositivo.
- **Clave del dispositivo:** No puede sustituir solo la clave. [Retire el dispositivo](/es/guide/ownsand/manage-devices#remove), restablézcalo si es necesario y vuelva a registrarlo. El dispositivo perderá sus sandboxes, instantáneas locales e imágenes base.

### Si le roban una credencial

1. Revoque la clave de API o retire el dispositivo en la consola. OwnSand cierra las conexiones abiertas de la clave o del dispositivo. Solo su titular puede revocar una clave personal. Para detener la clave personal de otra persona, retírele el acceso a OwnSand o elimínela de la organización.
2. En la lista de sandboxes, active **Mostrar sandboxes finalizados**, busque los que no reconozca y elimínelos.
3. Sustituya todos los secretos que había en los sandboxes y las instantáneas. Cualquier persona con la clave podía leerlos.
4. Si un miembro ha dejado la organización, revoque las claves de API de la organización que conocía.

## Secretos en los sandboxes {#secrets}

- No incluya secretos en las etiquetas ni en los nombres de las plantillas y las claves de API.
- No incluya secretos en los argumentos de un comando ni en `--env`. Otros usuarios del mismo equipo pueden ver los argumentos de los procesos que usted ejecuta.
- Envíe los secretos como archivo: `delino ownsand file write <sandbox-id> /root/token --mode 0600 < token.txt`.
- Elimine los secretos del disco antes de crear una instantánea. Una instantánea también contiene los archivos escritos antes de crearla.

## Actualizaciones del agente y licencias {#updates}

El agente solo instala versiones con una firma válida y un hash correcto. La clave pública está integrada en el agente. Apple firma y notariza los ejecutables para macOS. Cada versión incluye un archivo `SHA256SUMS`.

La CLI y el SDK utilizan la licencia Apache 2.0. El agente del dispositivo y el programa auxiliar del sistema invitado incluido en las imágenes utilizan la Functional Source License (`FSL-1.1-ALv2`). Su organización es responsable de las licencias de los sistemas operativos y programas incluidos en sus imágenes.

## Notificar un problema de seguridad

No informe de un problema de seguridad en público. [Envíe un informe privado en GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Próximos pasos

- [Organizaciones y acceso](/es/guide/ownsand/organizations): roles y claves de API.
- [Redes](/es/guide/ownsand/networking): destinos bloqueados y reglas del cortafuegos.
