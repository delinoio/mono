# Imágenes base

Una imagen base es el disco a partir del cual se inicia un nuevo sandbox. Cada dispositivo tiene como máximo una imagen base de Linux, una de macOS y una de Windows. Tú las creas y permanecen en el dispositivo. Delino no proporciona imágenes y OwnSand no copia imágenes base de un dispositivo a otro.

## Imágenes disponibles

| Imagen  | Dispositivos          | Cómo obtenerla                                                                        | Tamaño mínimo del disco del sandbox |
| ------- | --------------------- | ------------------------------------------------------------------------------------- | ----------------------------------- |
| Linux   | Linux, macOS, Windows | Un script de compilación del repositorio de código fuente o tu propia imagen de disco | Tamaño de la imagen                 |
| macOS   | macOS                 | [`ownsand-agent image build`](/es/guide/ownsand/macos-devices#macos-base-image)       | 64 GiB de forma predeterminada      |
| Windows | Windows (x64)         | [`ownsand-agent image build`](/es/guide/ownsand/windows-devices#windows-base-image)   | 32 GiB de forma predeterminada      |

Cuando creas un sandbox, OwnSand copia la imagen en un disco del tamaño que solicitas y el sistema de archivos del sandbox se amplía hasta ese tamaño. El disco de un sandbox no puede ser más pequeño que la imagen.

## La imagen de Linux {#linux-image}

La imagen de Linux consta de dos archivos:

- `vmlinux` es un kernel de Linux sin comprimir para el procesador del dispositivo.
- `rootfs.ext4` es una imagen de disco con un único sistema de archivos ext4 y sin tabla de particiones. Su `/sbin/init` es el programa auxiliar de OwnSand para el sistema invitado.

El agente los lee de los siguientes directorios. Para usar otras rutas, define las variables `OWNSAND_AGENT_LINUX_KERNEL` y `OWNSAND_AGENT_LINUX_ROOTFS`.

| Dispositivo | Directorio                                                 |
| ----------- | ---------------------------------------------------------- |
| Linux       | `/var/lib/ownsand-agent/images/linux/`                     |
| macOS       | `/Library/Application Support/ownsand-agent/images/linux/` |
| Windows     | `C:\ProgramData\ownsand-agent\images\linux\`               |

### Crear la imagen pequeña

El script `build-image.sh` crea ambos archivos con Docker. Se ejecuta en Linux, macOS y WSL.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh <amd64|arm64> <output-directory> [size-in-MiB]
```

- El sistema de archivos raíz tiene un tamaño predeterminado de 256 MiB. El tercer argumento permite cambiar el tamaño.
- Usa la arquitectura del dispositivo. También puedes crear la imagen para la otra arquitectura, pero Docker necesita emulación y el proceso es más lento.
- El código fuente del kernel se conserva en `~/.cache/ownsand-kernel` y las compilaciones posteriores lo reutilizan. Para usar otro directorio, define `OWNSAND_KERNEL_CACHE`.

La imagen pequeña solo contiene BusyBox. No incluye Bash, gestor de paquetes, bibliotecas compartidas ni certificados TLS. Los programas que necesitan bibliotecas compartidas no se inician en ella. Para la mayoría de las tareas, usa una [imagen de Linux más grande](/es/guide/ownsand/larger-linux-image).

### Características de los sandboxes de Linux

Las siguientes características se aplican tanto a la imagen pequeña como a las imágenes más grandes:

- Los comandos se ejecutan como `root`. El programa auxiliar del sistema invitado es el proceso init, por lo que `systemd` y sus servicios no se ejecutan. Inicia los servicios que necesites con tu propio comando.
- El nombre de host es `sandbox`.
- `/tmp`, `/run` y `/dev/shm` residen en la memoria. Los archivos que contienen consumen memoria del sandbox y no se incluyen en las instantáneas del disco.
- La versión del kernel es la 6.18. Las imágenes no tienen módulos del kernel cargables, por lo que Docker y otros motores de contenedores no funcionan en un sandbox.

## Reemplazar una imagen {#replace-an-image}

Una imagen nueva solo afecta a los sandboxes nuevos. Los sandboxes, las instantáneas y las plantillas existentes conservan sus propios discos.

Para reemplazar la imagen de Linux en un dispositivo Linux, copia el archivo nuevo en el mismo directorio que el anterior y cámbiale el nombre. Así, un sandbox que se inicie en ese momento nunca leerá un archivo incompleto.

```sh
cd /
sudo install -m 0600 "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

Para reemplazar una imagen de macOS o Windows, vuelve a ejecutar `ownsand-agent image build`. El agente conserva la imagen anterior hasta que la nueva se haya iniciado una vez y esté completa. Si falla la creación, se sigue usando la imagen anterior.

Después de añadir la primera imagen de un tipo, el agente informa de ello a OwnSand sin necesidad de reiniciarse. Hasta que llegue el informe, los intentos de crear un sandbox fallan con el mensaje `the device has not built the base image`.

## Usar la misma imagen en varios dispositivos

OwnSand selecciona un dispositivo que tenga la imagen base solicitada, pero no compara el contenido de las imágenes. Si los dispositivos tienen imágenes de Linux distintas, un sandbox puede iniciarse con cualquiera de ellas.

- Copia los mismos archivos `vmlinux` y `rootfs.ext4` en todos los dispositivos que tengan la misma arquitectura.
- Como alternativa, crea una [plantilla](/es/guide/ownsand/snapshots-and-templates) a partir de un sandbox que hayas preparado y exporta su instantánea. Los demás dispositivos con el mismo sistema operativo y la misma arquitectura la descargarán cuando la necesiten.

## Pasos siguientes

- [Imágenes de Linux más grandes](/es/guide/ownsand/larger-linux-image): crea una imagen a partir de una distribución de Linux.
- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): instala herramientas en un sandbox y conserva el resultado.
