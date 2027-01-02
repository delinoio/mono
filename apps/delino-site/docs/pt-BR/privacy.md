---
title: Privacidade e hardware
description: Onde ficam seus dados no Lino e nas ferramentas de desenvolvimento da Delino e como a Delino separa as permissões do controle de hardware.
sidebar: false
outline: false
---

# Limites de privacidade e controle de hardware

Quando você executa um sandbox no seu computador, o disco do sandbox permanece no próprio computador. Isso não significa que todos os registros fiquem nele. Os serviços da Delino armazenam as informações necessárias para coordenar seu trabalho, e os provedores de modelos processam as solicitações que você envia a eles.

## Onde ficam seus dados

| Dados                                                                  | Onde ficam                                                                                                                                                                                                                                                                                                                                                                                |
| ---------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Notas, links e arquivos salvos e documentos gerados no Lino            | Os originais e os documentos gerados são mantidos no armazenamento hospedado da Delino, na conta com a qual você entrou, com acesso restrito a essa conta. Ao excluir uma memória, o conteúdo, as notas, as inferências e os links dela são removidos de uma só vez.                                                                                                                      |
| Conversas, tarefas e estado do assistente do Lino                      | O estado do assistente é mantido no armazenamento hospedado da Delino. O provedor de modelos que você selecionar processa as interações do Lino com o modelo. Dependendo da interação, isso inclui suas mensagens, resumos recentes de conversas e tarefas, além de metadados, trechos de texto e texto extraído (como a transcrição de uma captura de tela) do material que você salvou. |
| Execução de tarefas em segundo plano no Lino                           | As tarefas são executadas em um sandbox temporário somente leitura no seu dispositivo OwnSand. Os sandboxes não têm acesso à sua área de trabalho nem a outros arquivos locais.                                                                                                                                                                                                           |
| Discos de sandboxes e snapshots locais do OwnSand                      | Permanecem no dispositivo que executa o sandbox. Um snapshot só sai do seu dispositivo se você o exportar explicitamente.                                                                                                                                                                                                                                                                 |
| Saída de comandos e transferências de arquivos de sandboxes do OwnSand | Os dados são enviados diretamente entre seu computador e seu dispositivo quando a rede permite. Caso contrário, um serviço de retransmissão da Delino os encaminha sem armazená-los.                                                                                                                                                                                                      |
| Tarefas e sessões de desenvolvimento do SandRun                        | O SandRun gerencia a fila e o status das sessões. O trabalho é executado em máquinas virtuais nos seus dispositivos OwnSand.                                                                                                                                                                                                                                                              |
| Conversas com agentes do SandCrew                                      | O SandCrew armazena a transcrição da sessão. O agente é executado em um sandbox e envia solicitações ao provedor de modelos selecionado.                                                                                                                                                                                                                                                  |
| Fluxos de trabalho do SandFlow                                         | O SandFlow armazena as definições dos fluxos de trabalho, os gatilhos, as revisões de memória e o histórico de execuções, incluindo as aprovações e os resultados das etapas.                                                                                                                                                                                                             |
| Banco de dados, chaves e logs do Delino Gateway com hospedagem própria | Permanecem integralmente na sua própria instalação do Delino Gateway.                                                                                                                                                                                                                                                                                                                     |
| Gateway Cloud                                                          | O serviço hospedado armazena as configurações do espaço de trabalho, as credenciais criptografadas dos provedores, os metadados das solicitações, os registros de uso e os logs de auditoria.                                                                                                                                                                                             |
| Prompts e sessões de agentes do BYOA                                   | Ficam no computador do usuário e com o provedor de modelos do próprio agente. A Delino não recebe nada.                                                                                                                                                                                                                                                                                   |
| Contas de faturamento, crédito e faturas                               | São gerenciados no [Delino Accounts](https://accounts.delino.io). A Paddle processa os pagamentos e mantém os dados de pagamento.                                                                                                                                                                                                                                                         |

## Acesso entre produtos

O [Delino Accounts](https://accounts.delino.io) gerencia a participação em organizações e as funções em cada produto. Entrar no Delino Console ou no DeliDev não dá acesso a todos os produtos. A Delino CLI usa uma chave de API distinta para cada serviço. Cada serviço verifica suas permissões antes de retornar dados.

## Limites explícitos no Lino

- **Salvar nunca inicia tarefas ocultas:** Ao salvar uma nota, um arquivo ou um link, o Lino armazena o original sem acessar a URL nem iniciar uma tarefa de IA.
- **Somente leitura por design:** O Lino executa as interações com o modelo em um sandbox somente leitura. Ele não pode controlar sua área de trabalho, modificar seus aplicativos locais, fazer compras nem enviar mensagens externas em seu nome.
- **A origem das informações permanece visível:** Os arquivos originais, suas notas pessoais e as interpretações do Lino são armazenados separadamente, e os resumos incluem links para as evidências em que se basearam.
- **Nenhum dado local é removido sem aviso:** Por padrão, desinstalar o Lino Desktop mantém intacto o serviço do OwnSand já instalado, e a remoção do OwnSand sempre mostra primeiro quais dados locais serão afetados.

## Segurança e transparência

- O [Delino Docs](https://docs.delino.io) disponibiliza guias públicos sobre o Lino e as ferramentas da Delino para desenvolvedores.
- O código-fonte e as somas de verificação das versões (`SHA256SUMS`) são publicados no [GitHub](https://github.com/delinoio/mono).
- Para relatar um problema ou tirar uma dúvida, envie um e-mail para [support@delino.io](mailto:support@delino.io).

Saiba mais [sobre a Delino](/pt-BR/about), explore o [Lino](/pt-BR/lino) ou conheça as [ferramentas de desenvolvimento](/pt-BR/developers).
