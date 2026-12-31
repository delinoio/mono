# Redes

En esta página se explica a qué destinos puede acceder un sandbox, cómo se conecta su equipo a un sandbox y qué conexiones debe permitir su cortafuegos.

## Modos de red de un sandbox {#modes}

El modo se elige al crear el sandbox y no se puede cambiar más adelante.

| Modo        | CLI                  | Efecto                                                                            |
| ----------- | -------------------- | --------------------------------------------------------------------------------- |
| **Salida**  | `--network outbound` | El sandbox puede establecer conexiones a internet. Este es el modo predeterminado |
| **Sin red** | `--network none`     | El sandbox no tiene ningún dispositivo de red                                     |

Los comandos y las operaciones con archivos funcionan en ambos modos porque no utilizan la red del sandbox.

- Los sandboxes de Windows solo admiten el modo `none`.
- Los sandboxes de Linux y macOS admiten ambos modos en todos los dispositivos que pueden ejecutarlos.
- Use `none` para el código que no deba enviar datos al exterior o si quiere crear instantáneas con el [estado de la memoria](/es/guide/ownsand/snapshots-and-templates#contents).

No puede definir una lista de direcciones permitidas. Si un sandbox debe acceder solo a determinados servicios, utilice su propio proxy o cortafuegos fuera del dispositivo.

## Destinos a los que no puede acceder un sandbox en modo saliente {#blocked}

OwnSand bloquea los siguientes destinos para cada sandbox:

- todas las direcciones del propio dispositivo,
- las redes privadas y locales, como `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `127.0.0.0/8` y `169.254.0.0/16`,
- los rangos de multidifusión y reservados, así como los rangos privados y locales de IPv6,
- todas las redes a las que el dispositivo accede directamente o a través de una ruta distinta de la predeterminada. Esto incluye la red local y las redes detrás de una VPN,
- en un dispositivo Linux con una versión del agente posterior a la 0.4.3, cada destino que una regla de enrutamiento IPv4 (`ip rule`) indica y envía a otra tabla de enrutamiento con su propia ruta predeterminada,
- todos los demás sandboxes.

El bloqueo también abarca las direcciones de metadatos de la nube, como `169.254.169.254`. Si cambian las rutas del dispositivo, OwnSand actualiza las reglas. Comprueba las rutas cada 30 segundos. Si una comprobación falla en un Mac o en un dispositivo Windows, sus sandboxes no tendrán conexiones salientes hasta que otra comprobación posterior tenga éxito. Un dispositivo Linux conserva las reglas anteriores.

Una VPN que dirige todo el tráfico del dispositivo a través de su túnel no bloquea el acceso a internet de los sandboxes. En ese caso, los sandboxes también utilizan ese túnel.

**DNS:** El sandbox utiliza el servidor de nombres del dispositivo a través de un servicio DNS que proporciona OwnSand. Por tanto, el sandbox puede resolver nombres internos de su red, pero no puede conectarse a direcciones privadas.

## Sin conexiones entrantes {#inbound}

Un sandbox no tiene ninguna dirección a la que puedan acceder otros equipos. OwnSand no ofrece reenvío de puertos ni una URL pública para los sandboxes. Para probar un servidor en un sandbox, ejecute el cliente en el mismo sandbox con `delino ownsand sandbox exec`.

## Cómo se conecta su equipo a un sandbox {#connections}

La CLI y el SDK utilizan dos conexiones:

1. **Control:** Realizan llamadas a la API de OwnSand a través de HTTPS, por ejemplo, para crear un sandbox.
2. **Datos:** Los comandos, su salida y los archivos se transmiten al dispositivo.

Para transmitir los datos, primero intentan establecer una conexión directa con el dispositivo. Se trata de un canal de datos WebRTC cifrado sobre UDP entre su equipo y el dispositivo. Ambos extremos utilizan el servicio STUN de OwnSand para averiguar sus direcciones públicas. En la mayoría de las redes no es necesario abrir ningún puerto de entrada.

Si falla la conexión directa, utilizan el servicio de retransmisión. Este servicio reenvía los datos a través de los servidores de Delino mediante HTTPS. Delino puede procesar los datos que se transmiten por esta vía, pero no los almacena ni los guarda en registros. El servicio de retransmisión se cobra con un [precio por GiB](/es/guide/accounts-billing/prices). Para no usarlo nunca, establezca `OWNSAND_TRANSPORT=peer-to-peer` para la CLI o `ownsand.TransportPeerToPeer` en el SDK de Go.

## Reglas del cortafuegos {#firewall}

El dispositivo solo necesita conexiones salientes:

| Destino                                  | Puerto   | Uso                                                                     |
| ---------------------------------------- | -------- | ----------------------------------------------------------------------- |
| `ownsand-relay.api.delino.io`            | TCP 443  | Control del dispositivo y servicio de retransmisión. Obligatorio        |
| `ownsand-relay.api.delino.io`            | UDP 3478 | STUN para conexiones directas                                           |
| Cualquiera                               | UDP      | Conexiones directas con los equipos que utilizan los sandboxes          |
| `releases.delino.io`                     | TCP 443  | Lista de versiones del agente y la imagen de Linux para `image install` |
| `github.com` y `*.githubusercontent.com` | TCP 443  | Descarga de actualizaciones del agente                                  |
| `*.r2.cloudflarestorage.com`             | TCP 443  | Exportación y descarga de instantáneas                                  |
| Servidores de Apple                      | TCP 443  | Creación de imágenes de macOS sin `--ipsw`                              |

Un equipo que utiliza sandboxes necesita las siguientes conexiones:

| Destino                       | Puerto   | Uso                                                                 |
| ----------------------------- | -------- | ------------------------------------------------------------------- |
| `ownsand.api.delino.io`       | TCP 443  | API de OwnSand. Obligatorio                                         |
| `ownsand-relay.api.delino.io` | TCP 443  | Servicio de retransmisión. Obligatorio si falla la conexión directa |
| `ownsand-relay.api.delino.io` | UDP 3478 | STUN para conexiones directas                                       |
| Cualquiera                    | UDP      | Conexiones directas con los dispositivos                            |

Si bloquea UDP, todo funciona a través del servicio de retransmisión. Si el dispositivo y el equipo están en la misma red y se permite el tráfico UDP entre ellos, los datos permanecen en esa red.

**HTTP/2 es obligatorio.** La conexión del dispositivo a `ownsand-relay.api.delino.io` debe utilizar HTTP/2 de extremo a extremo. Un proxy que descifra la conexión TLS y solo admite HTTP/1.1 no funciona, y el dispositivo permanece sin conexión.

## Próximos pasos

- [Seguridad y datos](/es/guide/ownsand/security): qué puede ver cada componente de OwnSand.
- [Solución de problemas](/es/guide/ownsand/troubleshooting): fallos de conexión.
