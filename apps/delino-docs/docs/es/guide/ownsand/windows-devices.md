# Dispositivos Windows

Un dispositivo Windows ejecuta sandboxes de Linux y de Windows con Hyper-V.

## Requisitos

| Elemento   | Requisito                                                                                                             |
| ---------- | --------------------------------------------------------------------------------------------------------------------- |
| Windows    | Windows Server o Windows 11 Pro, Enterprise o Education. Windows 11 Home no incluye Hyper-V                           |
| Procesador | x64 o Arm64 (`amd64` o `arm64`). Los sandboxes de Windows y la creación de imágenes de Windows requieren x64          |
| Hyper-V    | Habilitado                                                                                                            |
| Permisos   | Una consola con privilegios de administrador para todos los comandos del agente. El servicio se ejecuta como `SYSTEM` |
| Red        | Conexiones salientes a los hosts de la [tabla del firewall](/es/guide/ownsand/networking#firewall)                    |

Para habilitar Hyper-V, abra PowerShell como administrador, ejecute el comando correspondiente a su edición y reinicie el equipo.

En Windows 11:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

En Windows Server:

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## Instalar el agente

Realice todos los pasos en PowerShell como administrador.

1. Siga el [paso 1](/es/guide/ownsand/quickstart#create-an-organization) y el [paso 2](/es/guide/ownsand/quickstart#link-billing) de la guía de inicio rápido para seleccionar su organización y vincular una cuenta de facturación.
2. Descargue `ownsand-agent-windows-amd64.exe` (o `ownsand-agent-windows-arm64.exe` en Windows para Arm) y `SHA256SUMS` de la [versión más reciente del agente de dispositivo](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Compare el hash con la entrada de `SHA256SUMS`. En Windows para Arm, sustituya `ownsand-agent-windows-amd64.exe` por `ownsand-agent-windows-arm64.exe` en este paso y en el siguiente:

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. Cambie el nombre del archivo y muévalo a una carpeta que solo los administradores puedan modificar. En los pasos siguientes se utiliza `ownsand-agent.exe` en la carpeta actual.

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. Ejecute este comando y mantenga la terminal abierta. Abra el enlace en su teléfono o equipo en un plazo de 10 minutos. Inicie sesión, seleccione la organización, compruebe el nombre del dispositivo e introduzca el código que aparece en la terminal para aprobar el registro:

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. Instale al menos una de las imágenes base de las secciones siguientes.
7. Instale e inicie el servicio:

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. Compruebe el estado del dispositivo con `.\ownsand-agent.exe status`. El estado de la conexión es `connected` y el resultado de la comprobación `hyper-v` es `passed`.
9. En la consola, abra **Dispositivos**, seleccione el dispositivo y establezca sus límites.

`service install` instala el iniciador de recuperación (`ownsand-service.exe`) y una copia versionada del agente en `C:\Program Files\OwnSand Agent`. El servicio inicia dicho iniciador y las actualizaciones reemplazan la carga útil del agente.

## Añadir la imagen base de Linux

Para utilizar la [imagen que proporciona Delino](/es/guide/ownsand/base-images#download-the-linux-image), ejecute `.\ownsand-agent.exe image install` y pase a la sección sobre [la imagen base de Windows](#windows-base-image) si la necesita.

También puede crear una imagen pequeña con un script de shell. Ejecútelo en Linux, en un Mac o en WSL con Docker y utilice la arquitectura `amd64` (o `arm64` en Windows para Arm):

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

A continuación, copie `vmlinux` y `rootfs.ext4` en el dispositivo. En PowerShell como administrador, vaya a la carpeta que contiene los dos archivos y ejecute:

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

Registre el dispositivo antes de crear esta carpeta, ya que durante el registro se crea el directorio de estado con los permisos de acceso correctos.

Para utilizar una distribución completa de Linux, cree una [imagen de Linux más grande](/es/guide/ownsand/larger-linux-image).

## Añadir la imagen base de Windows {#windows-base-image}

El agente crea la imagen a partir de una ISO de instalación de Windows para x64. Usted debe proporcionar la ISO. Su organización es responsable de cumplir los términos de la licencia de Windows. Delino no proporciona una ISO ni una clave de producto.

1. En un equipo con Git y Go 1.26.1 o posterior, compile el programa auxiliar del sistema invitado a partir del código fuente de su versión del agente. En un shell `bash`:

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. Copie `ownsand-guest.exe` en la carpeta del agente.
3. Cree la imagen:

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

Al finalizar, el comando muestra `Built the Windows base image`. El agente en ejecución informa a OwnSand de la nueva imagen. No es necesario reiniciarlo.

| Opción           | Valor predeterminado                                                               | Significado                                             |
| ---------------- | ---------------------------------------------------------------------------------- | ------------------------------------------------------- |
| `--os`           | `windows` en un dispositivo Windows                                                | Sistema operativo invitado                              |
| `--iso`          | Ninguno, obligatorio                                                               | ISO de instalación                                      |
| `--edition`      | `1`                                                                                | Índice o nombre de la edición de Windows en la ISO      |
| `--guest-binary` | `ownsand-guest.exe` en la carpeta del agente y, si no se encuentra allí, en `PATH` | Programa auxiliar del sistema invitado para Windows x64 |
| `--disk-gib`     | `32`, como mínimo `16`                                                             | Tamaño del disco de la imagen                           |
| `--cpus`         | `2`                                                                                | vCPU de la máquina virtual para crear la imagen         |
| `--memory-mib`   | `4096`                                                                             | Memoria de la máquina virtual para crear la imagen      |

Una ISO puede contener varias ediciones, por ejemplo, una con escritorio y otra sin él. Para ver la lista de índices, monte la ISO y ejecute este comando con la letra de la unidad correspondiente:

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Un sandbox de Windows ejecuta los comandos como `LocalSystem`. Un sandbox creado a partir de una imagen de una edición de cliente de Windows necesita al menos 2 vCPU y 4096 MiB de memoria.

**Advertencia:** Los sandboxes de Windows no tienen acceso a la red en esta versión. En la consola, el formulario **Crear un sandbox** selecciona **Sin red** para la imagen base de Windows y las instantáneas de Windows. Para una plantilla de un sandbox de Windows, seleccione usted **Sin red**. En la CLI, utilice `--network none`. OwnSand rechaza los sandboxes de Windows con acceso saliente a la red.

## Servicio {#service}

| Tarea                          | Comando                                                      |
| ------------------------------ | ------------------------------------------------------------ |
| Iniciar                        | `sc.exe start ownsand-agent`                                 |
| Detener                        | `sc.exe stop ownsand-agent`                                  |
| Leer el registro               | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| Consultar el estado del agente | `.\ownsand-agent.exe status`                                 |

El servicio se inicia con Windows y se reinicia 5 segundos después de un fallo. Si no puede abrir su registro, escribe un error en el registro de eventos de aplicación de Windows con el origen `ownsand-agent`.

**Advertencia:** De forma predeterminada, al detener o reiniciar el servicio se finalizan todos los sandboxes del dispositivo, incluidos los [sandboxes en pausa](/es/guide/ownsand/sandboxes#pause). Antes de realizar tareas programadas, [vacíe el dispositivo](/es/guide/ownsand/manage-devices#drain).

## Límites

- El disco de un sandbox de Linux puede tener un tamaño máximo de 2040 GiB.
- Hyper-V requiere que la cantidad de memoria en MiB sea un número par. Si solicita una cantidad impar, OwnSand contabiliza 1 MiB adicional para el límite del dispositivo.
- Las instantáneas de los sandboxes en dispositivos Windows solo contienen el disco, no la memoria.

## Pasos siguientes

- [Administrar dispositivos](/es/guide/ownsand/manage-devices): límites, actualizaciones y eliminación.
- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): conservar un disco preparado.
