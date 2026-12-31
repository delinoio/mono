# Imágenes de Linux más grandes

La imagen base pequeña de Linux no tiene gestor de paquetes ni bibliotecas compartidas. En esta página aprenderá a crear un sistema de archivos raíz a partir de una distribución de Linux, con los paquetes que elija, y a instalarlo en un dispositivo. [SandRun](/es/guide/sandrun) necesita una imagen de este tipo.

Solo tiene que crear el archivo `rootfs.ext4`. El kernel sigue siendo el archivo `vmlinux` que ya tiene el dispositivo.

## Requisitos de la imagen

- Un único sistema de archivos ext4 en un archivo, sin tabla de particiones.
- El programa auxiliar del sistema invitado de OwnSand como `/sbin/init`. OwnSand lo usa para ejecutar comandos y copiar archivos. Es un ejecutable estático de Linux, por lo que funciona en todas las distribuciones.
- La misma arquitectura que el dispositivo: `amd64` o `arm64`.
- `/etc/resolv.conf` como archivo normal, no como enlace simbólico. El programa auxiliar del sistema invitado escribe en él el servidor de nombres en cada arranque.
- Una entrada para `localhost` en `/etc/hosts`.

El ejemplo de esta página cumple todos estos requisitos y no necesita acceso de superusuario en su equipo.

## Antes de empezar

Necesita Git, Docker y Go 1.26.1 o una versión posterior. Si el dispositivo aún no tiene una imagen de Linux, primero [descargue o cree una](/es/guide/ownsand/base-images#linux-image). Necesita su archivo `vmlinux`.

Los comandos usan `amd64`. Si el dispositivo es `arm64`, sustituya `amd64` por `arm64` en cada comando.

## 1. Compile el programa auxiliar del sistema invitado {#build-the-guest-helper}

Use el código fuente de la versión del agente que se ejecuta en el dispositivo. `ownsand-agent version` muestra esa versión.

```sh
git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
mkdir ownsand-rootfs
cd ownsand-source
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ../ownsand-rootfs/ownsand-guest ./cmds/ownsand-guest
cp cmds/ownsand-guest/LICENSE ../ownsand-rootfs/LICENSE
cd ../ownsand-rootfs
```

`CGO_ENABLED=0` hace que el ejecutable sea estático. El programa auxiliar del sistema invitado usa la licencia Functional Source License y su archivo de licencia debe permanecer en la imagen.

## 2. Escriba el Dockerfile {#write-the-dockerfile}

Guarde este archivo como `Dockerfile` en el directorio `ownsand-rootfs`. Modifique la lista de paquetes según sus necesidades.

```dockerfile
FROM debian:trixie AS rootfs
RUN apt-get update \
  && apt-get install -y --no-install-recommends \
    bash build-essential ca-certificates curl git jq openssh-client \
    python3 tar unzip wget xz-utils zstd \
  && rm -rf /var/lib/apt/lists/*
COPY ownsand-guest /usr/sbin/ownsand-guest
COPY LICENSE /usr/share/licenses/ownsand-guest/LICENSE
RUN ln -sf ownsand-guest /usr/sbin/init && mkdir -p /var/lib/ownsand-guest

FROM debian:trixie AS image
ARG IMAGE_SIZE=4G
RUN apt-get update && apt-get install -y --no-install-recommends e2fsprogs
COPY --from=rootfs / /rootfs
RUN printf '127.0.0.1 localhost sandbox\n::1 localhost\n' > /rootfs/etc/hosts \
  && rm -f /rootfs/etc/resolv.conf && : > /rootfs/etc/resolv.conf \
  && truncate -s "$IMAGE_SIZE" /rootfs.ext4 \
  && mkfs.ext4 -q -F -L ownsand-root -d /rootfs /rootfs.ext4

FROM scratch
COPY --from=image /rootfs.ext4 /
```

La primera etapa define el contenido de la imagen. La segunda lo coloca en un sistema de archivos ext4. La última contiene solo el resultado.

Para usar otra distribución, modifique la primera etapa. En Debian, Ubuntu y Fedora, `/sbin` es un enlace a `/usr/sbin`, por lo que `/usr/sbin/init` también es `/sbin/init`. En una distribución donde `/sbin` sea un directorio independiente, cree en su lugar el enlace `/sbin/init`.

## 3. Cree la imagen {#build-the-image}

```sh
docker build --platform linux/amd64 --output type=local,dest=out .
```

El resultado es `out/rootfs.ext4`. Si `mkfs.ext4` muestra el mensaje `Could not allocate block`, el contenido no cabe. Especifique un tamaño mayor:

```sh
docker build --platform linux/amd64 --build-arg IMAGE_SIZE=8G --output type=local,dest=out .
```

`IMAGE_SIZE` también determina el tamaño mínimo del disco de un sandbox creado a partir de esta imagen, así que use un valor bajo. El sistema de archivos de cada sandbox se amplía hasta alcanzar el tamaño de disco que usted solicite.

## 4. Instale la imagen en el dispositivo {#install-the-image}

Copie `out/rootfs.ext4` al dispositivo e instálelo. Las rutas para macOS y Windows se indican en [Imágenes base](/es/guide/ownsand/base-images#linux-image).

En un dispositivo Linux:

```sh
sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
sudo install -m 0600 rootfs.ext4 /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

No es necesario reiniciar el agente. Los nuevos sandboxes usan la nueva imagen.

## 5. Pruebe la imagen {#test-the-image}

Cree un sandbox con un disco de tamaño igual o superior al de la imagen. El valor de `--disk` se expresa en GiB.

```sh
delino ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 2h
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'head -2 /etc/os-release; df -h /; git --version'
```

La salida muestra el nombre de la distribución, un sistema de archivos raíz de unos 10 GiB y la versión de Git. Para comprobar la red y el gestor de paquetes:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y --no-install-recommends file'
```

Si el sandbox termina en el estado `failed`, consulte [Solución de problemas](/es/guide/ownsand/troubleshooting#create-failed).

## Diferencias con respecto a un sistema instalado

- `systemd` no se ejecuta. Los comandos como `systemctl` fallan y los paquetes no inician sus servicios. Para iniciar un servicio, use su propio comando.
- `HOME` es `/root`. Un asistente invitado de la versión 0.4.3 del agente o de una anterior lo establece en `/`. Con un asistente así, use `--env HOME=/root` si un programa necesita el directorio personal del superusuario.
- Los comandos se ejecutan como `root`. Para ejecutar un programa como otro usuario, cree el usuario en el Dockerfile y use un comando como `runuser`.
- El kernel sigue siendo el mismo de antes y no tiene módulos. Docker, los sistemas de archivos FUSE y los programas de VPN que necesitan un módulo del kernel no funcionan.
- `/tmp` reside en la memoria y puede ocupar como máximo la mitad de la memoria del sandbox. Para archivos temporales grandes, configure `TMPDIR` para que apunte a un directorio del disco, como `/var/tmp`.

## Añada herramientas más adelante

Hay dos formas de añadir herramientas:

- **Modifique el Dockerfile** e instale la nueva imagen. Use este método para las herramientas que necesitan todos los sandboxes. Puede repetir el proceso de creación de la imagen.
- **Cree una plantilla.** Cree un sandbox, instale las herramientas con `delino ownsand sandbox exec`, tome una instantánea y cree una [plantilla](/es/guide/ownsand/snapshots-and-templates). Para ello no necesita acceso al dispositivo.

## Pasos siguientes

- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): inicie sandboxes con sus herramientas ya instaladas.
- [SandRun](/es/guide/sandrun): use la imagen o una plantilla para trabajos de GitHub Actions y sesiones de desarrollo.
