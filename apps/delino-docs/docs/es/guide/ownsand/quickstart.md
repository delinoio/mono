# Inicio rápido

En esta guía, añadirás un dispositivo Linux, crearás un sandbox en él y ejecutarás un comando. Para otro sistema operativo, sigue los pasos 1 y 2 de esta guía y luego consulta la página de [dispositivos macOS](/es/guide/ownsand/macos-devices) o [dispositivos Windows](/es/guide/ownsand/windows-devices).

## Antes de empezar

Necesitas:

- Un equipo Linux con un procesador `amd64` o `arm64`, `systemd`, acceso de administrador (root) y virtualización por hardware. Una máquina virtual en la nube solo funciona si admite la virtualización anidada.
- Git, Docker y Go 1.26 o posterior para compilar la imagen base. Puedes compilar la imagen en otro equipo y copiarla.
- Una cuenta de Delino. La crearás al iniciar sesión.

Comprueba que el equipo permite el acceso a KVM:

```sh
test -r /dev/kvm && test -w /dev/kvm && echo "KVM is available"
```

Ejecuta la comprobación como root. Si no aparece ningún mensaje, habilita la virtualización en el firmware del equipo o en la configuración de su hipervisor.

## 1. Crear una organización {#create-an-organization}

1. Inicia sesión en la [consola de OwnSand](https://ownsand.delino.io).
2. Selecciona **Crear organización**, introduce un nombre y selecciona **Crear**. Pasarás a ser el propietario de la organización.
3. Abre **Configuración** y copia el **ID de la organización**. Lo necesitarás más adelante.

## 2. Vincular una cuenta de facturación {#link-billing}

Las organizaciones nuevas permanecen bloqueadas hasta que se les vincula una cuenta de facturación. Mientras la organización esté bloqueada, no podrás crear tokens de registro ni sandboxes.

1. Prepara una [cuenta de facturación](/es/guide/accounts-billing) con una suscripción activa y crédito disponible.
2. En la consola de OwnSand, abre **Configuración** y luego **Facturación y uso**.
3. Selecciona **Vincular una cuenta de facturación**, elige la cuenta y selecciona **Vincular**.

El mensaje de bloqueo de la parte superior de la consola desaparecerá.

## 3. Instalar el agente del dispositivo {#install-the-agent}

Sigue estos pasos en el equipo Linux.

1. Instala `ip` y `nft`. En la mayoría de las distribuciones, se incluyen en los paquetes `iproute2` (o `iproute`) y `nftables`.
2. Instala [Firecracker](https://github.com/firecracker-microvm/firecracker/releases/tag/v1.17.0) `v1.17.0`. Si el equipo es `arm64`, sustituye `x86_64` por `aarch64`.

   ```sh
   curl -fLO https://github.com/firecracker-microvm/firecracker/releases/download/v1.17.0/firecracker-v1.17.0-x86_64.tgz
   tar -xzf firecracker-v1.17.0-x86_64.tgz
   sudo install -m 0755 release-v1.17.0-x86_64/firecracker-v1.17.0-x86_64 /usr/local/bin/firecracker
   ```

3. Descarga `ownsand-agent-linux-amd64` u `ownsand-agent-linux-arm64`, junto con `SHA256SUMS`, desde la [versión más reciente del agente del dispositivo](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
4. Verifica el archivo e instálalo:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

   El primer comando muestra `ownsand-agent-linux-amd64: OK`.

## 4. Compilar la imagen base {#build-the-base-image}

El proceso de compilación descarga y compila un kernel de Linux, por lo que puede tardar bastante en un equipo con pocos recursos.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

Para un dispositivo `arm64`, usa `arm64` como primer argumento. La última línea de la salida empieza por `wrote` e indica los nombres de los archivos `vmlinux`, `vmlinux.config` y `rootfs.ext4`.

Esta imagen es pequeña. Incluye un intérprete de comandos y los comandos básicos de BusyBox, pero no tiene gestor de paquetes. Es suficiente para esta guía. Para trabajar en proyectos reales, crea una [imagen de Linux más grande](/es/guide/ownsand/larger-linux-image).

## 5. Registrar el dispositivo {#enroll-the-device}

1. En la consola, abre **Tokens de registro** y selecciona **Crear token**. Elige cuándo caducará, vuelve a seleccionar **Crear token** y copia el token. La consola solo lo muestra una vez.
2. En el dispositivo, inicia el registro:

   ```sh
   sudo ownsand-agent enroll
   ```

3. Pega el token y pulsa Intro. El comando muestra `Enrolled device <device-id> in organization <organization-id>`.
4. Instala la imagen base y el servicio:

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

5. Comprueba el estado del dispositivo:

   ```sh
   sudo ownsand-agent status
   ```

   El estado de la conexión es `connected`, el campo `base images` muestra `BASE_IMAGE_LINUX` y el resultado de cada comprobación es `passed`. Si falla alguna comprobación, consulta [Solución de problemas](/es/guide/ownsand/troubleshooting#device-checks).

## 6. Establecer los límites del dispositivo {#set-the-limits}

En la lista de dispositivos, los dispositivos nuevos aparecen con el estado **Requiere límites**. Todavía no ejecutan ningún sandbox.

1. En la consola, abre **Dispositivos** y selecciona el dispositivo.
2. En **Límites**, introduce el número de vCPU, la memoria en MiB y el espacio en disco en GiB que pueden usar los sandboxes en conjunto. Reserva parte de los recursos para el sistema operativo del dispositivo.
3. Selecciona **Guardar límites**.

## 7. Ejecutar un comando en un sandbox {#run-a-command}

Sigue estos pasos en tu propio equipo. Los comandos usan `bash`.

1. Descarga la [CLI de OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true) para tu sistema y colócala en tu `PATH` con el nombre `ownsand`. Encontrarás los pasos en la página de la [herramienta de línea de comandos](/es/guide/ownsand/cli#install).
2. En la consola, abre **Claves de API**, selecciona **Crear clave de API**, introduce un nombre y selecciona **Crear clave**. Copia la clave. La consola solo la muestra una vez.
3. Proporciona a la CLI la clave y el ID de la organización:

   ```bash
   read -rs -p 'API key: ' OWNSAND_API_KEY
   export OWNSAND_API_KEY
   export OWNSAND_ORG=<organization-id>
   ```

4. Crea un sandbox. La memoria se expresa en MiB y el espacio en disco en GiB.

   ```sh
   ownsand sandbox create --image linux --vcpu 1 --memory 512 --disk 2 --idle-ttl 30m --max-ttl 2h
   ```

   El comando espera hasta que el sandbox esté listo. La salida incluye una línea con `sandbox_id` y la línea `state: SANDBOX_STATE_RUNNING`.

5. Ejecuta un comando:

   ```sh
   ownsand sandbox exec <sandbox-id> -- uname -a
   ```

6. Copia un archivo al sandbox y vuelve a leerlo:

   ```sh
   echo 'hello from my computer' | ownsand file write <sandbox-id> /root/hello.txt
   ownsand file read <sandbox-id> /root/hello.txt
   ```

7. Elimina el sandbox:

   ```sh
   ownsand sandbox delete <sandbox-id>
   ```

   El estado es `SANDBOX_STATE_DELETED`.

## Siguientes pasos

- [Imágenes de Linux más grandes](/es/guide/ownsand/larger-linux-image): sandboxes con un gestor de paquetes y tus herramientas.
- [Sandboxes](/es/guide/ownsand/sandboxes): todas las opciones de creación y los límites de tiempo.
- [Organizaciones y acceso](/es/guide/ownsand/organizations): invita a tu equipo.
