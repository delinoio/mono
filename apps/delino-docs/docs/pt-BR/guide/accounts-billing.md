# Contas e faturamento

Você usa uma única conta Delino para todos os serviços hospedados da Delino e gerencia contas de faturamento, créditos e faturas no [Delino Accounts](https://accounts.delino.io). Atualmente, o OwnSand é o único serviço que cobra pelo uso.

## Conceitos

- Uma **conta Delino** identifica uma pessoa. Você a usa para entrar no Delino Accounts, no console do OwnSand e no console do SandRun.
- Uma **organização** pertence a um serviço. Uma organização do OwnSand contém dispositivos e sandboxes. Uma organização do SandRun contém perfis de executor e integrações.
- Uma **conta de faturamento** mantém créditos pré-pagos e tem seus próprios membros. Ela paga pelo uso das organizações do OwnSand vinculadas a ela. 1 USD antes dos impostos equivale a 1.000 créditos.
- **Crédito** é o valor que você paga antecipadamente. O uso das organizações vinculadas reduz esse valor.

As organizações do OwnSand, as organizações do SandRun e as contas de faturamento têm, cada uma, seus próprios membros e funções. Um membro de uma organização do OwnSand não pode ver a conta de faturamento da organização, a menos que você também o convide para a conta de faturamento.

Uma conta de faturamento pode pagar pelo uso de mais de uma organização, mas cada organização pode ter no máximo uma conta de faturamento.

## O que é cobrado

| Produto                        | Cobrança da Delino                                                                                                                                |
| ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                        | Tráfego de retransmissão, armazenamento de snapshots exportados e chamadas de API. Consulte [Preços e uso](/pt-BR/guide/accounts-billing/prices). |
| SandRun                        | Nenhuma nesta versão. O OwnSand cobra os preços habituais pelos sandboxes e pelas chamadas de API do SandRun.                                     |
| Delino Gateway, auto-hospedado | Nenhuma. Não precisa de uma conta de faturamento.                                                                                                 |

Uma conta de faturamento exige uma assinatura de US$ 10 por mês. Cada pagamento adiciona até 10.000 créditos, de modo que você pode gastar o valor da assinatura com o uso dos serviços. Não há plano gratuito nem período de avaliação.

Os preços não incluem impostos. A Polar é a vendedora registrada (Merchant of Record): processa os pagamentos, acrescenta os impostos e emite as faturas.

## Configurar o faturamento {#set-up-billing}

Você precisa de uma conta Delino. Para vincular uma organização, você deve ser o proprietário da organização do OwnSand e proprietário ou administrador da conta de faturamento.

1. Entre no [Delino Accounts](https://accounts.delino.io) e abra **Cobrança**.
2. Selecione **Criar conta de faturamento**, insira um nome e selecione **Criar**. A página da nova conta de faturamento é aberta, e você é o proprietário dela.
3. Em **Visão geral**, selecione **Iniciar assinatura**. Conclua o pagamento na página de pagamento da Polar.
4. Aguarde até que o status da assinatura seja **Ativa**. A página é atualizada quando a Polar confirma o pagamento. Os créditos aparecem em **Saldo**, às vezes pouco depois da atualização do status.
5. No [console do OwnSand](https://ownsand.delino.io), abra a organização, depois **Configurações** e, em seguida, **Faturamento e uso**.
6. Selecione **Vincular uma conta de faturamento**, escolha a conta de faturamento e selecione **Vincular**.

A página **Faturamento e uso** agora mostra o status **Ativa**, o nome da conta de faturamento e o saldo. No Delino Accounts, a organização aparece em **Organizações**.

Se a organização exibir a mensagem **Esta organização está bloqueada**, a conta de faturamento não tem uma assinatura ativa ou não tem créditos. Consulte [Quando o crédito acaba](/pt-BR/guide/accounts-billing/non-payment).

## Alterar ou remover o vínculo

Uma organização que já tem um vínculo não pode ser vinculada a outra conta de faturamento. Para mudar a conta de faturamento:

1. No console do OwnSand, abra **Configurações** e, em seguida, **Faturamento e uso**.
2. Selecione **Desvincular conta de faturamento** e confirme. O OwnSand bloqueia a organização imediatamente.
3. Selecione **Vincular uma conta de faturamento** e escolha a nova conta de faturamento. Se ela tiver uma assinatura ativa e créditos, o OwnSand desbloqueará a organização.

O uso anterior à alteração permanece na conta de faturamento anterior.

Transferir a propriedade da organização também remove o vínculo. O novo proprietário deve vincular uma conta de faturamento da qual seja proprietário ou administrador.

## Páginas desta seção

| Tarefa                                                                              | Página                                                                               |
| ----------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| Entrar, alterar o idioma                                                            | [Conta Delino](/pt-BR/guide/accounts-billing/account)                                |
| Convidar pessoas, alterar funções, transferir ou excluir uma conta de faturamento   | [Membros e funções](/pt-BR/guide/accounts-billing/members)                           |
| Iniciar ou cancelar a assinatura, adicionar créditos, abrir uma fatura              | [Assinatura e crédito](/pt-BR/guide/accounts-billing/credit)                         |
| Estimar um custo, consultar o uso mensal                                            | [Preços e uso](/pt-BR/guide/accounts-billing/prices)                                 |
| Saber o que deixa de funcionar quando o crédito acaba e como restabelecer o serviço | [Quando o crédito acaba](/pt-BR/guide/accounts-billing/non-payment)                  |
| Identificar a causa de uma mensagem de erro                                         | [Solução de problemas de faturamento](/pt-BR/guide/accounts-billing/troubleshooting) |
