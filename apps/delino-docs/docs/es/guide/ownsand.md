# OwnSand

OwnSand convierte los dispositivos de tu equipo en una nube privada de sandboxes. Las personas y los programas crean, usan y eliminan sandboxes aislados en esos dispositivos.

## Cómo funciona OwnSand

- Un **dispositivo** es una máquina que ejecuta el agente de dispositivo de OwnSand. Pertenece a una sola organización.
- Un **sandbox** es una máquina virtual en un dispositivo. Permanece en ese dispositivo hasta que termina.
- Cada sandbox tiene un límite de inactividad y una duración máxima de hasta 7 días. OwnSand elimina el sandbox cuando alcanza uno de ellos.
- Un **snapshot** guarda el estado de un sandbox. Una **plantilla** da un nombre a un snapshot para que puedas crear sandboxes a partir de él.

## Dispositivos compatibles

| Dispositivo | Sandboxes      | Requisitos                                                                      |
| ----------- | -------------- | ------------------------------------------------------------------------------- |
| Linux       | Linux          | `amd64` o `arm64` con acceso a `/dev/kvm`                                       |
| macOS       | Linux, macOS   | Apple silicon                                                                   |
| Windows     | Linux, Windows | Windows Server o Windows 11 Pro, Enterprise o Education, con Hyper-V habilitado |

- Un sandbox tiene la misma arquitectura de procesador que su dispositivo.
- Un Mac ejecuta como máximo dos sandboxes de macOS al mismo tiempo.
- Los sandboxes de Windows no tienen acceso a la red en esta versión.

## Configurar una organización

1. Inicia sesión en la [consola de OwnSand](https://ownsand.delino.io) y crea una organización.
2. Prepara una [cuenta de facturación](/es/guide/accounts-billing) con una suscripción activa y crédito.
3. En la consola, abre **Configuración** y después **Facturación y uso**. Vincula la cuenta de facturación. Solo el propietario de la organización puede vincularla.

## Añadir un dispositivo Linux

1. Instala [Firecracker](https://github.com/firecracker-microvm/firecracker/releases) `v1.17.0` y asegúrate de que `firecracker`, `ip` y `nft` estén en el `PATH` del sistema.
2. Descarga el [agente de dispositivo](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) para tu arquitectura e instálalo:

   ```sh
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

3. Compila la imagen base de Linux. La compilación necesita Git, Go y Docker. Para un dispositivo `arm64`, usa `arm64` en el comando de compilación.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
   ```

4. En la consola, abre **Tokens de registro** y selecciona **Crear token**. Un token añade un dispositivo y caduca en un plazo de 24 horas.
5. Registra el dispositivo. Pega el token cuando el comando espere una entrada y pulsa Intro.

   ```sh
   sudo ownsand-agent enroll
   ```

6. Instala la imagen base e inicia el servicio:

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

7. En la consola, abre **Dispositivos**, selecciona el dispositivo y establece sus límites. Un dispositivo nuevo no ejecuta sandboxes hasta que un administrador establece los límites.

Para comprobar el dispositivo, ejecuta `sudo ownsand-agent status`.

La imagen base de Linux del paso 3 contiene solo un shell y los comandos básicos de BusyBox. No tiene Bash, gestor de paquetes ni bibliotecas compartidas. Para ejecutar otro software, sustituye `rootfs.ext4` por una imagen ext4 de una distribución de Linux que tenga el asistente `ownsand-guest` como `/sbin/init`. Delino no proporciona una imagen así.

En macOS y Windows, también compilas la imagen base de macOS o Windows en el dispositivo con `ownsand-agent image build`. Tu organización es responsable de las condiciones de licencia de estos sistemas operativos.

## Crear un sandbox

Puedes crear un sandbox en la consola. Para usar la [CLI de OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true), crea primero una clave en **Claves de API** en la consola. Después, proporciona la clave a la CLI:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
```

Crea un sandbox. La memoria se indica en MiB y el disco en GiB.

```sh
ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 8h
```

Usa el ID del sandbox que aparece en la salida para copiar un archivo, ejecutar un comando y eliminar el sandbox:

```sh
ownsand file write <sandbox-id> /tmp/notes.txt --from notes.txt
ownsand sandbox exec <sandbox-id> -- cat /tmp/notes.txt
ownsand sandbox delete <sandbox-id>
```

De forma predeterminada, un sandbox puede conectarse a internet, pero no al dispositivo ni a su red local. Para quitar todo acceso a la red, añade `--network none`.

## Siguientes pasos

- [Cuentas y facturación](/es/guide/accounts-billing) muestra los precios de OwnSand.
- [SandRun](/es/guide/sandrun) ejecuta trabajos de CI y agentes de programación en los mismos dispositivos.
