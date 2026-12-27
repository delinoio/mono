# Dispositivos Linux

Um dispositivo Linux executa cada sandbox como uma microVM do Firecracker sobre o KVM. Esta página apresenta os requisitos e explica o que o agente altera na máquina. O [guia de início rápido](/pt-BR/guide/ownsand/quickstart#install-the-agent) contém as etapas de instalação.

## Requisitos

| Item                    | Requisito                                                                                           |
| ----------------------- | --------------------------------------------------------------------------------------------------- |
| Processador             | `amd64` ou `arm64` com virtualização por hardware                                                   |
| KVM                     | Acesso de leitura e gravação a `/dev/kvm`                                                           |
| Firecracker             | `v1.17.0`, no `PATH` do serviço. Um executável estático, como o arquivo da versão publicada         |
| Ferramentas de rede     | `ip` e `nft`, para sandboxes com acesso de saída à rede                                             |
| Permissões              | O serviço é executado como root. Um usuário que tenha apenas capabilities do Linux não é suficiente |
| IDs de usuário          | Os IDs de usuário e de grupo de `2000000000` a `2000016383` estão livres, apenas para os sandboxes  |
| Diretório de estado     | Um sistema de arquivos que permita executar programas, criar hard links e arquivos de dispositivo   |
| Gerenciador de serviços | `systemd`, para a definição de serviço fornecida                                                    |
| Disco                   | Espaço para a imagem base e para os discos completos de todos os sandboxes ao mesmo tempo           |

O agente também inicia com outra versão do Firecracker, mas o status dele informa que ele foi testado com a `v1.17.0`.

O disco de cada sandbox é uma cópia da imagem base. Um sistema de arquivos que oferece cópia na gravação (copy-on-write) para arquivos, como o XFS com reflinks ou o Btrfs, torna essa cópia rápida. Em outros sistemas de arquivos, o agente copia os dados. Neles, restaurar um snapshot com [estado da memória](/pt-BR/guide/ownsand/snapshots-and-templates#contents) também requer espaço livre para uma cópia da memória.

## Preparar a instalação

Antes de seguir o guia de início rápido, verifique se:

1. O dispositivo consegue abrir conexões com os hosts da [tabela de firewall](/pt-BR/guide/ownsand/networking#firewall). Não é necessário abrir nenhuma porta de entrada.
2. Nenhuma interface de rede do dispositivo usa um endereço no intervalo `172.30.0.0/16`. O agente reserva esse intervalo para as conexões com seus sandboxes. Se algum endereço estiver em uso, os sandboxes com acesso de saída à rede não conseguirão iniciar. Os sandboxes sem rede não serão afetados.
3. O relógio do dispositivo está correto. O OwnSand rejeita comandos quando há uma diferença de alguns minutos entre o relógio do dispositivo e o de quem envia o comando.

## Jail do Firecracker {#jail}

O agente executa o processo do Firecracker de cada sandbox em uma jail própria:

- O processo é executado como um usuário e um grupo separados, dentre os IDs reservados, e não como root.
- Um `chroot` o limita a um diretório privado com os arquivos do seu sandbox.
- Em um sandbox com o modo de rede `none`, o processo também não tem rede.

O próprio agente prepara a jail, portanto você não precisa do programa `jailer` do Firecracker. Se o agente não conseguir preparar a jail, o sandbox não inicia.

As jails são usadas a partir da versão 0.4.0 do agente. Se você alterou o serviço para executá-lo como outro usuário com capabilities do Linux, volte para root antes da atualização.

## Serviço {#service}

O comando `sudo ownsand-agent service install` grava o arquivo `/etc/systemd/system/ownsand-agent.service`. Ele usa o caminho do executável que você iniciou, portanto, instale primeiro o agente no local definitivo. Para ler a definição sem fazer alterações, execute `ownsand-agent service print`.

| Tarefa                       | Comando                                     |
| ---------------------------- | ------------------------------------------- |
| Iniciar e habilitar          | `sudo systemctl enable --now ownsand-agent` |
| Parar                        | `sudo systemctl stop ownsand-agent`         |
| Reiniciar                    | `sudo systemctl restart ownsand-agent`      |
| Consultar o log              | `sudo journalctl -u ownsand-agent`          |
| Consultar o estado do agente | `sudo ownsand-agent status`                 |

O `systemd` reinicia o agente 5 segundos após a interrupção, a menos que o dispositivo não esteja registrado.

**Aviso:** Parar ou reiniciar o serviço encerra todos os sandboxes do dispositivo. Antes de uma manutenção programada, [drene o dispositivo](/pt-BR/guide/ownsand/manage-devices#drain).

## Usar outros caminhos

O agente lê as configurações das variáveis de ambiente. Defina-as ao executar `service install`, que as copia para a definição do serviço. Este exemplo mantém todos os dados do agente em outro disco: Não monte esse disco com `noexec` nem `nodev`.

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Use o mesmo valor em cada comando posterior do agente, como `status`. A [referência do agente](/pt-BR/guide/ownsand/agent#environment-variables) lista todas as variáveis, como `OWNSAND_AGENT_FIRECRACKER_BINARY`, para indicar um arquivo do Firecracker que não está no `PATH`.

## Alterações na rede do dispositivo

Para sandboxes com acesso de saída à rede, o agente:

- cria um dispositivo de rede para cada sandbox. O nome começa com `osb-`.
- habilita o encaminhamento de IPv4.
- gerencia uma única tabela do `nftables` chamada `inet ownsand`. A tabela concede aos sandboxes acesso à internet e bloqueia o acesso ao dispositivo e às redes privadas. O agente não altera outras tabelas.
- encaminha as consultas DNS dos sandboxes ao primeiro servidor de nomes listado no arquivo `/etc/resolv.conf` do dispositivo.

A cada 30 segundos, o agente verifica se a tabela existe e a recria caso outro programa a tenha removido. Se as suas regras de firewall descartarem o tráfego encaminhado, permita o tráfego proveniente dos dispositivos `osb-*`.

## Próximas etapas

- [Imagens base](/pt-BR/guide/ownsand/base-images): os arquivos usados para iniciar os sandboxes Linux.
- [Gerenciar dispositivos](/pt-BR/guide/ownsand/manage-devices): limites, atualizações e remoção.
