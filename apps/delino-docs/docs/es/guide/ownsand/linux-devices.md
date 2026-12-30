# Dispositivos Linux

Un dispositivo Linux ejecuta cada sandbox como una microVM de Firecracker sobre KVM. En esta página se enumeran los requisitos y se explican los cambios que realiza el agente en el equipo. La [guía de inicio rápido](/es/guide/ownsand/quickstart#install-the-agent) contiene los pasos de instalación.

## Requisitos

| Elemento             | Requisito                                                                                                                         |
| -------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Procesador           | `amd64` o `arm64` con virtualización por hardware                                                                                 |
| KVM                  | Acceso de lectura y escritura a `/dev/kvm`                                                                                        |
| Firecracker          | `v1.17.0`, en el `PATH` del servicio. Un ejecutable estático, como el que se distribuye con la versión                            |
| Herramientas de red  | `ip` y `nft`, para los sandboxes con acceso de red saliente                                                                       |
| Permisos             | El servicio se ejecuta como root. No basta con un usuario que solo tenga capacidades de Linux                                     |
| ID de usuario        | Los ID de usuario y de grupo del `2000000000` al `2000016383` deben estar libres y reservarse para uso exclusivo de los sandboxes |
| Directorio de estado | Un sistema de archivos que permita ejecutar programas y usar enlaces físicos y archivos de dispositivo                            |
| Gestor de servicios  | `systemd`, para la definición de servicio que se proporciona                                                                      |
| Disco                | Espacio para la imagen base y para los discos completos de todos los sandboxes al mismo tiempo                                    |

El agente también se inicia con otras versiones de Firecracker, pero en ese caso su estado indica que se ha probado con la versión `v1.17.0`.

El disco de cada sandbox es una copia de la imagen base. Un sistema de archivos que admita la copia en escritura, como XFS con reflinks o Btrfs, permite realizar esta copia rápidamente. En otros sistemas de archivos, el agente copia los datos. En esos sistemas, restaurar una instantánea con el [estado de la memoria](/es/guide/ownsand/snapshots-and-templates#contents) también requiere espacio libre para una copia de la memoria.

## Preparar la instalación

Antes de seguir la guía de inicio rápido, asegúrese de que:

1. El dispositivo pueda establecer conexiones con los hosts de la [tabla del cortafuegos](/es/guide/ownsand/networking#firewall). No necesita tener abierto ningún puerto de entrada.
2. Ninguna interfaz de red del dispositivo utilice una dirección del intervalo `172.30.0.0/16`. El agente reserva este intervalo para los enlaces con sus sandboxes. Si alguna dirección está en uso, los sandboxes con acceso saliente no se inician. Esto no afecta a los sandboxes sin red.
3. El reloj del dispositivo esté en hora. OwnSand rechaza los comandos cuando hay una diferencia de varios minutos entre el reloj del dispositivo y el de quien envía el comando.

## Entorno de aislamiento de Firecracker {#jail}

El agente ejecuta el proceso de Firecracker de cada sandbox en su propio entorno de aislamiento:

- El proceso se ejecuta con un usuario y un grupo propios cuyos ID se toman del intervalo reservado, no como root.
- Un `chroot` restringe el proceso a un directorio privado con los archivos de su sandbox.
- Si el sandbox utiliza el modo de red `none`, el proceso tampoco tiene acceso a la red.

El propio agente configura el entorno de aislamiento, por lo que no necesita el programa `jailer` de Firecracker. Si el agente no puede configurar el entorno de aislamiento, el sandbox no se inicia.

El agente utiliza entornos de aislamiento a partir de la versión 0.4.0. Si modificó el servicio para que se ejecute con otro usuario con capacidades de Linux, vuelva a configurarlo para que se ejecute como root antes de actualizarlo.

## Servicio {#service}

`sudo ownsand-agent service install` escribe el archivo `/etc/systemd/system/ownsand-agent.service`. Utiliza la ruta del ejecutable que inició, por lo que debe instalar primero el agente en su ubicación definitiva. Para consultar la definición sin realizar cambios, ejecute `ownsand-agent service print`.

| Tarea                          | Comando                                     |
| ------------------------------ | ------------------------------------------- |
| Iniciar y habilitar            | `sudo systemctl enable --now ownsand-agent` |
| Detener                        | `sudo systemctl stop ownsand-agent`         |
| Reiniciar                      | `sudo systemctl restart ownsand-agent`      |
| Consultar el registro          | `sudo journalctl -u ownsand-agent`          |
| Consultar el estado del agente | `sudo ownsand-agent status`                 |

`systemd` reinicia el agente 5 segundos después de que se detenga, salvo que el dispositivo no esté registrado.

**Advertencia:** De forma predeterminada, al detener o reiniciar el servicio, se pone fin a todos los sandboxes del dispositivo, incluidos los [sandboxes en pausa](/es/guide/ownsand/sandboxes#pause). Antes de realizar tareas de mantenimiento programadas, [vacíe el dispositivo](/es/guide/ownsand/manage-devices#drain).

## Usar otras rutas

El agente lee su configuración de las variables de entorno. Defínalas al ejecutar `service install`, que las copia en la definición del servicio. En este ejemplo, todos los datos del agente se guardan en otro disco. No monte ese disco con `noexec` ni `nodev`.

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Utilice el mismo valor en todos los comandos del agente que ejecute posteriormente, como `status`. La [referencia del agente](/es/guide/ownsand/agent#environment-variables) enumera todas las variables, por ejemplo, `OWNSAND_AGENT_FIRECRACKER_BINARY` para indicar un archivo de Firecracker que no se encuentra en el `PATH`.

## Cambios en la red del dispositivo

Para los sandboxes con acceso saliente, el agente:

- Crea un dispositivo de red para cada sandbox. Su nombre comienza por `osb-`.
- Habilita el reenvío de IPv4, si está desactivado, mientras se ejecutan sandboxes con acceso saliente, y después restaura el ajuste anterior. Mientras el agente lo mantiene activado, bloquea el enrutamiento nuevo entre las demás interfaces de red del dispositivo. Si el dispositivo tiene que enrutar tráfico, por ejemplo para una VPN o un entorno de ejecución de contenedores, establezca `net.ipv4.ip_forward=1` de forma permanente antes de crear sandboxes.
- Gestiona una única tabla de `nftables` llamada `inet ownsand`. La tabla proporciona a los sandboxes acceso a Internet y bloquea el acceso al dispositivo y a las redes privadas. El agente no modifica otras tablas.
- Reenvía las consultas DNS de los sandboxes al primer servidor de nombres que figura en el archivo `/etc/resolv.conf` del dispositivo.

El agente comprueba cada 30 segundos que su tabla exista y vuelve a crearla si otro programa la ha eliminado. Si las reglas de su propio cortafuegos descartan el tráfico reenviado, permita el tráfico procedente de los dispositivos `osb-*`.

## Pasos siguientes

- [Imágenes base](/es/guide/ownsand/base-images): los archivos a partir de los cuales se inician los sandboxes de Linux.
- [Gestionar dispositivos](/es/guide/ownsand/manage-devices): límites, actualizaciones y eliminación.
