# Rede

Esta página explica o que um sandbox pode acessar, como seu computador se conecta a um sandbox e quais conexões seu firewall deve permitir.

## Modos de rede de um sandbox {#modes}

Você seleciona o modo ao criar o sandbox e não pode alterá-lo depois.

| Modo         | CLI                  | Efeito                                                               |
| ------------ | -------------------- | -------------------------------------------------------------------- |
| **Saída**    | `--network outbound` | O sandbox pode iniciar conexões com a internet. Este é o modo padrão |
| **Sem rede** | `--network none`     | O sandbox não tem dispositivo de rede                                |

Os comandos e as operações com arquivos funcionam nos dois modos, pois não usam a rede do sandbox.

- Os sandboxes do Windows são compatíveis apenas com `none`.
- Os sandboxes do Linux e do macOS são compatíveis com os dois modos em todos os dispositivos que podem executá-los.
- Use `none` para código que não deve enviar dados para fora ou se quiser snapshots com o [estado da memória](/pt-BR/guide/ownsand/snapshots-and-templates#contents).

Não é possível definir uma lista de endereços permitidos. Se um sandbox só puder acessar determinados serviços, use seu próprio proxy ou firewall fora do dispositivo.

## O que um sandbox com rede de saída não pode acessar {#blocked}

O OwnSand bloqueia os seguintes destinos para cada sandbox:

- todos os endereços do próprio dispositivo,
- redes privadas e locais, como `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `127.0.0.0/8` e `169.254.0.0/16`,
- faixas de multicast e reservadas, além das faixas privadas e locais do IPv6,
- todas as redes que o dispositivo acessa diretamente ou por uma rota que não seja a rota padrão. Isso inclui a rede local e as redes por trás de uma VPN,
- em um dispositivo Linux com uma versão do agente posterior à 0.4.3, cada destino que uma regra de roteamento IPv4 (`ip rule`) indica e envia para outra tabela de roteamento com sua própria rota padrão,
- todos os outros sandboxes.

O bloqueio também abrange endereços de metadados da nuvem, como `169.254.169.254`. Se as rotas do dispositivo mudarem, o OwnSand ajustará as regras. Ele verifica as rotas a cada 30 segundos. Se uma verificação falhar em um Mac ou em um dispositivo Windows, os sandboxes dele ficam sem conexões de saída até que uma verificação posterior seja bem-sucedida. Um dispositivo Linux mantém as regras anteriores.

Uma VPN que direciona todo o tráfego do dispositivo pelo túnel não bloqueia o acesso dos sandboxes à internet. Nesse caso, os sandboxes também usam esse túnel.

**DNS:** Um sandbox usa o servidor de nomes do dispositivo por um serviço DNS fornecido pelo OwnSand. Assim, o sandbox pode resolver nomes internos da sua rede, mas não pode se conectar a endereços privados.

## Sem conexões de entrada {#inbound}

Um sandbox não tem um endereço acessível a outros computadores. O OwnSand não oferece encaminhamento de portas nem uma URL pública para o sandbox. Para testar um servidor em um sandbox, execute o cliente no mesmo sandbox com `delino ownsand sandbox exec`.

## Como seu computador se conecta a um sandbox {#connections}

A CLI e o SDK usam duas conexões:

1. **Controle:** Fazem chamadas à API do OwnSand via HTTPS, por exemplo, para criar um sandbox.
2. **Dados:** Os comandos, suas saídas e os arquivos são enviados ao dispositivo.

Para transferir os dados, a CLI e o SDK primeiro tentam uma conexão direta com o dispositivo. Trata-se de um canal de dados WebRTC criptografado via UDP entre seu computador e o dispositivo. Os dois lados usam o serviço STUN do OwnSand para descobrir seus endereços públicos. Na maioria das redes, não é necessário abrir uma porta de entrada.

Se a conexão direta falhar, a CLI e o SDK usarão o relay. O relay encaminha os dados pelos servidores da Delino via HTTPS. A Delino pode processar os dados nesse trajeto, mas não os armazena nem os registra em logs. O relay é [cobrado por GiB](/pt-BR/guide/accounts-billing/prices). Para nunca usá-lo, defina `OWNSAND_TRANSPORT=peer-to-peer` na CLI ou `ownsand.TransportPeerToPeer` no SDK Go.

## Regras de firewall {#firewall}

Um dispositivo precisa apenas de conexões de saída:

| Destino                                  | Porta    | Uso                                                              |
| ---------------------------------------- | -------- | ---------------------------------------------------------------- |
| `ownsand-relay.api.delino.io`            | TCP 443  | Controle do dispositivo e relay. Obrigatória                     |
| `ownsand-relay.api.delino.io`            | UDP 3478 | STUN, para conexões diretas                                      |
| Qualquer destino                         | UDP      | Conexões diretas com os computadores que usam os sandboxes       |
| `releases.delino.io`                     | TCP 443  | Lista de versões do agente e a imagem Linux para `image install` |
| `github.com` e `*.githubusercontent.com` | TCP 443  | Download de atualizações do agente                               |
| `*.r2.cloudflarestorage.com`             | TCP 443  | Exportação e download de snapshots                               |
| Servidores da Apple                      | TCP 443  | Criação de imagens do macOS sem `--ipsw`                         |

Um computador que usa sandboxes precisa das seguintes conexões:

| Destino                       | Porta    | Uso                                           |
| ----------------------------- | -------- | --------------------------------------------- |
| `ownsand.api.delino.io`       | TCP 443  | API do OwnSand. Obrigatória                   |
| `ownsand-relay.api.delino.io` | TCP 443  | Relay. Obrigatória se a conexão direta falhar |
| `ownsand-relay.api.delino.io` | UDP 3478 | STUN, para conexões diretas                   |
| Qualquer destino              | UDP      | Conexões diretas com os dispositivos          |

Se você bloquear o UDP, tudo funcionará pelo relay. Se o dispositivo e o computador estiverem na mesma rede e o tráfego UDP for permitido entre eles, os dados permanecerão nessa rede.

**O HTTP/2 é obrigatório.** A conexão de um dispositivo com `ownsand-relay.api.delino.io` deve usar HTTP/2 de ponta a ponta. Um proxy que descriptografa a conexão TLS e só é compatível com HTTP/1.1 não funciona, e o dispositivo permanece offline.

## Próximos passos

- [Segurança e dados](/pt-BR/guide/ownsand/security): o que cada componente do OwnSand pode ver.
- [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting): falhas de conexão.
