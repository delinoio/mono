# Contas e faturamento

Você usa uma única conta Delino para todos os serviços hospedados da Delino e gerencia contas de faturamento, créditos e faturas no [Delino Accounts](https://accounts.delino.io).

## Conceitos

- Uma única conta Delino identifica você no [Delino Console](https://console.delino.io) e no [Delino Accounts](https://accounts.delino.io).
- Uma organização tem uma única lista de membros para todos os produtos. O OwnSand gerencia dispositivos e sandboxes. O SandRun gerencia perfis de executores e integrações.
- Uma **conta de faturamento** armazena créditos pré-pagos (US$ 1 equivale a 1.000 créditos) e tem seus próprios membros. Ela paga pelo uso das organizações que você vincula a ela.
- **Crédito** é o dinheiro que você paga antecipadamente. O uso pelas organizações vinculadas reduz o saldo de créditos.

Uma conta de faturamento tem seus próprios membros e funções, independentes dos das organizações. Um membro da equipe só pode ver a conta de faturamento depois que você o convida para ela.

Uma conta de faturamento pode pagar pelo uso de várias organizações. Cada organização vincula o OwnSand, o SandRun, o SandFlow e o Gateway Cloud a uma só conta.

## O que é cobrado

| Produto                            | Cobrança da Delino                                                                                                                                                                                                                  |
| ---------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                            | Tráfego de retransmissão, armazenamento de snapshots exportados e chamadas de API. Consulte [Preços e uso](/pt-BR/guide/accounts-billing/prices).                                                                                   |
| SandRun                            | 5 créditos por tarefa de CI iniciada em um executor do SandRun. O uso do OwnSand é cobrado separadamente.                                                                                                                           |
| SandCrew e SandFlow                | 1 crédito por etapa bem-sucedida do SandFlow de comando, agente, mensagem de acompanhamento, provisionamento de sandbox, execução em sandbox ou snapshot. Também podem ser aplicadas cobranças do OwnSand e do provedor de modelos. |
| Gateway Cloud                      | 0,1 crédito por [solicitação de modelo](/pt-BR/guide/gateway/cloud) bem-sucedida. Você paga diretamente aos provedores.                                                                                                             |
| Histórico de execuções do SandFlow | 30 créditos por GiB por mês pelas execuções bem-sucedidas e canceladas arquivadas no R2.                                                                                                                                            |
| Delino Gateway auto-hospedado      | Nenhuma. Não requer uma conta de faturamento.                                                                                                                                                                                       |

O [DeliDev](/pt-BR/guide/delidev) usa os serviços da organização selecionada. A [configuração do computador do Lino](/pt-BR/guide/lino/computer) também usa o OwnSand. Verifique a organização antes de começar a trabalhar. Você não precisa de uma conta de faturamento separada para cada aplicativo.

Uma conta de faturamento requer uma assinatura de US$ 10 por mês. Cada pagamento adiciona até 10.000 créditos, para que você possa usar o valor da assinatura para pagar pelo uso. Não há plano gratuito nem período de teste.

Os preços não incluem impostos. A Paddle é a responsável legal pelas vendas. Ela processa os pagamentos, acrescenta os impostos e emite as faturas.

## Configurar o faturamento {#set-up-billing}

Você precisa de uma conta Delino. Para vincular uma organização, você deve ser o proprietário da organização e proprietário ou administrador da conta de faturamento.

1. Entre no [Delino Accounts](https://accounts.delino.io) e abra **Faturamento**.
2. Selecione **Criar conta de faturamento**, insira um nome e selecione **Criar**. A página da nova conta de faturamento é aberta, e você é o proprietário da conta.
3. Em **Visão geral**, selecione **Iniciar assinatura**. Conclua o pagamento na página de pagamento da Paddle.
4. Aguarde até que o status da assinatura seja **Ativa**. A página é atualizada quando a Paddle confirma o pagamento. Os créditos aparecem em **Saldo**, às vezes pouco depois da mudança de status.
5. Para o OwnSand, o SandRun, o SandFlow e o Gateway Cloud, abra **Organizações** na conta de faturamento. Digite o slug da organização e selecione **Vincular serviços**. Isso vincula os quatro serviços de uma só vez. Para iniciar novas atividades pagas, é preciso ter uma assinatura ativa e créditos.

Se apenas alguns serviços estiverem vinculados, repita a etapa 5 para adicionar os demais. Se outra conta pagar por um serviço, peça primeiro ao proprietário ou administrador dessa conta que o desvincule.

No [console do OwnSand](https://console.delino.io/products/ownsand), abra a organização, depois **Configurações** e, em seguida, **Faturamento e uso**. Os links dos produtos abrem sua organização pessoal. Para trabalhar com uma equipe, primeiro selecione a organização da equipe no Delino Console e depois abra o produto por lá.

Agora, **Faturamento e uso** mostra o status **Ativa**, o nome da conta de faturamento e o saldo. No Delino Accounts, a organização aparece em **Organizações**.

Se a organização exibir a mensagem **Esta organização está bloqueada**, a conta de faturamento não tem uma assinatura ativa ou está sem créditos. Consulte [Quando o crédito acaba](/pt-BR/guide/accounts-billing/non-payment).

## Alterar ou remover o vínculo {#change-link}

Para o OwnSand, o SandRun, o SandFlow e o Gateway Cloud, abra **Organizações** no Delino Accounts. Digite o slug da organização e selecione **Desvincular serviços** antes de transferir ou excluir uma equipe. Para alterar a conta pagadora, vincule os serviços a partir da nova conta de faturamento.

O proprietário ou um administrador da conta de faturamento pode desvincular a organização. Isso remove todos os vínculos dela com essa conta.

O OwnSand bloqueia a organização imediatamente. Se uma conta de faturamento for desvinculada novamente antes de se completarem 30 dias desde a última desvinculação, a organização será suspensa imediatamente. Nos demais casos, uma organização com o faturamento em dia tem 72 horas antes da suspensão.

O uso anterior à mudança permanece na conta de faturamento anterior.

O novo proprietário deve vincular uma conta de faturamento própria ou uma da qual seja administrador.

## Páginas desta seção

| Tarefa                                                                                    | Página                                                                               |
| ----------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| Entrar, alterar o idioma                                                                  | [Conta Delino](/pt-BR/guide/accounts-billing/account)                                |
| Convidar pessoas, alterar funções, transferir ou excluir uma conta de faturamento         | [Membros e funções](/pt-BR/guide/accounts-billing/members)                           |
| Iniciar ou cancelar a assinatura, adicionar créditos, abrir uma fatura                    | [Assinatura e créditos](/pt-BR/guide/accounts-billing/credit)                        |
| Estimar um custo, consultar o uso mensal                                                  | [Preços e uso](/pt-BR/guide/accounts-billing/prices)                                 |
| Entender o que deixa de funcionar quando os créditos acabam e como restabelecer o serviço | [Quando o crédito acaba](/pt-BR/guide/accounts-billing/non-payment)                  |
| Identificar a causa de uma mensagem de erro                                               | [Solução de problemas de faturamento](/pt-BR/guide/accounts-billing/troubleshooting) |
