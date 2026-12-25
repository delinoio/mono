# Dispositivos Linux

Un dispositivo Linux ejecuta cada sandbox como una microVM de Firecracker sobre KVM. En esta página se indican los requisitos y se explican los cambios que realiza el agente en el equipo. La [guía de inicio rápido](/es/guide/ownsand/quickstart#install-the-agent) incluye los pasos de instalación.

## Requisitos

| Elemento            | Requisito                                                                                                         |
| ------------------- | ----------------------------------------------------------------------------------------------------------------- |
| Procesador          | `amd64` o `arm64` con virtualización por hardware                                                                 |
| KVM                 | Acceso de lectura y escritura a `/dev/kvm`                                                                        |
| Firecracker         | `v1.17.0`, en el `PATH` del servicio                                                                              |
| Herramientas de red | `ip` y `nft`, para sandboxes con acceso de red saliente                                                           |
| Permisos            | El servicio se ejecuta como root. Necesita acceso a KVM, a los dispositivos de red y a las reglas del cortafuegos |
| Gestor de servicios | `systemd`, para la definición del servicio proporcionada                                                          |
| Disco               | Espacio para la imagen base y para el tamaño completo del disco de cada sandbox de forma simultánea               |

El agente también se inicia con otras versiones de Firecracker, pero en su estado indica que se ha probado con `v1.17.0`.

El disco de cada sandbox es una copia de la imagen base. Un sistema de archivos que admita la copia en escritura de archivos, como XFS con reflinks o Btrfs, agiliza esta copia. En otros sistemas de archivos, el agente copia los datos.

## Preparar la instalación

Antes de seguir la guía de inicio rápido, asegúrate de que:

1. El dispositivo pueda establecer conexiones con los hosts de la [tabla del cortafuegos](/es/guide/ownsand/networking#firewall). No necesita ningún puerto de entrada abierto.
2. Ninguna interfaz de red del dispositivo use una dirección del rango `172.30.0.0/16`. El agente reserva este rango para los enlaces con sus sandboxes. Si alguna dirección está en uso, los sandboxes con acceso saliente no se inician. Los sandboxes sin red no se ven afectados.
3. El reloj del dispositivo esté en hora. OwnSand rechaza los comandos cuando hay una diferencia de varios minutos entre el reloj del dispositivo y el de quien realiza la llamada.

## Servicio {#service}

`sudo ownsand-agent service install` escribe el archivo `/etc/systemd/system/ownsand-agent.service`. Usa la ruta del ejecutable que iniciaste, así que instala primero el agente en su ubicación definitiva. Para consultar la definición sin realizar cambios, ejecuta `ownsand-agent service print`.

| Tarea                          | Comando                                     |
| ------------------------------ | ------------------------------------------- |
| Iniciar y habilitar            | `sudo systemctl enable --now ownsand-agent` |
| Detener                        | `sudo systemctl stop ownsand-agent`         |
| Reiniciar                      | `sudo systemctl restart ownsand-agent`      |
| Consultar el registro          | `sudo journalctl -u ownsand-agent`          |
| Consultar el estado del agente | `sudo ownsand-agent status`                 |

`systemd` vuelve a iniciar el agente 5 segundos después de que se detenga. No lo vuelve a iniciar si el dispositivo no está registrado.

**Advertencia:** Al detener o reiniciar el servicio, se finalizan todos los sandboxes del dispositivo. Antes de realizar tareas programadas, [vacía el dispositivo](/es/guide/ownsand/manage-devices#drain).

## Usar otras rutas

El agente lee su configuración de las variables de entorno. Defínelas para el comando `service install`, que las copia en la definición del servicio. En este ejemplo, todos los datos del agente se guardan en otro disco:

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Usa el mismo valor para cada comando del agente que ejecutes posteriormente, como `status`. La [referencia del agente](/es/guide/ownsand/agent#environment-variables) enumera todas las variables, por ejemplo, `OWNSAND_AGENT_FIRECRACKER_BINARY` para un archivo de Firecracker que no esté en el `PATH`.

## Cambios en la red del dispositivo

Para los sandboxes con acceso saliente, el agente:

- crea un dispositivo de red para cada sandbox. Su nombre empieza por `osb-`.
- habilita el reenvío de IPv4.
- gestiona una tabla de `nftables` llamada `inet ownsand`. La tabla proporciona acceso a internet a los sandboxes y bloquea el acceso al dispositivo y a las redes privadas. El agente no modifica otras tablas.
- reenvía las consultas DNS de los sandboxes al primer servidor de nombres de `/etc/resolv.conf` del dispositivo.

El agente comprueba cada 30 segundos que su tabla exista y vuelve a crearla si otro programa la ha eliminado. Si las reglas de tu cortafuegos descartan el tráfico reenviado, permite el tráfico procedente de los dispositivos `osb-*`.

## Pasos siguientes

- [Imágenes base](/es/guide/ownsand/base-images): los archivos a partir de los cuales se inician los sandboxes de Linux.
- [Gestionar dispositivos](/es/guide/ownsand/manage-devices): límites, actualizaciones y eliminación.
