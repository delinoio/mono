# OwnSand

O OwnSand transforma os dispositivos da sua equipe em uma nuvem privada de sandboxes. Pessoas e programas criam, usam e excluem sandboxes isolados nesses dispositivos.

## Para quem é o OwnSand

Use o OwnSand quando precisar de máquinas isoladas de curta duração no seu próprio hardware, por exemplo, para ambientes de teste, agentes de programação ou tarefas que executam código não confiável. O [SandRun](/pt-BR/guide/sandrun) usa o OwnSand para executar tarefas do GitHub Actions e sessões de desenvolvimento.

O OwnSand não fornece computadores. Você precisa adicionar pelo menos um dispositivo Linux, macOS ou Windows antes de criar um sandbox.

## Como o OwnSand funciona

- Uma **organização** reúne dispositivos, sandboxes, membros e chaves de API. Nada é compartilhado entre organizações.
- Um **dispositivo** é uma máquina que executa o agente de dispositivo do OwnSand. Ele pertence a uma única organização.
- O **plano de controle** é o serviço hospedado pela Delino. Ele seleciona um dispositivo para cada sandbox e verifica as permissões de acesso. Ele não executa sandboxes.
- Uma **imagem base** é o disco a partir do qual um novo sandbox é iniciado. Você instala ou cria a imagem, e ela permanece no dispositivo.
- Um **sandbox** é uma máquina virtual em um dispositivo. Ele permanece nesse dispositivo até ser encerrado.
- Um **snapshot** salva o disco de um sandbox. Um **modelo** dá um nome a um snapshot para que você possa criar sandboxes a partir dele.

Você pode usar o OwnSand pelo [console](https://console.delino.io/products/ownsand), pela ferramenta de linha de comando `delino` ou pelo SDK de Go. O console não executa comandos em um sandbox nem exibe os arquivos dele. Para isso, use a ferramenta de linha de comando ou o SDK.

## Tempo de vida de um sandbox

Você define os limites de tempo de um sandbox ao criá-lo. O **TTL de inatividade** encerra um sandbox que ninguém está usando. O **TTL máximo** encerra o sandbox em um momento fixo, no máximo 7 dias após a criação. Quando o sandbox atinge qualquer um desses limites, o OwnSand o exclui junto com o disco. O TTL máximo é opcional. Sem ele, o sandbox pode continuar em execução até que você o exclua ou que o TTL de inatividade expire.

## Dispositivos compatíveis

| Dispositivo | Sandboxes      | Requisitos                                                                          |
| ----------- | -------------- | ----------------------------------------------------------------------------------- |
| Linux       | Linux          | `amd64` ou `arm64` com acesso a `/dev/kvm`                                          |
| macOS       | Linux, macOS   | Mac com chip da Apple e macOS 15 ou posterior                                       |
| Windows     | Linux, Windows | Windows Server ou Windows 11 Pro, Enterprise ou Education, com o Hyper-V habilitado |

- O sandbox tem a mesma arquitetura de processador que o dispositivo. O OwnSand não emula outras arquiteturas.
- Cada Mac pode executar no máximo dois sandboxes macOS ao mesmo tempo.
- Os sandboxes Windows exigem um dispositivo x64. Nesta versão, eles não têm acesso à rede.

## Limitações desta versão

- A Delino fornece apenas uma imagem base do Linux. Você precisa criar as imagens base do macOS e do Windows por conta própria.
- O sandbox não aceita conexões de entrada pela rede. Você só pode usá-lo por meio de comandos e arquivos.
- Os comandos não recebem dados pela entrada padrão, por isso os programas interativos não funcionam.
- Parar ou reiniciar o agente de dispositivo encerra os sandboxes em execução e, por padrão, os [sandboxes pausados](/pt-BR/guide/ownsand/sandboxes#pause).
- Um sandbox não é transferido para outro dispositivo.
- O SDK de TypeScript não foi publicado.

## Configurar o OwnSand

- [Início rápido](/pt-BR/guide/ownsand/quickstart): comece com uma conta vazia e execute seu primeiro comando em um sandbox em um dispositivo Linux.
- [Dispositivos Linux](/pt-BR/guide/ownsand/linux-devices), [dispositivos macOS](/pt-BR/guide/ownsand/macos-devices) e [dispositivos Windows](/pt-BR/guide/ownsand/windows-devices): requisitos e instalação.
- [Imagens base](/pt-BR/guide/ownsand/base-images): o que cada imagem contém e como criá-la ou substituí-la.
- [Imagens Linux maiores](/pt-BR/guide/ownsand/larger-linux-image): use uma distribuição Linux com um gerenciador de pacotes.
- [Gerenciar dispositivos](/pt-BR/guide/ownsand/manage-devices): limites, drenagem, atualizações e remoção.

## Usar sandboxes

- [Sandboxes](/pt-BR/guide/ownsand/sandboxes): opções de criação, estados, limites de tempo, pausa e retomada.
- [Comandos e arquivos](/pt-BR/guide/ownsand/commands-and-files): execute comandos e copie arquivos.
- [Snapshots e modelos](/pt-BR/guide/ownsand/snapshots-and-templates): salve um sandbox já preparado e inicie outros a partir dele.
- [Rede](/pt-BR/guide/ownsand/networking): modos de rede, conexões e regras de firewall.

## Administração e referência

- [Organizações e acesso](/pt-BR/guide/ownsand/organizations): membros, funções e chaves de API.
- [Ferramenta de linha de comando](/pt-BR/guide/ownsand/cli), [agente de dispositivo](/pt-BR/guide/ownsand/agent) e [SDK de Go](/pt-BR/guide/ownsand/go-sdk).
- [Segurança e dados](/pt-BR/guide/ownsand/security): quais dados são armazenados, onde ficam e como substituir credenciais.
- [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting): mensagens, causas e soluções.

A página [Contas e faturamento](/pt-BR/guide/accounts-billing) lista os preços do OwnSand.
