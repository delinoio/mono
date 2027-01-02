# Dispositivos macOS

Un Mac ejecuta sandboxes de Linux y de macOS con el framework Virtualization de Apple.

## Requisitos

| Elemento          | Requisito                                                                                             |
| ----------------- | ----------------------------------------------------------------------------------------------------- |
| Mac               | Chip de Apple. No hay agente para los Mac con procesador Intel                                        |
| Sistema anfitrión | macOS 15 o posterior                                                                                  |
| Permisos          | Una cuenta de administrador. El servicio se ejecuta como root                                         |
| Disco             | Espacio para las imágenes base y los discos de todos los sandboxes                                    |
| Red               | Conexiones salientes a los hosts de la [tabla del cortafuegos](/es/guide/ownsand/networking#firewall) |

No necesita Firecracker ni otro hipervisor.

## Instalar el agente

Puede instalar el paquete firmado de macOS (`ownsand-agent-darwin-arm64.pkg`) o el binario independiente (`ownsand-agent-darwin-arm64`) desde la [versión más reciente del agente para dispositivos](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).

### Instalar con el paquete de macOS

1. Siga el [paso 1](/es/guide/ownsand/quickstart#create-an-organization) y el [paso 2](/es/guide/ownsand/quickstart#link-billing) de la guía de inicio rápido para seleccionar su organización y vincular una cuenta de facturación.
2. Descargue `ownsand-agent-darwin-arm64.pkg` y ábralo en el volumen de arranque con la sesión iniciada en una cuenta de administrador. El instalador coloca el agente en `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` y configura el servicio de `launchd` (`/Library/LaunchDaemons/io.delino.ownsand-agent.plist`). No añade `ownsand-agent` a `PATH` ni registra el Mac; el registro, los sandboxes, las imágenes y las instantáneas existentes permanecen intactos al reinstalar o reparar con la misma versión o una más reciente.
3. Registre el Mac con `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent enroll`.
4. Instale al menos una imagen base de las secciones siguientes. Como el paquete no añade `ownsand-agent` a `PATH`, use `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` en lugar de `ownsand-agent` al ejecutar los comandos `image install`, `version`, `image build` y `status` de las secciones siguientes.
5. Compruebe el estado del dispositivo con `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status`, luego abra **Dispositivos** en la consola, seleccione el Mac y establezca sus límites.

Para eliminar más adelante una instalación realizada mediante paquete, ejecute `/Library/PrivilegedHelperTools/io.delino.ownsand-uninstall` como administrador (`sudo /Library/PrivilegedHelperTools/io.delino.ownsand-uninstall`).

### Instalar el binario independiente

1. Siga el [paso 1](/es/guide/ownsand/quickstart#create-an-organization) y el [paso 2](/es/guide/ownsand/quickstart#link-billing) de la guía de inicio rápido para seleccionar su organización y vincular una cuenta de facturación.
2. Descargue `ownsand-agent-darwin-arm64` y `SHA256SUMS` de la [versión más reciente del agente para dispositivos](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Verifique el archivo e instálelo:

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   El primer comando muestra `ownsand-agent-darwin-arm64: OK`. El archivo tiene una firma de Developer ID y está notarizado. No vuelva a firmarlo, ya que la firma incluye el permiso para iniciar máquinas virtuales.

4. Ejecute este comando y mantenga la terminal abierta. Abra el enlace en su teléfono o equipo en un plazo de 10 minutos. Inicie sesión, seleccione la organización, compruebe el nombre del Mac e introduzca el código de la terminal para aprobar el registro:

   ```sh
   sudo ownsand-agent enroll
   ```

5. Instale al menos una de las imágenes base que se describen en las secciones siguientes.
6. Instale e inicie el servicio:

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. Compruebe el estado del dispositivo con `sudo ownsand-agent status`. El estado de la conexión es `connected`.
8. En la consola, abra **Dispositivos**, seleccione el Mac y establezca sus límites.

## Añadir la imagen base de Linux

Para usar la [imagen que proporciona Delino](/es/guide/ownsand/base-images#download-the-linux-image), ejecute `sudo ownsand-agent image install` (o `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent image install` si instaló el paquete de macOS) y omita los dos pasos siguientes. Si prefiere crear una imagen pequeña, siga estos pasos:

1. En este Mac o en otro equipo, cree una imagen para `arm64`. Para crearla, necesita Git, Go 1.26.1 o posterior y Docker.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. Copie la imagen en el directorio de estado:

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

Para usar una distribución completa de Linux, cree una [imagen de Linux más grande](/es/guide/ownsand/larger-linux-image).

## Añadir la imagen base de macOS {#macos-base-image}

El agente instala macOS en una nueva imagen de disco. A menos que proporcione una imagen de restauración, el agente descarga de Apple la versión más reciente de macOS compatible con este Mac. Su organización es responsable de cumplir las condiciones de la licencia de macOS.

Si instaló el paquete de macOS, use `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` en lugar de `ownsand-agent` en los comandos `version` e `image build` que aparecen a continuación.

1. Compile el programa auxiliar del sistema invitado a partir del código fuente de su versión del agente. El agente lo instala en la imagen. Este paso requiere Git y Go 1.26.1 o posterior.

   ```sh
   git clone --depth 1 --branch "ownsand-agent@$(ownsand-agent version)" https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   go build -o ../ownsand-guest ./cmds/ownsand-guest
   cd ..
   ```

2. Cree la imagen:

   ```sh
   sudo ownsand-agent image build --guest-binary ./ownsand-guest
   ```

El proceso de creación muestra el progreso en líneas JSON. Al finalizar, muestra `Built the macOS base image`. El agente en ejecución informa a OwnSand de la nueva imagen. No es necesario reiniciarlo.

| Opción           | Valor predeterminado                                            | Significado                                                   |
| ---------------- | --------------------------------------------------------------- | ------------------------------------------------------------- |
| `--os`           | `macos` en un Mac                                               | Sistema operativo invitado                                    |
| `--ipsw`         | Descargar de Apple la versión compatible más reciente           | Archivo de imagen de restauración                             |
| `--guest-binary` | `ownsand-guest` en el directorio del agente y después en `PATH` | Programa auxiliar del sistema invitado para macOS en `arm64`  |
| `--disk-gib`     | `64`                                                            | Tamaño del disco de la imagen                                 |
| `--cpus`         | `4`                                                             | vCPU de la máquina virtual que se usa para crear la imagen    |
| `--memory-mib`   | `8192`, pero como máximo la mitad de la memoria del anfitrión   | Memoria de la máquina virtual que se usa para crear la imagen |

Un sandbox de macOS necesita un disco de tamaño igual o superior al disco de la imagen. Con el valor predeterminado, cree sandboxes de macOS con al menos 64 GiB de disco. La imagen de restauración también puede exigir un número mínimo de vCPU y una cantidad mínima de memoria.

Un sandbox de macOS ejecuta los comandos como root y no tiene ninguna cuenta de usuario con la que iniciar sesión. El proceso de creación desactiva el modo de reposo, la indexación de Spotlight y la búsqueda automática de actualizaciones de macOS. No puede actualizar macOS en el sistema invitado. Para obtener una versión nueva, vuelva a crear la imagen.

## Servicio {#service}

| Tarea                          | Comando                                                                                                                             |
| ------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| Iniciar                        | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist`                                              |
| Detener                        | `sudo launchctl bootout system/io.delino.ownsand-agent`                                                                             |
| Reiniciar                      | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                                                                        |
| Consultar el registro          | `sudo tail -f /Library/Logs/ownsand-agent.log`                                                                                      |
| Consultar el estado del agente | `sudo ownsand-agent status` (o `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status` si instaló el paquete de macOS) |

El servicio se inicia al arrancar el Mac, antes de que un usuario inicie sesión. Configure el Mac para que no entre en reposo. Un Mac en reposo está sin conexión.

**Advertencia:** De forma predeterminada, al detener o reiniciar el servicio, se finalizan todos los sandboxes del Mac, incluidos los [sandboxes en pausa](/es/guide/ownsand/sandboxes#pause). Antes de realizar tareas de mantenimiento programadas, [vacíe el dispositivo](/es/guide/ownsand/manage-devices#drain).

## Límites

- Un Mac puede tener como máximo dos sandboxes de macOS al mismo tiempo. Los sandboxes en pausa cuentan para este límite, pero los de Linux no.
- El agente conecta los sandboxes a la red con su propio programa de red. No crea interfaces ni reglas de cortafuegos en el Mac.
- Una instantánea de macOS solo se ejecuta en un Mac compatible con el modelo de hardware de la instantánea.

## Pasos siguientes

- [Gestionar dispositivos](/es/guide/ownsand/manage-devices): límites, actualizaciones y eliminación.
- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): conserve un disco de macOS ya preparado.
