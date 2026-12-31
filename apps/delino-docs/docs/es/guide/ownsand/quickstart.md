# Inicio rápido

En esta guía, añadirá un dispositivo Linux, creará un sandbox en él y ejecutará un comando. Para otro sistema operativo, siga los pasos 1 y 2 de esta guía y luego consulte la página de [dispositivos macOS](/es/guide/ownsand/macos-devices) o [dispositivos Windows](/es/guide/ownsand/windows-devices).

## Antes de empezar

Necesita:

- Un equipo Linux con un procesador `amd64` o `arm64`, `systemd`, acceso de administrador (root) y virtualización por hardware. Una máquina virtual en la nube solo funciona si admite la virtualización anidada.
- Git, Docker y Go 1.26.1 o posterior para compilar la imagen base. Puede compilar la imagen en otro equipo y copiarla. No necesita estas herramientas si [descarga la imagen](/es/guide/ownsand/base-images#download-the-linux-image) que proporciona Delino.
- Una cuenta de Delino. Puede crearla al iniciar sesión.

Compruebe que el equipo tiene acceso a KVM:

```sh
test -r /dev/kvm && test -w /dev/kvm && echo "KVM is available"
```

Ejecute la comprobación como root. Si no aparece ningún mensaje, habilite la virtualización en el firmware del equipo o en la configuración de su hipervisor.

## 1. Seleccione su organización {#create-an-organization}

1. Inicie sesión en [Delino Console](https://console.delino.io). Su organización personal se crea automáticamente.
2. Para trabajar en equipo, seleccione **Crear organización** e indique un nombre y una URL. Usted será el propietario.
3. En su organización, abra **OwnSand**.
4. Abra **Configuración** y copie el **ID de la organización**. Lo necesitará más adelante.

## 2. Vincular una cuenta de facturación {#link-billing}

Las organizaciones nuevas permanecen bloqueadas hasta que se les vincula una cuenta de facturación. Mientras la organización esté bloqueada, no podrá añadir dispositivos ni crear sandboxes.

1. Prepare una [cuenta de facturación](/es/guide/accounts-billing) con una suscripción activa y crédito disponible.
2. En Delino Accounts, abra **Organizaciones** en la cuenta de facturación. Introduzca el slug de la organización y seleccione **Vincular servicios**.

El mensaje de bloqueo de la parte superior de la consola desaparecerá.

## 3. Instalar el agente del dispositivo {#install-the-agent}

Siga estos pasos en el equipo Linux. En la consola, la opción **Añadir dispositivo** de la página **Dispositivos** también muestra el enlace de descarga y los comandos para instalar y registrar el agente.

1. Instale `ip` y `nft`. En la mayoría de las distribuciones, se incluyen en los paquetes `iproute2` (o `iproute`) y `nftables`.
2. Instale [Firecracker](https://github.com/firecracker-microvm/firecracker/releases/tag/v1.17.0) `v1.17.0`. Si el equipo es `arm64`, sustituya `x86_64` por `aarch64`.

   ```sh
   curl -fLO https://github.com/firecracker-microvm/firecracker/releases/download/v1.17.0/firecracker-v1.17.0-x86_64.tgz
   tar -xzf firecracker-v1.17.0-x86_64.tgz
   sudo install -m 0755 release-v1.17.0-x86_64/firecracker-v1.17.0-x86_64 /usr/local/bin/firecracker
   ```

3. Descargue `ownsand-agent-linux-amd64` u `ownsand-agent-linux-arm64`, junto con `SHA256SUMS`, desde la [versión más reciente del agente del dispositivo](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
4. Verifique el archivo e instálelo:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

   El primer comando muestra `ownsand-agent-linux-amd64: OK`.

## 4. Compilar la imagen base {#build-the-base-image}

Delino también proporciona una imagen de Linux firmada con Debian, `apt-get`, Git y `curl`. Para usarla, omita este paso. En el paso 5, ejecute `sudo ownsand-agent image install` en lugar de los dos comandos que crean el directorio de imágenes y copian los archivos.

El proceso de compilación descarga y compila un kernel de Linux, por lo que puede tardar bastante en un equipo con pocos recursos.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

Para un dispositivo `arm64`, use `arm64` como primer argumento. La última línea de la salida empieza por `wrote` e indica los nombres de los archivos `vmlinux`, `vmlinux.config` y `rootfs.ext4`.

Esta imagen pequeña incluye un intérprete de comandos y los comandos básicos de BusyBox, pero no tiene gestor de paquetes. Es suficiente para esta guía. Para el trabajo real, cree una [imagen de Linux más grande](/es/guide/ownsand/larger-linux-image).

## 5. Registrar el dispositivo {#enroll-the-device}

1. Abra un terminal en el dispositivo. Puede utilizar SSH.
2. Inicie el registro y mantenga abierto el terminal:

   ```sh
   sudo ownsand-agent enroll
   ```

3. Abra el enlace en su teléfono o equipo en un plazo de 10 minutos. Inicie sesión, seleccione la organización y compruebe el nombre del dispositivo. Introduzca el código que aparece en el terminal y apruebe el dispositivo. Apruebe únicamente las solicitudes que haya iniciado usted. El comando muestra `Enrolled device <device-id> in organization <organization-id>`.
4. Instale la imagen base y el servicio:

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

5. Compruebe el estado del dispositivo:

   ```sh
   sudo ownsand-agent status
   ```

   El estado de la conexión es `connected`, el campo `base images` muestra `linux` y el resultado de cada comprobación es `passed`. Si falla alguna comprobación, consulte [Solución de problemas](/es/guide/ownsand/troubleshooting#device-checks).

## 6. Establecer los límites del dispositivo {#set-the-limits}

En la lista de dispositivos, los dispositivos nuevos aparecen como **Requiere límites** y todavía no pueden ejecutar sandboxes.

1. En la consola, abra **Dispositivos** y seleccione el dispositivo.
2. En **Límites**, introduzca el número de vCPU, la memoria en MiB y el espacio en disco en GiB que pueden usar los sandboxes en conjunto. Reserve parte de los recursos para el sistema operativo del dispositivo.
3. Seleccione **Guardar límites**.

## 7. Ejecutar un comando en un sandbox {#run-a-command}

Siga estos pasos en su propio equipo. Los comandos usan `bash`.

1. Descargue la [CLI de Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true) para su sistema y colóquela en su `PATH` con el nombre `delino`. Encontrará los pasos en la página de la [herramienta de línea de comandos](/es/guide/ownsand/cli#install).
2. En la consola, abra **Claves de API**, seleccione **Crear clave de API**, introduzca un nombre y seleccione **Crear clave**. Copie la clave. La consola solo la muestra una vez.
3. Proporcione a la CLI la clave y el ID de la organización:

   ```bash
   read -rs -p 'API key: ' OWNSAND_API_KEY
   export OWNSAND_API_KEY
   export OWNSAND_ORG=<organization-id>
   ```

4. Cree un sandbox. La memoria se expresa en MiB y el espacio en disco en GiB.

   ```sh
   delino ownsand sandbox create --image linux --vcpu 1 --memory 512 --disk 2 --idle-ttl 30m --max-ttl 2h
   ```

   El comando espera hasta que el sandbox esté listo. La salida incluye una línea con `sandbox_id` y la línea `state: SANDBOX_STATE_RUNNING`.

5. Ejecute un comando:

   ```sh
   delino ownsand sandbox exec <sandbox-id> -- uname -a
   ```

6. Copie un archivo al sandbox y vuelva a leerlo:

   ```sh
   echo 'hello from my computer' | delino ownsand file write <sandbox-id> /root/hello.txt
   delino ownsand file read <sandbox-id> /root/hello.txt
   ```

7. Elimine el sandbox:

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

   El estado es `SANDBOX_STATE_DELETED`.

## Siguientes pasos

- [Imágenes de Linux más grandes](/es/guide/ownsand/larger-linux-image): sandboxes con un gestor de paquetes y sus herramientas.
- [Sandboxes](/es/guide/ownsand/sandboxes): todas las opciones de creación y los límites de tiempo.
- [Organizaciones y acceso](/es/guide/ownsand/organizations): invite a su equipo.
