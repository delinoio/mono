# Networking

This page explains what a sandbox can reach, how your computer connects to a sandbox, and which connections your firewall must allow.

## Network modes of a sandbox {#modes}

You select the mode when you create the sandbox, and you cannot change it later.

| Mode           | CLI                  | Effect                                                                |
| -------------- | -------------------- | --------------------------------------------------------------------- |
| **Outbound**   | `--network outbound` | The sandbox can open connections to the internet. This is the default |
| **No network** | `--network none`     | The sandbox has no network device                                     |

Commands and file operations work in both modes, because they do not use the network of the sandbox.

- Windows sandboxes support only `none`.
- Linux and macOS sandboxes support both modes on all devices that can run them.
- Use `none` for code that must not send data out, or if you want snapshots with [memory state](/guide/ownsand/snapshots-and-templates#contents).

You cannot define a list of allowed addresses. If a sandbox must reach only certain services, use your own proxy or firewall outside the device.

## What an outbound sandbox cannot reach {#blocked}

OwnSand blocks these destinations for each sandbox:

- all addresses of the device itself,
- private and local networks, such as `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `127.0.0.0/8` and `169.254.0.0/16`,
- multicast and reserved ranges, and the private and local ranges of IPv6,
- each network that the device reaches directly or through a route that is not its default route. This includes the local network and the networks behind a VPN,
- on a Linux device with an agent version after 0.4.3, each destination that an IPv4 routing rule (`ip rule`) names and sends to another routing table with its own default route,
- all other sandboxes.

The block also covers cloud metadata addresses such as `169.254.169.254`. If the device's routes change, OwnSand updates the rules. It checks the routes every 30 seconds. If a check fails on a Mac or a Windows device, its sandboxes have no outbound connections until a later check succeeds. A Linux device keeps its previous rules.

A VPN that sends all of the device's traffic through its tunnel does not cut sandboxes off from the internet. The sandboxes then use the tunnel too.

**DNS:** A sandbox uses the device's name server through a DNS service that OwnSand provides. It can therefore resolve your network's internal names, but it cannot connect to private addresses.

## No inbound connections {#inbound}

A sandbox has no address that other computers can reach. OwnSand does not offer port forwarding or public URLs for sandboxes. To test a server in a sandbox, run the client in the same sandbox with `delino ownsand sandbox exec`.

## How your computer reaches a sandbox {#connections}

The CLI and the SDK use two connections:

1. **Control:** They call the OwnSand API over HTTPS, for example to create a sandbox.
2. **Data:** Commands, their output and files go to the device.

For the data, they first try a direct connection to the device. It is an encrypted WebRTC data channel over UDP between your computer and the device. Both sides use OwnSand's STUN service to find their public addresses. In most networks, you do not need to open an inbound port.

If the direct connection fails, they use the relay. The relay forwards the data through Delino servers over HTTPS. Delino can process the data on this path, but it does not store it or write it to logs. The relay has a [price for each GiB](/guide/accounts-billing/prices). To never use the relay, set `OWNSAND_TRANSPORT=peer-to-peer` for the CLI, or `ownsand.TransportPeerToPeer` in the Go SDK.

## Firewall rules {#firewall}

A device needs only outbound connections:

| Destination                                | Port     | Use                                                             |
| ------------------------------------------ | -------- | --------------------------------------------------------------- |
| `ownsand-relay.api.delino.io`              | TCP 443  | Control of the device, and the relay. Required                  |
| `ownsand-relay.api.delino.io`              | UDP 3478 | STUN, for direct connections                                    |
| Any                                        | UDP      | Direct connections to the computers that use the sandboxes      |
| `releases.delino.io`                       | TCP 443  | List of agent releases, and the Linux image for `image install` |
| `github.com` and `*.githubusercontent.com` | TCP 443  | Download of agent updates                                       |
| `*.r2.cloudflarestorage.com`               | TCP 443  | Export and download of snapshots                                |
| Apple servers                              | TCP 443  | macOS image build without `--ipsw`                              |

A computer that uses sandboxes needs:

| Destination                   | Port     | Use                                            |
| ----------------------------- | -------- | ---------------------------------------------- |
| `ownsand.api.delino.io`       | TCP 443  | OwnSand API. Required                          |
| `ownsand-relay.api.delino.io` | TCP 443  | Relay. Required if the direct connection fails |
| `ownsand-relay.api.delino.io` | UDP 3478 | STUN, for direct connections                   |
| Any                           | UDP      | Direct connections to the devices              |

If you block UDP, everything works through the relay. If the device and the computer are on the same network and UDP is allowed between them, the data stays on that network.

**HTTP/2 is required.** The connection from a device to `ownsand-relay.api.delino.io` must be HTTP/2 from end to end. A proxy that decrypts the TLS connection and supports only HTTP/1.1 does not work, and the device stays offline.

## Next steps

- [Security and data](/guide/ownsand/security): what each part of OwnSand can see.
- [Troubleshooting](/guide/ownsand/troubleshooting): connections that fail.
