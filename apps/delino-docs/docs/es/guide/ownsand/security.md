# Seguridad y datos

En esta página se explica cómo aísla OwnSand los sandboxes, dónde almacena los datos y cómo sustituir las credenciales.

## Aislamiento {#isolation}

- Cada sandbox es una máquina virtual independiente con su propio kernel, disco y memoria. El agente nunca ejecuta un comando de un sandbox directamente en el dispositivo.
- Los comandos se ejecutan con todos los permisos en el sandbox. No tienen ningún permiso en el dispositivo.
- Un sandbox no puede acceder al dispositivo, a otros sandboxes ni a tus redes privadas. Consulta [Redes](/es/guide/ownsand/networking#blocked).
- Un sandbox no recibe ninguna credencial del dispositivo ni de OwnSand.

Se aplican las siguientes limitaciones:

- El agente se ejecuta con permisos de administrador porque inicia máquinas virtuales y configura reglas de red. En Linux, los procesos de Firecracker también se ejecutan como root en esta versión. Si ejecutas código que no es de confianza, utiliza dispositivos que no tengan otra función ni contengan datos importantes.
- Un sandbox con acceso saliente puede enviar a Internet todos los datos que contiene. Proporciónale solo los datos que necesita o utiliza el modo de red `none`.
- Cada miembro y cada clave de API pueden ejecutar comandos en todos los sandboxes de la organización. Utiliza organizaciones independientes para los equipos que no deban ver el trabajo de los demás.

## Dónde se almacenan los datos {#data}

| Datos                                                                              | Ubicación                                                                           |
| ---------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------- |
| Discos y memoria de los sandboxes                                                  | En el dispositivo, hasta que finalice el sandbox                                    |
| Instantáneas locales e imágenes base                                               | En el dispositivo, hasta que las elimines o retires el dispositivo                  |
| Instantáneas exportadas                                                            | En el almacenamiento en la nube de Delino (Cloudflare R2), hasta que las elimines   |
| Salida de los comandos                                                             | En la memoria del dispositivo, hasta 10 minutos después de que finalice el comando  |
| Clave privada del dispositivo                                                      | Solo en el dispositivo                                                              |
| Organización, miembros, roles y nombres de dispositivos y claves                   | Plano de control de OwnSand                                                         |
| Estado, recursos, etiquetas y marcas de tiempo de los sandboxes y las instantáneas | Plano de control de OwnSand. Los sandboxes finalizados se conservan durante 30 días |
| Eventos de auditoría                                                               | Plano de control de OwnSand, durante 90 días                                        |
| Claves de API, tokens de registro e invitaciones                                   | Plano de control de OwnSand, solo como hashes y prefijos cortos                     |

OwnSand no cifra los discos, las instantáneas ni las imágenes del dispositivo. Activa el cifrado de disco del sistema operativo, como LUKS, FileVault o BitLocker.

## Qué datos salen de tus dispositivos {#transfer}

- **Datos de control:** El agente envía al plano de control el estado del dispositivo y de sus sandboxes: el nombre del host, el sistema operativo, la capacidad, los resultados de las comprobaciones y los estados de los sandboxes. No envía comandos, salidas ni archivos.
- **Comandos, salidas y archivos:** Se transmiten al equipo que utiliza el sandbox. En una conexión directa, se cifran entre este equipo y el dispositivo, y Delino no los recibe.
- **Servidor de retransmisión:** Si no es posible establecer una conexión directa, el servidor de retransmisión reenvía los datos. Las conexiones con este servidor utilizan TLS, pero el servidor puede leer los datos que reenvía. No almacena los datos ni los escribe en los registros. Para impedir el uso del servidor de retransmisión, establece `OWNSAND_TRANSPORT=peer-to-peer`.
- **Instantáneas exportadas:** El dispositivo sube la instantánea completa. OwnSand nunca exporta una instantánea sin que se solicite.
- **Direcciones de red:** Para establecer una conexión directa, tu equipo y el dispositivo intercambian sus direcciones IP a través del plano de control.

Los registros del agente y de la CLI no contienen comandos, salidas, contenido de archivos ni credenciales.

## Credenciales {#credentials}

| Credencial            | Formato                   | Vigencia                                         | Permisos                                                          |
| --------------------- | ------------------------- | ------------------------------------------------ | ----------------------------------------------------------------- |
| Clave de API          | Empieza por `osk_`        | Hasta que la revoques                            | Usar sandboxes, instantáneas y plantillas; consultar dispositivos |
| Token de registro     | Empieza por `ose_`        | Un solo uso, 24 horas como máximo                | Añadir un dispositivo                                             |
| Enlace de invitación  | Enlace                    | Un solo uso, 7 días                              | Unirse a la organización con el rol de la invitación              |
| Clave del dispositivo | Archivo en el dispositivo | Hasta que se retire o restablezca el dispositivo | Conectarse como este dispositivo                                  |

La consola muestra cada clave de API, token o enlace una sola vez. Si pierdes alguno, crea uno nuevo.

### Sustituir una credencial {#rotate}

- **Clave de API:** Crea una clave nueva, actualiza los programas y revoca la clave anterior. Encontrarás los [pasos](/es/guide/ownsand/organizations#api-keys) en Organizaciones y acceso.
- **Token de registro o invitación:** Selecciona **Revocar** en la consola. No puedes revocar un token que ya haya utilizado un dispositivo. En su lugar, retira el dispositivo.
- **Clave del dispositivo:** No puedes sustituir solo la clave. [Retira el dispositivo](/es/guide/ownsand/manage-devices#remove), restablécelo si es necesario y vuelve a registrarlo. Perderá sus sandboxes, instantáneas locales e imágenes base.

### Si te roban una credencial

1. Revoca la clave de API o retira el dispositivo en la consola. OwnSand cierra las conexiones abiertas de la clave o del dispositivo.
2. Activa **Mostrar sandboxes finalizados** en la lista de sandboxes para buscar los que no reconozcas y elimínalos.
3. Sustituye todos los secretos que había en los sandboxes y las instantáneas. Una persona con la clave podría haberlos leído.
4. Si un miembro ha dejado la organización, revoca las claves de API que conocía.

## Secretos en los sandboxes {#secrets}

- No incluyas secretos en las etiquetas ni en los nombres de las plantillas y las claves de API.
- No incluyas secretos en los argumentos de un comando ni en `--env`. Otros usuarios del mismo equipo pueden ver los argumentos de tus procesos.
- Envía el secreto como archivo: `ownsand file write <sandbox-id> /root/token --mode 0600 < token.txt`.
- Elimina los secretos del disco antes de crear una instantánea. Una instantánea también contiene archivos anteriores al momento de su creación.

## Actualizaciones del agente y licencias {#updates}

El agente solo instala versiones con una firma válida y un hash correcto. La clave pública forma parte del agente. Apple firma y notariza los ejecutables para macOS. Cada versión incluye un archivo `SHA256SUMS`.

La CLI y el SDK utilizan la licencia Apache 2.0. El agente del dispositivo y el programa auxiliar del sistema invitado incluido en las imágenes utilizan la Functional Source License (`FSL-1.1-ALv2`). Tu organización es responsable de las licencias de los sistemas operativos y programas incluidos en sus imágenes.

## Notificar un problema de seguridad

No abras una incidencia pública. [Envía un informe privado en GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Próximos pasos

- [Organizaciones y acceso](/es/guide/ownsand/organizations): roles y claves de API.
- [Redes](/es/guide/ownsand/networking): destinos bloqueados y reglas del cortafuegos.
