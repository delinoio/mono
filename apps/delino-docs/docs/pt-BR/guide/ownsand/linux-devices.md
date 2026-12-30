# Dispositivos Linux

Um dispositivo Linux executa cada sandbox como uma microVM do Firecracker no KVM. Esta página lista os requisitos e explica o que o agente altera na máquina. O [guia de início rápido](/pt-BR/guide/ownsand/quickstart#install-the-agent) apresenta as etapas de instalação.

## Requisitos

| Item                    | Requisito                                                                                           |
| ----------------------- | --------------------------------------------------------------------------------------------------- |
| Processador             | `amd64` ou `arm64` com virtualização de hardware                                                    |
| KVM                     | Acesso de leitura e gravação a `/dev/kvm`                                                           |
| Firecracker             | `v1.17.0`, no `PATH` do serviço. Um executável estático, como o arquivo distribuído com a versão    |
| Ferramentas de rede     | `ip` e `nft`, para sandboxes com acesso de saída à rede                                             |
| Permissões              | O serviço é executado como root. Um usuário com apenas as capabilities do Linux não é suficiente    |
| IDs de usuário          | IDs de usuário e grupo de `2000000000` a `2000016383` livres, para uso exclusivo dos sandboxes      |
| Diretório de estado     | Um sistema de arquivos que permita a execução de programas, links físicos e arquivos de dispositivo |
| Gerenciador de serviços | `systemd`, para a definição de serviço fornecida                                                    |
| Disco                   | Espaço para a imagem base e para os discos completos de todos os sandboxes ao mesmo tempo           |

O agente também inicia com outras versões do Firecracker, mas, nesse caso, o status do agente informa que ele foi testado com a versão `v1.17.0`.

O disco de cada sandbox é uma cópia da imagem base. Um sistema de arquivos com suporte à cópia na gravação (copy-on-write) de arquivos, como o XFS com reflinks ou o Btrfs, torna essa cópia rápida. Em outros sistemas de arquivos, o agente copia os dados. Nesses sistemas, a restauração de um snapshot com o [estado da memória](/pt-BR/guide/ownsand/snapshots-and-templates#contents) também exige espaço livre para uma cópia da memória.

## Preparar a instalação

Antes de seguir o guia de início rápido, verifique se:

1. O dispositivo consegue abrir conexões com os hosts da [tabela de firewall](/pt-BR/guide/ownsand/networking#firewall). Ele não precisa de nenhuma porta de entrada aberta.
2. Nenhuma interface de rede do dispositivo usa um endereço no intervalo `172.30.0.0/16`. O agente reserva esse intervalo para as conexões com os sandboxes. Se algum endereço estiver em uso, os sandboxes com acesso de saída à rede não iniciarão. Os sandboxes sem rede não serão afetados.
3. O relógio do dispositivo está correto. O OwnSand rejeita comandos quando há uma diferença de vários minutos entre o relógio do dispositivo e o de quem envia o comando.

## Ambiente de isolamento do Firecracker {#jail}

O agente executa o processo do Firecracker de cada sandbox em um ambiente de isolamento próprio (jail):

- O processo é executado com um usuário e um grupo próprios, cujos IDs estão entre os reservados, e não como root.
- Um `chroot` restringe o processo a um diretório privado com os arquivos do sandbox.
- Se o sandbox usa o modo de rede `none`, o processo também não tem acesso à rede.

O próprio agente configura o ambiente de isolamento, portanto você não precisa do programa `jailer` do Firecracker. Se o agente não conseguir configurar o ambiente de isolamento, o sandbox não iniciará.

O agente usa ambientes de isolamento a partir da versão 0.4.0. Se você alterou o serviço para que ele seja executado como outro usuário com capabilities do Linux, volte a configurá-lo para execução como root antes da atualização.

## Serviço {#service}

O comando `sudo ownsand-agent service install` grava o arquivo `/etc/systemd/system/ownsand-agent.service`. Ele usa o caminho do executável que você iniciou, portanto instale primeiro o agente no local definitivo. Para ver a definição sem alterar nada, execute `ownsand-agent service print`.

| Tarefa                       | Comando                                     |
| ---------------------------- | ------------------------------------------- |
| Iniciar e habilitar          | `sudo systemctl enable --now ownsand-agent` |
| Parar                        | `sudo systemctl stop ownsand-agent`         |
| Reiniciar                    | `sudo systemctl restart ownsand-agent`      |
| Consultar o log              | `sudo journalctl -u ownsand-agent`          |
| Consultar o estado do agente | `sudo ownsand-agent status`                 |

O `systemd` reinicia o agente 5 segundos depois que ele para, a menos que o dispositivo não esteja registrado.

**Aviso:** Por padrão, parar ou reiniciar o serviço encerra todos os sandboxes do dispositivo, inclusive os [sandboxes pausados](/pt-BR/guide/ownsand/sandboxes#pause). Antes de uma manutenção planejada, [drene o dispositivo](/pt-BR/guide/ownsand/manage-devices#drain).

## Usar outros caminhos

O agente lê as configurações das variáveis de ambiente. Defina essas variáveis ao executar `service install`, que as copia para a definição do serviço. Neste exemplo, todos os dados do agente ficam em outro disco. Não monte esse disco com `noexec` ou `nodev`.

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Use o mesmo valor em todos os comandos do agente que você executar depois, como `status`. A [referência do agente](/pt-BR/guide/ownsand/agent#environment-variables) lista todas as variáveis, por exemplo, `OWNSAND_AGENT_FIRECRACKER_BINARY` para um arquivo do Firecracker que não esteja no `PATH`.

## Alterações na rede do dispositivo

Para sandboxes com acesso de saída à rede, o agente:

- cria um dispositivo de rede para cada sandbox. O nome começa com `osb-`.
- habilita o encaminhamento de pacotes IPv4, se estiver desativado, enquanto sandboxes com acesso de saída estão em execução e depois restaura a configuração anterior. Enquanto o agente o mantém ativado, ele bloqueia novos roteamentos entre as outras interfaces de rede do dispositivo. Se o dispositivo precisar rotear tráfego, por exemplo para uma VPN ou um runtime de contêineres, defina `net.ipv4.ip_forward=1` de forma permanente antes de criar sandboxes.
- gerencia uma tabela do `nftables` chamada `inet ownsand`. A tabela permite que os sandboxes acessem a internet e bloqueia o acesso ao dispositivo e a redes privadas. O agente não altera outras tabelas.
- encaminha as consultas DNS dos sandboxes para o primeiro servidor de nomes listado no arquivo `/etc/resolv.conf` do dispositivo.

A cada 30 segundos, o agente verifica se a tabela ainda existe e a recria se outro programa a tiver removido. Se as regras do seu firewall descartarem o tráfego encaminhado, permita o tráfego proveniente dos dispositivos `osb-*`.

## Próximas etapas

- [Imagens base](/pt-BR/guide/ownsand/base-images): os arquivos a partir dos quais os sandboxes Linux são iniciados.
- [Gerenciar dispositivos](/pt-BR/guide/ownsand/manage-devices): limites, atualizações e remoção.
