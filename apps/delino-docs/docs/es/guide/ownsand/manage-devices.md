# Administrar dispositivos

El propietario y los [administradores](/es/guide/ownsand/organizations#roles) de OwnSand pueden establecer los límites de un dispositivo, controlar sus actualizaciones y eliminarlo. Todas las personas con acceso a OwnSand pueden ver los dispositivos.

## Estados de los dispositivos

La lista de dispositivos de la consola y `delino ownsand device list` muestran estos estados:

| Estado       | Significado                                                                                                          |
| ------------ | -------------------------------------------------------------------------------------------------------------------- |
| En línea     | El agente está conectado. El dispositivo puede recibir sandboxes si sus límites lo permiten                          |
| Sin conexión | El agente no está conectado. Sus sandboxes aparecen como **Inaccesible** y el dispositivo no recibe nuevos sandboxes |
| Retirado     | El dispositivo se retiró de la organización                                                                          |

OwnSand marca un dispositivo como sin conexión cuando se cierra la conexión o cuando transcurren 45 segundos desde el último mensaje del agente. La página del dispositivo también muestra la capacidad del host, los sistemas operativos invitados que admite y la hora del último contacto.

Cuando un dispositivo está sin conexión, sus sandboxes pueden seguir ejecutándose. El agente aplica sus límites de tiempo incluso sin conexión. Cuando el dispositivo vuelve a conectarse, OwnSand muestra el estado real de cada sandbox.

## Establecer límites {#limits}

Los límites indican el total de recursos que pueden usar en conjunto todos los sandboxes del dispositivo. Los límites de un dispositivo nuevo son 0, por lo que no ejecuta ningún sandbox.

1. En la consola, abra **Dispositivos** y seleccione el dispositivo.
2. En **Límites**, cambie los valores.
3. Seleccione **Guardar límites**.

| Límite                      | Significado                                                                                          |
| --------------------------- | ---------------------------------------------------------------------------------------------------- |
| **Límite de vCPU**          | Total de vCPU. Ningún sandbox puede tener más vCPU que las indicadas por este valor                  |
| **Límite de memoria (MiB)** | Memoria total                                                                                        |
| **Límite de disco (GiB)**   | Tamaño total de los discos de los sandboxes                                                          |
| **Sobreasignación de vCPU** | Del 100 % al 400 % en incrementos del 25 %. OwnSand puede asignar este porcentaje del límite de vCPU |

- Elija límites que dejen memoria y espacio en disco para el sistema operativo del dispositivo. OwnSand no compara los límites que usted establece con la capacidad del host.
- Las instantáneas y las imágenes base no cuentan para el límite de disco, pero ocupan espacio en disco. Además del límite, OwnSand comprueba el espacio libre en disco que indica el dispositivo.
- Use la sobreasignación cuando los sandboxes estén inactivos la mayor parte del tiempo, por ejemplo, en el caso de los agentes de programación que esperan la respuesta de un modelo. La memoria y el disco no admiten sobreasignación.
- Puede establecer un límite inferior al uso actual. Los sandboxes actuales siguen funcionando y el dispositivo no recibe nuevos sandboxes hasta que se libera suficiente capacidad.
- Los sandboxes en los estados de creación, ejecución, pausa y eliminación consumen capacidad. Un sandbox en pausa conserva sus vCPU y su memoria.

## Vaciar un dispositivo {#drain}

OwnSand no tiene un interruptor para desactivar un dispositivo. Para impedir que reciba nuevos sandboxes, establezca los límites en 0:

1. Anote los límites actuales.
2. Establezca los límites de vCPU, memoria y disco en `0` y guárdelos. Los nuevos sandboxes se asignan a otros dispositivos.
3. Espere a que finalicen los sandboxes o elimínelos. Filtre la lista de sandboxes por dispositivo para verlos. La lista no muestra los sandboxes que crea SandRun. Espere a que finalicen o cancele su trabajo en SandRun.
4. Realice las tareas de mantenimiento.
5. Restablezca los límites a sus valores anteriores.

**Advertencia:** Al detener o reiniciar el agente, o al reiniciar el equipo, finalizan todos los sandboxes del dispositivo, incluidos los que están en pausa. Aparecen como **Con errores** con el motivo **Perdido en el dispositivo**. Las instantáneas se conservan.

## Actualizar el agente {#updates}

El agente puede actualizarse automáticamente. Descarga una versión firmada, comprueba la firma y el hash e instala la versión cuando el dispositivo no tiene sandboxes y no hay ninguna transferencia de instantáneas en curso. A continuación, el servicio inicia la nueva versión.

La política de la organización determina qué versión reciben los dispositivos. Un propietario o administrador puede cambiarla en **Configuración**, **General y política**, **Política de versión del agente**:

| Modo de actualización                | Efecto                                                                                                                                    |
| ------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------- |
| **Seguir la versión predeterminada** | Los dispositivos instalan la versión predeterminada que selecciona OwnSand. Es el modo predeterminado. Nunca instala una versión anterior |
| **Fijar una versión**                | Los dispositivos instalan la versión que usted indique, aunque sea anterior                                                               |
| **Suspender las actualizaciones**    | Los dispositivos conservan su versión                                                                                                     |

La versión predeterminada puede ser anterior a la versión más reciente publicada en GitHub. Si una versión se revoca por motivos de seguridad, los dispositivos que la usan reciben la versión predeterminada en todos los modos.

La lista de dispositivos muestra el estado de la actualización junto a la versión del agente:

| Estado                                         | Significado                                                                                                  |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| **Al día**                                     | No se necesita ninguna actualización                                                                         |
| **Descargando**                                | El agente está descargando y comprobando la versión                                                          |
| **En espera de inactividad**                   | La actualización está lista. El agente la instala cuando no queda ningún sandbox                             |
| **Instalando**                                 | El agente está instalando la actualización. El dispositivo no recibe sandboxes durante la instalación        |
| **Error de actualización**                     | Se produjo un error en la descarga, la comprobación o la instalación. El registro del agente indica la causa |
| **Versión revocada, en espera de inactividad** | La versión está revocada. El dispositivo no recibe nuevos sandboxes hasta que se instala la actualización    |

Si un dispositivo lleva más de 24 horas en espera de inactividad, OwnSand deja de enviarle nuevos sandboxes hasta que se instala la actualización. Los sandboxes con un TTL máximo finalizan en un plazo de 7 días como máximo. Un sandbox [sin TTL máximo](/es/guide/ownsand/sandboxes#no-maximum-ttl) puede retrasar la actualización durante más tiempo. Elimínelo para que el agente pueda instalar la actualización.

### Instalar una versión manualmente

En Linux y macOS, puede sustituir el ejecutable. Primero, [vacíe el dispositivo](#drain). A continuación, descargue la versión y compruebe su hash, como en la primera instalación, y ejecute:

```sh
sudo install -m 0755 <downloaded-file> /usr/local/bin/ownsand-agent
```

Reinicie el servicio con el comando para [Linux](/es/guide/ownsand/linux-devices#service) o [macOS](/es/guide/ownsand/macos-devices#service). El dispositivo sigue registrado y conserva sus imágenes e instantáneas.

En Windows, el servicio ejecuta su propia copia del agente. Vuelva a instalar el servicio con el nuevo archivo. En PowerShell como administrador:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
.\ownsand-agent.exe service install
sc.exe start ownsand-agent
```

Si usa [variables de entorno](/es/guide/ownsand/agent#environment-variables) del agente, vuelva a configurarlas antes de ejecutar `service install`.

## Eliminar un dispositivo {#remove}

1. En la consola, abra **Dispositivos** y seleccione el dispositivo.
2. En **Eliminar dispositivo**, seleccione **Eliminar dispositivo** y confirme la acción.

Al eliminar el dispositivo:

- Se revocan las credenciales del dispositivo.
- Se finalizan sus sandboxes con el motivo **Dispositivo retirado**.
- Se eliminan sus instantáneas y las plantillas que las usan. Se conservan las instantáneas exportadas y aquellas de las que otro dispositivo tiene una copia.
- Se indica al agente que elimine todos sus datos locales, incluidas las imágenes base. Si el dispositivo está sin conexión, el agente lo hace si vuelve a conectarse en un plazo de 1 año.

A continuación, desinstale el agente del dispositivo. En Linux:

```sh
sudo systemctl disable --now ownsand-agent
sudo rm /etc/systemd/system/ownsand-agent.service /usr/local/bin/ownsand-agent
sudo systemctl daemon-reload
```

En macOS:

```sh
sudo launchctl bootout system/io.delino.ownsand-agent
sudo rm /Library/LaunchDaemons/io.delino.ownsand-agent.plist /usr/local/bin/ownsand-agent
```

En Windows, en PowerShell como administrador:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
Remove-Item -Recurse "$env:ProgramFiles\OwnSand Agent"
```

## Restablecer un dispositivo {#reset}

`ownsand-agent reset --yes` elimina del equipo todos los sandboxes, las instantáneas, las imágenes base y la clave del dispositivo. No informa de ello a OwnSand. Úselo en estos casos:

- El dispositivo se eliminó de la organización hace más de 1 año o ya no puede conectarse.
- Quiere registrar el equipo en otra organización. Primero, elimínelo de su organización actual.

Detenga el servicio antes del restablecimiento:

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

Para volver a usar el equipo, regístrelo con un token nuevo, instale las imágenes base e inicie el servicio. OwnSand lo trata como un dispositivo nuevo, por lo que sus límites son 0.

## Pasos siguientes

- [Agente del dispositivo](/es/guide/ownsand/agent): comandos, variables y archivos.
- [Solución de problemas](/es/guide/ownsand/troubleshooting): dispositivos sin conexión y comprobaciones fallidas.
