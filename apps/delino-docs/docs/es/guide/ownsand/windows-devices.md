# Dispositivos Windows

Un dispositivo Windows ejecuta sandboxes de Linux y de Windows con Hyper-V.

## Requisitos

| Elemento   | Requisito                                                                                                             |
| ---------- | --------------------------------------------------------------------------------------------------------------------- |
| Windows    | Windows Server o Windows 11 Pro, Enterprise o Education. Windows 11 Home no incluye Hyper-V                           |
| Procesador | x64. Los sandboxes de Windows y la creación de imágenes de Windows no funcionan en Windows en Arm                     |
| Hyper-V    | Habilitado                                                                                                            |
| Permisos   | Una consola con privilegios de administrador para todos los comandos del agente. El servicio se ejecuta como `SYSTEM` |
| Red        | Conexiones salientes a los hosts de la [tabla del firewall](/es/guide/ownsand/networking#firewall)                    |

Para habilitar Hyper-V, abre PowerShell como administrador, ejecuta el comando correspondiente a tu edición y reinicia el equipo.

En Windows 11:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

En Windows Server:

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## Instalar el agente

Realiza todos los pasos en PowerShell como administrador.

1. Crea una organización y vincula una cuenta de facturación. Encontrarás los pasos en la [guía de inicio rápido](/es/guide/ownsand/quickstart#create-an-organization).
2. Descarga `ownsand-agent-windows-amd64.exe` y `SHA256SUMS` de la [versión más reciente del agente de dispositivos](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Compara el hash con la entrada de `SHA256SUMS`:

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. Cambia el nombre del archivo y muévelo a una carpeta que solo los administradores puedan modificar. En los pasos siguientes se usa `ownsand-agent.exe` en la carpeta actual.

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. En la consola, abre **Tokens de inscripción** y selecciona **Crear token**. A continuación, inicia la inscripción del dispositivo, pega el token y pulsa Intro:

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. Instala al menos una de las imágenes base descritas en las secciones siguientes.
7. Instala e inicia el servicio:

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. Comprueba el dispositivo con `.\ownsand-agent.exe status`. El estado de la conexión es `connected` y el resultado de la comprobación `hyper-v` es `passed`.
9. En la consola, abre **Dispositivos**, selecciona el dispositivo y establece sus límites.

`service install` copia el agente en `C:\Program Files\OwnSand Agent`. El servicio ejecuta esta copia y las actualizaciones la reemplazan.

## Añadir la imagen base de Linux

El proceso de creación de la imagen se realiza mediante un script de shell. Ejecútalo en Linux, en un Mac o en WSL con Docker y usa la arquitectura `amd64`:

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

A continuación, copia `vmlinux` y `rootfs.ext4` al dispositivo. En PowerShell como administrador, ve a la carpeta que contiene los dos archivos y ejecuta:

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

Inscribe el dispositivo antes de crear esta carpeta. El proceso de inscripción crea el directorio de estado con los permisos de acceso adecuados.

Para usar una distribución completa de Linux, crea una [imagen de Linux más grande](/es/guide/ownsand/larger-linux-image).

## Añadir la imagen base de Windows {#windows-base-image}

El agente crea la imagen a partir de una ISO de instalación de Windows para x64. Debes proporcionar la ISO. Tu organización es responsable de cumplir los términos de licencia de Windows. Delino no proporciona ninguna ISO ni clave de producto.

1. En un equipo con Git y Go 1.26 o posterior, compila el programa auxiliar del sistema invitado a partir del código fuente de tu versión del agente. En un intérprete de comandos `bash`:

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. Copia `ownsand-guest.exe` en la carpeta del agente.
3. Crea la imagen:

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

Al finalizar, el comando muestra `Built the GUEST_OS_WINDOWS base image`. El agente en ejecución informa a OwnSand de la nueva imagen. No es necesario reiniciarlo.

| Parámetro        | Valor predeterminado                                    | Significado                                              |
| ---------------- | ------------------------------------------------------- | -------------------------------------------------------- |
| `--os`           | `windows` en un dispositivo Windows                     | Sistema operativo invitado                               |
| `--iso`          | Ninguno, obligatorio                                    | ISO de instalación                                       |
| `--edition`      | `1`                                                     | Índice o nombre de la edición de Windows en la ISO       |
| `--guest-binary` | `ownsand-guest.exe` junto al agente y después en `PATH` | Programa auxiliar del sistema invitado para Windows x64  |
| `--disk-gib`     | `32`, como mínimo `16`                                  | Tamaño del disco de la imagen                            |
| `--cpus`         | `2`                                                     | vCPU de la máquina virtual usada para crear la imagen    |
| `--memory-mib`   | `4096`                                                  | Memoria de la máquina virtual usada para crear la imagen |

Una ISO puede contener más de una edición. Por ejemplo, puede incluir una edición con escritorio y otra sin él. Para ver la lista de índices, monta la ISO y ejecuta este comando con la letra de su unidad:

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Un sandbox de Windows ejecuta los comandos como `LocalSystem`. Un sandbox creado a partir de una imagen de una edición de cliente de Windows necesita al menos 2 vCPU y 4096 MiB de memoria.

**Advertencia:** Los sandboxes de Windows no tienen acceso a la red en esta versión. Selecciona siempre **Sin red** en la consola o usa `--network none` en la CLI. OwnSand rechaza los sandboxes de Windows con acceso saliente.

## Servicio {#service}

| Tarea                    | Comando                                                      |
| ------------------------ | ------------------------------------------------------------ |
| Iniciar                  | `sc.exe start ownsand-agent`                                 |
| Detener                  | `sc.exe stop ownsand-agent`                                  |
| Consultar el registro    | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| Ver el estado del agente | `.\ownsand-agent.exe status`                                 |

El servicio se inicia con Windows y vuelve a iniciarse 5 segundos después de un fallo. Si no puede abrir su registro, escribe un error en el registro de eventos de aplicación de Windows con el origen `ownsand-agent`.

**Advertencia:** Al detener o reiniciar el servicio, se finalizan todos los sandboxes del dispositivo. Antes de realizar tareas programadas, [vacía el dispositivo](/es/guide/ownsand/manage-devices#drain).

## Límites

- El disco de un sandbox de Linux tiene un tamaño máximo de 2040 GiB.
- Hyper-V necesita un número par de MiB. Si solicitas una cantidad impar de memoria, OwnSand contabiliza 1 MiB adicional para el límite del dispositivo.
- Las instantáneas de los sandboxes en dispositivos Windows solo contienen el disco, no la memoria.

## Siguientes pasos

- [Gestionar dispositivos](/es/guide/ownsand/manage-devices): límites, actualizaciones y eliminación.
- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): conservar un disco preparado.
