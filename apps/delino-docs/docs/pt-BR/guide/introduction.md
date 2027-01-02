# Introdução

Use o Delino para conectar provedores de modelos, executar builds e agentes de programação no seu hardware ou guardar anotações pessoais e acompanhar tarefas. Comece pelo produto mais adequado à sua tarefa.

## Produtos

| Produto                                               | Finalidade                                                                                                                    |
| ----------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/pt-BR/guide/gateway)                | Ofereça aos aplicativos um único endpoint para seus provedores de modelos. Você gerencia as rotas, as chaves e os orçamentos. |
| [OwnSand](/pt-BR/guide/ownsand)                       | Transforme seus dispositivos Linux, macOS e Windows em uma nuvem privada de sandboxes.                                        |
| [SandRun](/pt-BR/guide/sandrun)                       | Execute jobs do GitHub Actions e sessões de desenvolvimento nos dispositivos da sua organização no OwnSand.                   |
| [SandCrew](/pt-BR/guide/sandcrew)                     | Trabalhe com um agente de programação em um sandbox e revise as alterações no chat.                                           |
| [SandFlow](/pt-BR/guide/sandflow)                     | Combine comandos, agentes e aprovações em um fluxo de trabalho que você pode repetir.                                         |
| [DeliDev](/pt-BR/guide/delidev)                       | Gerencie sessões, execuções e ambientes pelo computador.                                                                      |
| [Lino](/pt-BR/guide/lino)                             | Armazene memórias e acompanhe tarefas (para usuários com acesso ao Lino).                                                     |
| [BYOA](/pt-BR/guide/byoa)                             | Adicione um agente de programação a um aplicativo para desktop. Ele usa o login e o plano do usuário.                         |
| [Contas e faturamento](/pt-BR/guide/accounts-billing) | Use uma única conta para os serviços hospedados e pague pelo uso com crédito pré-pago.                                        |

### Delino Gateway

Use o Delino Gateway quando vários aplicativos ou equipes fizerem chamadas a provedores de modelos. Cada aplicativo recebe uma chave do espaço de trabalho e usa um alias de modelo nas chamadas. Você pode mudar o provedor, o modelo ou as credenciais associados a um alias sem alterar os aplicativos. Também pode definir orçamentos e visualizar cada solicitação.

O Delino Gateway está disponível em versão preliminar para desenvolvimento. Você o hospeda em um servidor Linux com um banco de dados PostgreSQL. O Delino também oferece uma versão preliminar hospedada, o [Gateway Cloud](/pt-BR/guide/gateway/cloud), que exige uma conta Delino.

### OwnSand

Use o OwnSand quando pessoas ou programas precisarem de máquinas isoladas por pouco tempo e você tiver computadores com capacidade ociosa. Cada sandbox é uma máquina virtual em um dos seus dispositivos. Você pode criar, usar e excluir sandboxes pelo console, pela ferramenta de linha de comando ou por um SDK.

O Delino hospeda o plano de controle, que seleciona um dispositivo para cada sandbox e controla o acesso. Os sandboxes em si sempre são executados nos seus dispositivos.

### SandRun

Use o SandRun quando seus dispositivos precisarem processar uma fila de jobs de CI e builds em outro sistema operacional. O SandRun cria um sandbox do OwnSand para cada job ou sessão e o exclui quando o trabalho termina.

### SandCrew e SandFlow

Use o SandCrew para conversar com um único agente. Use o SandFlow para um processo que possa exigir vários agentes, comandos ou decisões. Por exemplo, agende um fluxo de trabalho para executar uma verificação e, em seguida, solicitar aprovação antes que um agente investigue uma falha.

### DeliDev e Lino

Use o DeliDev para gerenciar o trabalho da sua equipe em um aplicativo para desktop. O Lino é um assistente pessoal independente. Ele pode salvar conteúdo sem realizar nenhuma ação com ele. Configure um computador quando quiser que o Lino execute tarefas.

### BYOA

Use o BYOA by Delino ("Bring Your Own Agent", ou "Traga seu próprio agente") ao desenvolver um aplicativo para desktop que precise executar um agente de programação, como o Codex ou o Claude Code. O BYOA localiza o agente no computador do usuário, inicia o agente e exibe as solicitações de permissão dele. O BYOA oferece uma ferramenta de linha de comando, um plugin para Tauri e componentes React.

## Como os produtos funcionam em conjunto

- O Delino Gateway funciona de forma independente. Um gateway que você hospeda não exige uma conta Delino.
- O OwnSand também funciona de forma independente. Você precisa de uma conta Delino, uma organização, uma conta de faturamento e pelo menos um dispositivo.
- O SandRun usa o OwnSand. Ele mantém uma única fila para todo o trabalho, de modo que um job de CI e uma sessão de desenvolvimento possam usar os mesmos dispositivos.
- O SandCrew é executado em sandboxes do OwnSand ou em sessões de desenvolvimento do SandRun. O SandFlow pode executar comandos e scripts no OwnSand ou por meio do SandRun e solicitar agentes do SandCrew. Abra o produto que iniciou o trabalho para acompanhar o progresso.
- O [Delino Console](/pt-BR/guide/getting-started/console) gerencia o acesso da equipe. A [Delino CLI](/pt-BR/guide/getting-started/cli) permite que scripts acessem o OwnSand, o SandRun, o SandCrew, o SandFlow e o servidor MCP compartilhado.
- O BYOA funciona de forma independente. Ele não exige uma conta Delino.

### Exemplo: um servidor Linux e dois Macs

Uma equipe tem um servidor Linux e dois Macs. Ela quer usá-los para CI, agentes de programação e testes de um aplicativo para desktop.

1. O proprietário cria uma equipe no Delino Console, [vincula uma conta de faturamento](/pt-BR/guide/accounts-billing#set-up-billing) para o OwnSand e o SandRun e adiciona os três computadores, definindo limites para cada um.
2. O proprietário concede a um membro da equipe acesso de administrador ao SandRun. O administrador conecta o GitHub na mesma organização.
3. O administrador cria perfis de executor, por exemplo, `linux-build` com prioridade alta e `mac-test` com prioridade mais baixa.
4. Um desenvolvedor envia um commit. O fluxo de trabalho usa o rótulo `sandrun-linux-build`, então o SandRun cria um sandbox no servidor Linux e executa o job nele.
5. Um agente de programação em um notebook precisa testar uma alteração no macOS. Ele cria uma sessão de desenvolvimento, copia o projeto para o sandbox e executa os testes em um dos Macs.
6. Os Macs estão ocupados, então as próximas solicitações aguardam na mesma fila. O SandRun inicia primeiro a solicitação de maior prioridade.
7. A equipe também executa o Delino Gateway em um servidor próprio. Os agentes de programação usam um único alias de modelo nas chamadas, e o administrador define um orçamento para eles. O SandRun e o OwnSand não precisam do gateway, e o gateway não precisa deles.

No fim do mês, a conta de faturamento mostra o uso do OwnSand referente a todo esse trabalho e as cobranças do SandRun pelos trabalhos de CI. O OwnSand não cobra por dispositivos, membros nem pelo tempo de execução dos sandboxes. Consulte [Preços e uso](/pt-BR/guide/accounts-billing/prices).

## Onde ficam seus dados

| Dados                                                                         | Local                                                                                                                                                          |
| ----------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Banco de dados, identidades e chaves de provedores do Gateway auto-hospedado  | Na sua instalação do Delino Gateway. Consulte [Gateway Cloud](/pt-BR/guide/gateway/cloud) para conhecer os modos hospedado e híbrido.                          |
| Prompts e sessões de um agente do BYOA                                        | No computador do usuário e no provedor de modelos do agente. O Delino não recebe nada.                                                                         |
| Discos dos sandboxes e snapshots locais                                       | No dispositivo que executa o sandbox.                                                                                                                          |
| Snapshots exportados                                                          | No armazenamento gerenciado pelo Delino. Um snapshot só sai de um dispositivo quando você o exporta.                                                           |
| Saída de comandos interativos e arquivos do OwnSand                           | São enviados diretamente entre seu computador e o dispositivo quando a rede permite. Caso contrário, um retransmissor do Delino os encaminha sem armazená-los. |
| Conversas do SandCrew e alterações em arquivos exibidas no chat               | O SandCrew mantém a [transcrição](/pt-BR/guide/sandcrew/sessions) após o encerramento do sandbox. O agente também envia contexto ao provedor de modelos.       |
| Definições de fluxos de trabalho, memória e resultados das etapas do SandFlow | O SandFlow mantém o [histórico de execuções](/pt-BR/guide/sandflow/runs) para o proprietário do fluxo de trabalho.                                             |
| Originais e documentos gerados pelo Lino                                      | O Lino os armazena na sua conta. A cada interação com o modelo, [trechos](/pt-BR/guide/lino/memories) podem ser enviados ao provedor.                          |
| Organizações, membros, dispositivos e lista de sandboxes                      | Delino Accounts e os serviços de produto que você usa (OwnSand, SandRun, SandCrew, SandFlow, Gateway Cloud)                                                    |
| Contas de faturamento, uso, crédito e faturas                                 | Delino Accounts. A Paddle processa os pagamentos e mantém os dados de pagamento.                                                                               |

## Código-fonte e licenças

O código-fonte está no repositório [delinoio/mono](https://github.com/delinoio/mono).

| Componente                                                          | Licença                                    |
| ------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                                      | Apache License 2.0                         |
| Delino CLI e os SDKs                                                | Apache License 2.0                         |
| BYOA                                                                | Apache License 2.0                         |
| Consoles web e aplicativos DeliDev e Lino                           | Apache License 2.0                         |
| Servidores hospedados                                               | Functional Source License (`FSL-1.1-ALv2`) |
| Agente de dispositivo do OwnSand e seu programa auxiliar no sandbox | Functional Source License (`FSL-1.1-ALv2`) |

Cada versão sob a Functional Source License passa a ser licenciada sob a Apache License 2.0 dois anos após o Delino disponibilizar essa versão. O arquivo de licença de cada versão contém os termos completos.

## Próximas etapas

- Acesse [Primeiros passos](/pt-BR/guide/getting-started) para selecionar um produto e preparar sua conta.
- Para relatar um problema ou pedir ajuda, envie um e-mail para [support@delino.io](mailto:support@delino.io) ou consulte [Obtenha ajuda](/pt-BR/guide/getting-started#get-help).
