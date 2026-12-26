# Introdução

A Delino desenvolve ferramentas para equipes de desenvolvimento que executam cargas de trabalho de IA, sandboxes e jobs de CI em hardware próprio. Delino Gateway, OwnSand e BYOA funcionam de forma independente. O SandRun usa o OwnSand para executar suas tarefas.

## Produtos

| Produto                                            | Finalidade                                                                                                                                     |
| -------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/pt-BR/guide/gateway)             | Ofereça às aplicações um único endpoint para seus provedores de modelos. Você gerencia as rotas, as chaves e os orçamentos.                    |
| [OwnSand](/pt-BR/guide/ownsand)                    | Transforme seus dispositivos Linux, macOS e Windows em uma nuvem privada de sandboxes.                                                         |
| [SandRun](/pt-BR/guide/sandrun)                    | Execute jobs do GitHub Actions, sessões de agentes de programação e sessões de desenvolvimento nos dispositivos da sua organização do OwnSand. |
| [BYOA](/pt-BR/guide/byoa)                          | Adicione um agente de programação a uma aplicação para desktop usando o login e o plano do usuário.                                            |
| [Contas e cobrança](/pt-BR/guide/accounts-billing) | Use uma única conta para os serviços hospedados e pague pelo uso com créditos pré-pagos.                                                       |

### Delino Gateway

Use o Delino Gateway quando várias aplicações ou equipes fizerem chamadas a provedores de modelos. Cada aplicação recebe uma chave de espaço de trabalho e faz chamadas usando um alias de modelo. Você pode trocar o provedor, o modelo ou as credenciais associados a um alias sem alterar as aplicações. Também pode definir orçamentos e visualizar cada solicitação.

O Delino Gateway está em versão preliminar para desenvolvimento. Você o hospeda em um servidor Linux com um banco de dados PostgreSQL. A Delino também oferece uma versão preliminar hospedada, o [Gateway Cloud](/pt-BR/guide/gateway), que exige uma conta da Delino.

### OwnSand

Use o OwnSand quando pessoas ou programas precisarem de máquinas isoladas por pouco tempo e você tiver computadores com capacidade disponível. Cada sandbox é uma máquina virtual em um dos seus dispositivos. Você pode criar, usar e excluir sandboxes pelo console, pela ferramenta de linha de comando ou por um SDK.

A Delino hospeda o plano de controle, que seleciona um dispositivo para cada sandbox e controla o acesso. Os sandboxes em si sempre são executados nos seus dispositivos.

### SandRun

Use o SandRun quando os dispositivos precisarem processar uma fila de tarefas: jobs de CI, agentes de programação e builds em outro sistema operacional. O SandRun cria um sandbox do OwnSand para cada job ou sessão e o exclui quando o trabalho termina.

### BYOA

Use o BYOA da Delino ("Bring Your Own Agent", ou "Traga seu próprio agente") ao desenvolver uma aplicação para desktop que precise executar um agente de programação, como o Codex ou o Claude Code. O BYOA localiza o agente no computador do usuário, inicia sua execução e exibe as solicitações de permissão do agente. Ele inclui uma ferramenta de linha de comando, um plugin para Tauri e componentes React.

## Como os produtos funcionam em conjunto

- O Delino Gateway funciona de forma independente. Se você mesmo hospedar o gateway, não precisará de uma conta da Delino.
- O OwnSand também funciona de forma independente. Você precisa de uma conta da Delino, uma organização, uma conta de cobrança e pelo menos um dispositivo.
- O SandRun usa o OwnSand. Ele mantém uma única fila para todas as tarefas, de modo que um job de CI e uma sessão de agente podem usar os mesmos dispositivos.
- O BYOA funciona de forma independente. Não exige uma conta da Delino.

### Exemplo: um servidor Linux e dois Macs

Uma equipe tem um servidor Linux e dois Macs. Ela quer usá-los para CI, para executar agentes de programação e para testar uma aplicação para desktop.

1. Um administrador cria uma organização no OwnSand, vincula uma conta de cobrança e adiciona os três computadores como dispositivos. O administrador define quanto da capacidade de cada computador os sandboxes podem usar.
2. O administrador cria uma organização no SandRun, vincula-a à organização do OwnSand e conecta o GitHub.
3. O administrador cria perfis de runners, por exemplo, `linux-build` com prioridade alta e `mac-test` com prioridade mais baixa.
4. Um desenvolvedor envia um commit. O fluxo de trabalho usa o rótulo `sandrun-linux-build`, então o SandRun cria um sandbox no servidor Linux e executa o job nele.
5. Um agente de programação em um notebook precisa testar uma alteração no macOS. Ele cria uma sessão de desenvolvimento, copia o projeto para o sandbox e executa os testes em um dos Macs.
6. Os Macs estão ocupados. As próximas solicitações aguardam na mesma fila, e o SandRun inicia primeiro a solicitação com a prioridade mais alta.
7. A equipe também executa o Delino Gateway em um servidor próprio. Os agentes de programação fazem chamadas usando um único alias de modelo, e o administrador define um orçamento para eles. O SandRun e o OwnSand não precisam do gateway, e o gateway não precisa deles.

No fim do mês, a conta de cobrança mostra o uso do OwnSand referente a todas essas tarefas. O OwnSand não cobra por dispositivos, membros nem pelo tempo de execução dos sandboxes. Consulte [Preços e uso](/pt-BR/guide/accounts-billing/prices).

## Onde ficam seus dados

| Dados                                                          | Local                                                                                                                                                                            |
| -------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Banco de dados do gateway, identidades e chaves dos provedores | Na sua instalação do Delino Gateway.                                                                                                                                             |
| Prompts e sessões de um agente no BYOA                         | No computador do usuário e no provedor de modelos do agente. A Delino não recebe nada.                                                                                           |
| Discos dos sandboxes e snapshots locais                        | No dispositivo que executa o sandbox.                                                                                                                                            |
| Snapshots exportados                                           | No armazenamento gerenciado pela Delino. Um snapshot só sai de um dispositivo quando você o exporta.                                                                             |
| Saída de comandos e conteúdo de arquivos                       | São enviados diretamente entre seu computador e o dispositivo quando a rede permite. Caso contrário, um servidor de retransmissão da Delino encaminha os dados sem armazená-los. |
| Organizações, membros, dispositivos e lista de sandboxes       | Nos planos de controle do OwnSand e do SandRun, hospedados pela Delino.                                                                                                          |
| Contas de cobrança, uso, créditos e faturas                    | No Delino Accounts. A Polar processa os pagamentos e mantém os dados de pagamento.                                                                                               |

## Código-fonte e licenças

O código-fonte está no repositório [delinoio/mono](https://github.com/delinoio/mono).

| Componente                                                          | Licença                                    |
| ------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                                      | Licença Apache 2.0                         |
| CLI do OwnSand, CLI do SandRun e SDKs                               | Licença Apache 2.0                         |
| BYOA                                                                | Licença Apache 2.0                         |
| Consoles web                                                        | Licença Apache 2.0                         |
| Servidores hospedados                                               | Functional Source License (`FSL-1.1-ALv2`) |
| Agente de dispositivo do OwnSand e seu programa auxiliar no sandbox | Functional Source License (`FSL-1.1-ALv2`) |

Cada versão sob a Functional Source License passa a ser regida pela Licença Apache 2.0 dois anos após a Delino disponibilizar essa versão. O arquivo de licença de cada versão contém os termos completos.

## Próximos passos

- Acesse [Primeiros passos](/pt-BR/guide/getting-started) para escolher um produto e preparar sua conta.
