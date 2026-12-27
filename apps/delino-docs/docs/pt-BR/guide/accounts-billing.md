# Contas e faturamento

Você usa uma única conta Delino para todos os serviços hospedados da Delino e gerencia contas de faturamento, créditos e faturas no [Delino Accounts](https://accounts.delino.io). Atualmente, o OwnSand é o único serviço que cobra pelo uso.

## Conceitos

- Uma única conta Delino identifica você no [Delino Console](https://console.delino.io) e no [Delino Accounts](https://accounts.delino.io).
- Uma organização tem uma única lista de membros para todos os produtos. O OwnSand gerencia dispositivos e sandboxes. O SandRun gerencia perfis de executores e integrações.
- Uma **conta de faturamento** armazena créditos pré-pagos (1 dólar americano equivale a 1.000 créditos) e tem seus próprios membros. Ela paga pelo uso das organizações do OwnSand vinculadas a ela.
- **Crédito** é o dinheiro que você paga antecipadamente. O uso pelas organizações vinculadas reduz o saldo de créditos.

Uma conta de faturamento tem seus próprios membros e funções, independentes dos das organizações. Um membro da equipe só pode ver a conta de faturamento depois que você o convida para ela.

Uma conta de faturamento pode pagar pelo uso de mais de uma organização, mas cada organização pode ter no máximo uma conta de faturamento.

## O que é cobrado

| Produto                       | Cobrança da Delino                                                                                                                                |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                       | Tráfego de retransmissão, armazenamento de snapshots exportados e chamadas de API. Consulte [Preços e uso](/pt-BR/guide/accounts-billing/prices). |
| SandRun                       | Nenhuma nesta versão. O OwnSand cobra os preços habituais pelos sandboxes e pelas chamadas de API do SandRun.                                     |
| SandCrew e SandFlow           | O trabalho nos seus dispositivos conta para o uso do OwnSand. O trabalho dos agentes também pode gerar cobranças do fornecedor do seu modelo.     |
| Gateway Cloud                 | A Delino não cobra durante a [fase de prévia](/pt-BR/guide/gateway/cloud). Você paga diretamente aos provedores.                                  |
| Delino Gateway auto-hospedado | Nenhuma. Não requer uma conta de faturamento.                                                                                                     |

O [DeliDev](/pt-BR/guide/delidev) usa os serviços da organização selecionada. A [configuração do computador do Lino](/pt-BR/guide/lino/computer) também usa o OwnSand. Verifique a organização antes de começar a trabalhar. Você não precisa de uma conta de faturamento separada para cada aplicativo.

Uma conta de faturamento requer uma assinatura de US$ 10 por mês. Cada pagamento adiciona até 10.000 créditos, para que você possa usar o valor da assinatura para pagar pelo uso. Não há plano gratuito nem período de teste.

Os preços não incluem impostos. A Polar é a responsável legal pelas vendas. Ela processa os pagamentos, acrescenta os impostos e emite as faturas.

## Configurar o faturamento {#set-up-billing}

Você precisa de uma conta Delino. Para vincular uma organização, você deve ser o proprietário da organização do OwnSand e proprietário ou administrador da conta de faturamento.

1. Entre no [Delino Accounts](https://accounts.delino.io) e abra **Faturamento**.
2. Selecione **Criar conta de faturamento**, insira um nome e selecione **Criar**. A página da nova conta de faturamento é aberta, e você é o proprietário da conta.
3. Em **Visão geral**, selecione **Iniciar assinatura**. Conclua o pagamento na página de pagamento da Polar.
4. Aguarde até que o status da assinatura seja **Ativa**. A página é atualizada quando a Polar confirma o pagamento. Os créditos aparecem em **Saldo**, às vezes pouco depois da mudança de status.
5. No [console do OwnSand](https://console.delino.io/products/ownsand), abra a organização, depois **Configurações** e, em seguida, **Faturamento e uso**. Os links dos produtos abrem sua organização pessoal. Para trabalhar com uma equipe, primeiro selecione a organização dela no Delino Console e depois abra o produto nessa organização.
6. Selecione **Vincular uma conta de faturamento**, escolha a conta de faturamento e selecione **Vincular**.

Agora, **Faturamento e uso** mostra o status **Ativa**, o nome da conta de faturamento e o saldo. No Delino Accounts, a organização aparece em **Organizações**.

Se a organização exibir a mensagem **Esta organização está bloqueada**, a conta de faturamento não tem uma assinatura ativa ou está sem créditos. Consulte [Quando os créditos acabam](/pt-BR/guide/accounts-billing/non-payment).

## Alterar ou remover o vínculo

Uma organização já vinculada não pode ser vinculada a outra conta de faturamento. Para mudar a conta de faturamento:

1. No console do OwnSand, abra **Configurações** e depois **Faturamento e uso**.
2. Selecione **Desvincular conta de faturamento** e confirme. O OwnSand bloqueia a organização imediatamente.
3. Selecione **Vincular uma conta de faturamento** e escolha a nova conta de faturamento. Se ela tiver uma assinatura ativa e créditos, o OwnSand remove o bloqueio.

O uso anterior à mudança permanece na conta de faturamento anterior.

A transferência de propriedade da organização também remove o vínculo. O novo proprietário deve vincular uma conta de faturamento da qual seja proprietário ou administrador.

## Páginas desta seção

| Tarefa                                                                                    | Página                                                                               |
| ----------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| Entrar, alterar o idioma                                                                  | [Conta Delino](/pt-BR/guide/accounts-billing/account)                                |
| Convidar pessoas, alterar funções, transferir ou excluir uma conta de faturamento         | [Membros e funções](/pt-BR/guide/accounts-billing/members)                           |
| Iniciar ou cancelar a assinatura, adicionar créditos, abrir uma fatura                    | [Assinatura e créditos](/pt-BR/guide/accounts-billing/credit)                        |
| Estimar um custo, consultar o uso mensal                                                  | [Preços e uso](/pt-BR/guide/accounts-billing/prices)                                 |
| Entender o que deixa de funcionar quando os créditos acabam e como restabelecer o serviço | [Quando os créditos acabam](/pt-BR/guide/accounts-billing/non-payment)               |
| Identificar a causa de uma mensagem de erro                                               | [Solução de problemas de faturamento](/pt-BR/guide/accounts-billing/troubleshooting) |
