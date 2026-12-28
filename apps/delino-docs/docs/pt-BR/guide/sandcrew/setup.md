# Configurar o SandCrew

Use a mesma organização para o dispositivo, o perfil de executor e a sessão. O SandCrew solicita uma sessão de desenvolvimento ao SandRun. O SandRun usa a capacidade do OwnSand sem que um membro precise copiar uma chave de API do OwnSand.

## Preparar a organização

1. No [Console do Delino](/pt-BR/guide/getting-started/console), selecione sua organização pessoal ou crie uma equipe. O proprietário concede acesso ao **SandCrew** a cada usuário. Conceda acesso de administrador do produto às pessoas que gerenciam as configurações do SandCrew. Quem usa uma sessão não precisa de permissão para consultar os dispositivos da equipe.
2. Peça a um administrador do OwnSand que [vincule o faturamento e adicione um dispositivo](/pt-BR/guide/ownsand/quickstart). Verifique se o dispositivo está online e tem capacidade para o sistema convidado de que você precisa.
3. No SandRun, [crie um perfil de executor](/pt-BR/guide/sandrun/profiles) para **Sessão de desenvolvimento** com um sistema convidado Linux ou macOS e sem limite máximo de duração. Os sistemas convidados Windows não são compatíveis com a configuração de rede exigida, que permite apenas conexões de saída. Um perfil do GitHub Actions não pode executar uma sessão.
4. Como proprietário ou administrador do SandCrew, abra **Configurações da organização** no SandCrew. Em **Perfis de executor permitidos**, selecione o perfil e salve. Por padrão, nenhum perfil é permitido.

## Conectar um agente

Em **Configurações**, adicione [sua credencial do fornecedor](/pt-BR/guide/sandcrew/secrets) ou peça a um administrador do SandCrew que configure uma credencial compartilhada em **Configurações da organização**. Abra **Nova sessão** e selecione esse fornecedor. Verifique se o perfil está disponível e se o formulário não solicita mais uma credencial.

O Delino não cobra uma taxa separada pelo uso do SandCrew. A organização paga pelo [uso do OwnSand](/pt-BR/guide/accounts-billing/prices). Consulte os termos da conta do fornecedor que você usa para saber os custos dos modelos.

## Definir limites de inatividade e retenção

Em **Configurações da organização**, defina o tempo de espera até a pausa como um número inteiro de minutos entre 1 e 1.440 (padrão: 10). Defina a retenção de sessões pausadas como um número inteiro de dias entre 1 e 365 (padrão: 30) ou selecione **Sem limite**. A contagem do tempo de espera começa quando o agente aguarda uma entrada do usuário, não enquanto ele trabalha.

Reduzir o período de retenção pode encerrar uma pausa em andamento mais cedo. Estender esse período não necessariamente altera a data e a hora de exclusão já exibidas. Consulte a lista de sessões e [salve seu trabalho antes desse prazo](/pt-BR/guide/sandcrew/sessions).
