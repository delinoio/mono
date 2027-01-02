# Administrar dispositivos

El propietario y los [administradores](/es/guide/ownsand/organizations#roles) de OwnSand pueden establecer los límites de un dispositivo, controlar sus actualizaciones y eliminarlo. Todos los usuarios con acceso a OwnSand pueden ver los dispositivos.

## Estados de los dispositivos

La lista de dispositivos de la consola y `delino ownsand device list` muestran estos estados:

| Estado       | Significado                                                                                           |
| ------------ | ----------------------------------------------------------------------------------------------------- |
| En línea     | El agente está conectado. El dispositivo puede recibir sandboxes si sus límites lo permiten           |
| Sin conexión | El agente no está conectado. Sus sandboxes aparecen como **Inaccesible** y no recibe nuevos sandboxes |
| Eliminado    | El dispositivo se eliminó de la organización                                                          |

OwnSand marca un dispositivo como sin conexión cuando se cierra la conexión o cuando transcurren 45 segundos desde el último mensaje del agente. La página del dispositivo también muestra la capacidad del host, los sistemas operativos invitados que admite y la hora del último contacto. `delino ownsand device list` y `delino ownsand device get` también muestran la carga en tiempo real del host (`CPU_BUSY`, `AVAILABLE_MEMORY`) y si los trabajos nuevos están pausados localmente (`NEW_WORK_PAUSED`).

Cuando un dispositivo está sin conexión, sus sandboxes pueden seguir ejecutándose. El agente aplica sus límites de tiempo incluso sin conexión. Cuando el dispositivo vuelve a conectarse, OwnSand muestra el estado real de cada sandbox.

## Establecer límites {#limits}

Los límites indican el total de recursos que todos los sandboxes del dispositivo pueden usar en conjunto. Los límites de un dispositivo nuevo son 0, por lo que no ejecuta ningún sandbox.

1. En la consola, abra **Dispositivos** y seleccione el dispositivo.
2. En **Límites**, cambie los valores.
3. Seleccione **Guardar límites**.

| Límite                      | Significado                                                                                          |
| --------------------------- | ---------------------------------------------------------------------------------------------------- |
| **Límite de vCPU**          | Total de vCPU. Un sandbox nunca puede tener más vCPU de las que indica este valor                    |
| **Límite de memoria (MiB)** | Memoria total                                                                                        |
| **Límite de disco (GiB)**   | Tamaño total de los discos de los sandboxes                                                          |
| **Sobreasignación de vCPU** | Del 100 % al 400 % en incrementos del 25 %. OwnSand puede asignar este porcentaje del límite de vCPU |

- Elija límites que dejen memoria y espacio en disco para el sistema operativo del dispositivo. OwnSand no compara los límites que establezca con la capacidad del host.
- Las instantáneas y las imágenes base no cuentan para el límite de disco, pero ocupan espacio en disco. Además del límite, OwnSand comprueba el espacio libre en disco que indica el dispositivo.
- Use la sobreasignación cuando los sandboxes estén inactivos la mayor parte del tiempo, por ejemplo, en el caso de los agentes de programación que esperan la respuesta de un modelo. No se puede sobreasignar memoria ni espacio en disco.
- Puede establecer un límite inferior al uso actual. Los sandboxes existentes siguen ejecutándose y el dispositivo no recibe nuevos sandboxes hasta que haya suficiente capacidad libre.
- Los sandboxes consumen capacidad mientras se crean, se ejecutan, están en pausa o se eliminan. Un sandbox en pausa conserva sus vCPU y su memoria a menos que el agente [guarde su memoria en disco](/es/guide/ownsand/sandboxes#pause). Los sandboxes sin reclamar de los grupos precalentados también cuentan para los límites del dispositivo y ceden capacidad a las cargas de trabajo ordinarias.

## Vaciar un dispositivo {#drain}

La consola y la CLI no tienen ningún interruptor remoto para deshabilitar un dispositivo (las aplicaciones de escritorio locales, como Lino, pueden pausar los trabajos nuevos localmente en el dispositivo). Para impedir que reciba nuevos sandboxes de forma remota, establezca los límites en 0:

1. Anote los límites actuales.
2. Establezca los límites de vCPU, memoria y disco en `0` y guárdelos. Los nuevos sandboxes se asignan a otros dispositivos.
3. Espere a que finalicen los sandboxes o elimínelos. Filtre la lista de sandboxes por dispositivo para verlos. La lista no muestra los sandboxes que crea SandRun. Espere a que finalicen o cancele sus tareas en SandRun.
4. Realice las tareas de mantenimiento.
5. Restablezca los límites a sus valores anteriores.

**Advertencia:** Si detiene o reinicia el agente, o reinicia el equipo, finalizan todos los sandboxes excepto los que están en pausa y tienen un [estado de memoria completo guardado](/es/guide/ownsand/sandboxes#pause). Los sandboxes perdidos aparecen como **Con errores** con el motivo **Perdido en el dispositivo**. Las instantáneas se conservan.

## Actualizar el agente {#updates}

El agente puede actualizarse automáticamente. Descarga una versión firmada, verifica la firma y el hash e instala la versión cuando el dispositivo está inactivo. Un sandbox impide la actualización a menos que esté en pausa y tenga un estado de memoria completo guardado. Las transferencias y restauraciones de instantáneas también impiden la instalación. A continuación, el servicio inicia la nueva versión.

La política de la organización determina qué versión reciben los dispositivos. El propietario o un administrador puede cambiarla en **Configuración** → **General y política** → **Política de versión del agente**:

| Modo de actualización                | Efecto                                                                                                                                         |
| ------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| **Seguir la versión predeterminada** | Los dispositivos instalan la versión predeterminada que selecciona OwnSand. Este es el modo predeterminado. Nunca instala una versión anterior |
| **Fijar una versión**                | Los dispositivos instalan la versión que indique, aunque sea anterior                                                                          |
| **Suspender las actualizaciones**    | Los dispositivos conservan su versión                                                                                                          |

La versión predeterminada puede ser anterior a la última versión publicada en GitHub. Si se revoca una versión por motivos de seguridad, los dispositivos que tengan esa versión reciben la versión predeterminada en cualquier modo.

La lista de dispositivos muestra el estado de la actualización junto a la versión del agente:

| Estado                                         | Significado                                                                                                  |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| **Al día**                                     | No se necesita ninguna actualización                                                                         |
| **Descargando**                                | El agente está descargando y verificando la versión                                                          |
| **En espera de inactividad**                   | La actualización está lista. El agente la instala cuando el dispositivo está inactivo                        |
| **Instalando**                                 | El agente está instalando la actualización. El dispositivo no recibe sandboxes durante este tiempo           |
| **Error de actualización**                     | Se produjo un error en la descarga, la verificación o la instalación. El registro del agente indica la causa |
| **Versión revocada, en espera de inactividad** | La versión está revocada. El dispositivo no recibe nuevos sandboxes hasta que se instale la actualización    |

Si un dispositivo lleva más de 24 horas esperando a quedar inactivo, OwnSand no le envía nuevos sandboxes hasta que se instale la actualización. Los sandboxes con un TTL máximo finalizan en un plazo máximo de 7 días. Un sandbox [sin TTL máximo](/es/guide/ownsand/sandboxes#no-maximum-ttl) puede retrasar la actualización durante más tiempo. Elimínelo para que el agente pueda instalar la actualización.

### Instalar una versión manualmente

En Linux y macOS, puede sustituir el archivo ejecutable. Primero, [vacíe el dispositivo](#drain). A continuación, descargue la versión, verifique su hash como lo hizo en la primera instalación y ejecute:

```sh
sudo install -m 0755 <downloaded-file> /usr/local/bin/ownsand-agent
```

Reinicie el servicio con el comando para [Linux](/es/guide/ownsand/linux-devices#service) o [macOS](/es/guide/ownsand/macos-devices#service). El dispositivo permanece registrado y conserva sus imágenes e instantáneas.

En Windows, el servicio ejecuta su propia copia del agente. Vuelva a instalar el servicio con el archivo nuevo. En PowerShell como administrador:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
.\ownsand-agent.exe service install
sc.exe start ownsand-agent
```

Si usa las [variables de entorno](/es/guide/ownsand/agent#environment-variables) del agente, vuelva a configurarlas antes de ejecutar `service install`.

## Eliminar un dispositivo {#remove}

1. En la consola, abra **Dispositivos** y seleccione el dispositivo.
2. En **Eliminar dispositivo**, seleccione **Eliminar dispositivo** y confirme la acción.

Al eliminar un dispositivo:

- se revocan sus credenciales,
- finalizan sus sandboxes con el motivo **Dispositivo retirado**,
- se eliminan sus instantáneas y las plantillas que las usan. Se conservan las instantáneas exportadas y las instantáneas copiadas a otro dispositivo,
- se indica al agente que elimine todos sus datos locales, incluidas las imágenes base. Si el dispositivo está sin conexión, el agente elimina los datos cuando vuelve a conectarse en un plazo de 1 año.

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

`ownsand-agent reset --yes` elimina todos los sandboxes, las instantáneas, las imágenes base y la clave del dispositivo en el equipo. No notifica a OwnSand. Úselo en los siguientes casos:

- El dispositivo se eliminó de la organización hace más de 1 año o ya no puede conectarse.
- Quiere registrar el equipo en otra organización. Primero, elimínelo de su organización actual.

Detenga el servicio antes de restablecer el dispositivo:

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

Para volver a usar el equipo, [regístrelo](/es/guide/ownsand/quickstart#enroll-the-device), instale las imágenes base e inicie el servicio. OwnSand lo trata como un dispositivo nuevo, por lo que sus límites son 0.

## Próximos pasos

- [Agente del dispositivo](/es/guide/ownsand/agent): comandos, variables y archivos.
- [Solución de problemas](/es/guide/ownsand/troubleshooting): dispositivos sin conexión y comprobaciones fallidas.
