# Dispositivos macOS

Un Mac ejecuta sandboxes de Linux y macOS con el framework Virtualization de Apple.

## Requisitos

| Elemento          | Requisito                                                                                             |
| ----------------- | ----------------------------------------------------------------------------------------------------- |
| Mac               | Chip de Apple. No hay agente para los Mac con procesador Intel                                        |
| Sistema anfitrión | macOS 15 o posterior                                                                                  |
| Permisos          | Una cuenta de administrador. El servicio se ejecuta como root                                         |
| Disco             | Espacio para las imágenes base y los discos de todos los sandboxes                                    |
| Red               | Conexiones salientes a los hosts de la [tabla del cortafuegos](/es/guide/ownsand/networking#firewall) |

No necesitas Firecracker ni ningún otro hipervisor.

## Instalar el agente

1. Crea una organización y vincula una cuenta de facturación. Encontrarás los pasos en la [guía de inicio rápido](/es/guide/ownsand/quickstart#create-an-organization).
2. Descarga `ownsand-agent-darwin-arm64` y `SHA256SUMS` de la [versión más reciente del agente de dispositivos](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Verifica el archivo e instálalo:

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   El primer comando muestra `ownsand-agent-darwin-arm64: OK`. El archivo tiene una firma de Developer ID y está notarizado. No vuelvas a firmarlo: la firma incluye el permiso para iniciar máquinas virtuales.

4. En la consola, abre **Tokens de registro** y selecciona **Crear token**. A continuación, registra el Mac, pega el token y pulsa Intro:

   ```sh
   sudo ownsand-agent enroll
   ```

5. Instala al menos una de las imágenes base que se describen en las siguientes secciones.
6. Instala e inicia el servicio:

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. Comprueba el estado del dispositivo con `sudo ownsand-agent status`. El estado de la conexión es `connected`.
8. En la consola, abre **Dispositivos**, selecciona el Mac y establece sus límites.

## Añadir la imagen base de Linux

1. En este Mac o en otro equipo, crea una imagen para `arm64`. Para crearla necesitas Git, Go 1.26 o posterior y Docker.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. Copia la imagen en el directorio de estado:

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

Para usar una distribución completa de Linux, crea una [imagen de Linux más grande](/es/guide/ownsand/larger-linux-image).

## Añadir la imagen base de macOS {#macos-base-image}

El agente instala macOS en una nueva imagen de disco. Descarga de Apple la versión más reciente de macOS compatible con este Mac, a menos que proporciones una imagen de restauración. Tu organización es responsable de cumplir las condiciones de licencia de macOS.

1. Compila el programa auxiliar del sistema invitado a partir del código fuente de tu versión del agente. El agente lo instala en la imagen. Para este paso necesitas Git y Go 1.26 o posterior.

   ```sh
   git clone --depth 1 --branch "ownsand-agent@$(ownsand-agent version)" https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   go build -o ../ownsand-guest ./cmds/ownsand-guest
   cd ..
   ```

2. Crea la imagen:

   ```sh
   sudo ownsand-agent image build --guest-binary ./ownsand-guest
   ```

El proceso de creación muestra el progreso en líneas JSON. Al finalizar, muestra `Built the GUEST_OS_MACOS base image`. El agente en ejecución informa a OwnSand de la nueva imagen. No tienes que reiniciarlo.

| Opción           | Valor predeterminado                                     | Significado                                                  |
| ---------------- | -------------------------------------------------------- | ------------------------------------------------------------ |
| `--os`           | `macos` en un Mac                                        | Sistema operativo invitado                                   |
| `--ipsw`         | Descargar de Apple la versión compatible más reciente    | Archivo de imagen de restauración                            |
| `--guest-binary` | `ownsand-guest` junto al agente y, después, en `PATH`    | Programa auxiliar del sistema invitado para macOS en `arm64` |
| `--disk-gib`     | `64`                                                     | Tamaño del disco de la imagen                                |
| `--cpus`         | `4`                                                      | vCPU de la máquina virtual que crea la imagen                |
| `--memory-mib`   | `8192`, como máximo la mitad de la memoria del anfitrión | Memoria de la máquina virtual que crea la imagen             |

El tamaño del disco de la imagen determina el tamaño mínimo del disco de un sandbox de macOS. Con el valor predeterminado, crea sandboxes de macOS con al menos 64 GiB de disco. La imagen de restauración también puede exigir un número mínimo de vCPU y una cantidad mínima de memoria.

Un sandbox de macOS ejecuta los comandos como root y no tiene ninguna cuenta de usuario para iniciar sesión. El proceso de creación desactiva el reposo, la indexación de Spotlight y la búsqueda automática de actualizaciones de macOS. No puedes actualizar macOS en el sistema invitado. Para obtener una nueva versión, vuelve a crear la imagen.

## Servicio {#service}

| Tarea                          | Comando                                                                                |
| ------------------------------ | -------------------------------------------------------------------------------------- |
| Iniciar                        | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist` |
| Detener                        | `sudo launchctl bootout system/io.delino.ownsand-agent`                                |
| Reiniciar                      | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                           |
| Consultar el registro          | `sudo tail -f /Library/Logs/ownsand-agent.log`                                         |
| Consultar el estado del agente | `sudo ownsand-agent status`                                                            |

El servicio se inicia al arrancar el Mac, antes de que un usuario inicie sesión. Configura el Mac para que no entre en reposo. Un Mac en reposo está desconectado.

**Advertencia:** Al detener o reiniciar el servicio, se cierran todos los sandboxes del Mac. Antes de realizar tareas de mantenimiento programadas, [vacía el dispositivo](/es/guide/ownsand/manage-devices#drain).

## Límites

- En un mismo Mac puede haber como máximo dos sandboxes de macOS al mismo tiempo. Los sandboxes en pausa cuentan para este límite. Los de Linux no cuentan.
- El agente proporciona acceso a la red a los sandboxes mediante su propio programa de red. No crea ninguna interfaz ni regla de cortafuegos en el Mac.
- Una instantánea de macOS solo se puede ejecutar en un Mac compatible con el modelo de hardware de la instantánea.

## Siguientes pasos

- [Gestionar dispositivos](/es/guide/ownsand/manage-devices): límites, actualizaciones y eliminación.
- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): conservar un disco de macOS ya preparado.
