# Dispositivos Linux

Un dispositivo Linux ejecuta cada sandbox como una microVM de Firecracker sobre KVM. En esta página se indican los requisitos y se explican los cambios que realiza el agente en el equipo. La [guía de inicio rápido](/es/guide/ownsand/quickstart#install-the-agent) incluye los pasos de instalación.

## Requisitos

| Elemento             | Requisito                                                                                              |
| -------------------- | ------------------------------------------------------------------------------------------------------ |
| Procesador           | `amd64` o `arm64` con virtualización por hardware                                                      |
| KVM                  | Acceso de lectura y escritura a `/dev/kvm`                                                             |
| Firecracker          | `v1.17.0`, en el `PATH` del servicio. Debe ser un ejecutable estático, como el archivo publicado       |
| Herramientas de red  | `ip` y `nft`, para sandboxes con acceso de red saliente                                                |
| Permisos             | El servicio se ejecuta como root. No basta con un usuario que solo tenga capacidades de Linux          |
| ID de usuario        | Los ID de usuario y de grupo de `2000000000` a `2000016383` están libres, solo para los sandboxes      |
| Directorio de estado | Un sistema de archivos que permita ejecutar programas, crear enlaces físicos y archivos de dispositivo |
| Gestor de servicios  | `systemd`, para la definición del servicio proporcionada                                               |
| Disco                | Espacio para la imagen base y para los discos completos de todos los sandboxes al mismo tiempo         |

El agente también se inicia con otras versiones de Firecracker, pero en su estado indica que se ha probado con `v1.17.0`.

El disco de cada sandbox es una copia de la imagen base. Un sistema de archivos que admita la copia en escritura de archivos, como XFS con reflinks o Btrfs, agiliza esta copia. En otros sistemas de archivos, el agente copia los datos. En ellos, restaurar una instantánea con [estado de la memoria](/es/guide/ownsand/snapshots-and-templates#contents) requiere además espacio libre para una copia de la memoria.

## Preparar la instalación

Antes de seguir la guía de inicio rápido, asegúrese de que:

1. El dispositivo pueda establecer conexiones con los hosts de la [tabla del cortafuegos](/es/guide/ownsand/networking#firewall). No necesita ningún puerto de entrada abierto.
2. Ninguna interfaz de red del dispositivo use una dirección del rango `172.30.0.0/16`. El agente reserva este rango para los enlaces con sus sandboxes. Si alguna dirección está en uso, los sandboxes con acceso saliente no se inician. Los sandboxes sin red no se ven afectados.
3. El reloj del dispositivo esté en hora. OwnSand rechaza los comandos cuando hay una diferencia de varios minutos entre el reloj del dispositivo y el de quien realiza la llamada.

## Jail de Firecracker {#jail}

El agente ejecuta el proceso de Firecracker de cada sandbox en su propia jail:

- El proceso se ejecuta como un usuario y un grupo independientes de los ID reservados, no como root.
- Un `chroot` lo limita a un directorio privado con los archivos de su sandbox.
- En un sandbox con el modo de red `none`, el proceso tampoco tiene red.

El agente prepara la jail por sí mismo, así que no necesita el programa `jailer` de Firecracker. Si el agente no puede preparar la jail, el sandbox no se inicia.

Las jails se usan a partir de la versión 0.4.0 del agente. Si cambió el servicio para ejecutarlo como otro usuario con capacidades de Linux, vuelva a usar root antes de la actualización.

## Servicio {#service}

`sudo ownsand-agent service install` escribe el archivo `/etc/systemd/system/ownsand-agent.service`. Usa la ruta del ejecutable que usted ha iniciado, así que instale primero el agente en su ubicación definitiva. Para consultar la definición sin realizar cambios, ejecute `ownsand-agent service print`.

| Tarea                          | Comando                                     |
| ------------------------------ | ------------------------------------------- |
| Iniciar y habilitar            | `sudo systemctl enable --now ownsand-agent` |
| Detener                        | `sudo systemctl stop ownsand-agent`         |
| Reiniciar                      | `sudo systemctl restart ownsand-agent`      |
| Consultar el registro          | `sudo journalctl -u ownsand-agent`          |
| Consultar el estado del agente | `sudo ownsand-agent status`                 |

`systemd` reinicia el agente 5 segundos después de que se detenga, salvo que el dispositivo no esté registrado.

**Advertencia:** Al detener o reiniciar el servicio, se finalizan todos los sandboxes del dispositivo. Antes de realizar tareas programadas, [vacíe el dispositivo](/es/guide/ownsand/manage-devices#drain).

## Usar otras rutas

El agente lee su configuración de las variables de entorno. Defínalas al ejecutar `service install`, que las copia en la definición del servicio. En este ejemplo, todos los datos del agente se guardan en otro disco: No monte ese disco con `noexec` ni `nodev`.

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Use el mismo valor para cada comando del agente que usted ejecute posteriormente, como `status`. La [referencia del agente](/es/guide/ownsand/agent#environment-variables) enumera todas las variables, por ejemplo, `OWNSAND_AGENT_FIRECRACKER_BINARY` para un archivo de Firecracker que no esté en el `PATH`.

## Cambios en la red del dispositivo

Para los sandboxes con acceso saliente, el agente:

- crea un dispositivo de red para cada sandbox. Su nombre empieza por `osb-`.
- habilita el reenvío de IPv4.
- gestiona una tabla de `nftables` llamada `inet ownsand`. La tabla proporciona acceso a internet a los sandboxes y bloquea el acceso al dispositivo y a las redes privadas. El agente no modifica otras tablas.
- reenvía las consultas DNS de los sandboxes al primer servidor de nombres de `/etc/resolv.conf` del dispositivo.

El agente comprueba cada 30 segundos que su tabla exista y vuelve a crearla si otro programa la ha eliminado. Si las reglas de su cortafuegos descartan el tráfico reenviado, permita el tráfico procedente de los dispositivos `osb-*`.

## Pasos siguientes

- [Imágenes base](/es/guide/ownsand/base-images): los archivos a partir de los cuales se inician los sandboxes de Linux.
- [Administrar dispositivos](/es/guide/ownsand/manage-devices): límites, actualizaciones y eliminación.
