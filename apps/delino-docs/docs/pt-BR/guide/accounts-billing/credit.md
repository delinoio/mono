# Assinatura e crédito

Uma conta de faturamento paga pelo uso com crédito pré-pago. A assinatura mensal adiciona crédito, e você pode adicionar mais com recargas. Você gerencia as duas coisas no [Delino Accounts](https://accounts.delino.io) como proprietário ou administrador da conta de faturamento.

| Compra             | Valor                                                 | Crédito                           |
| ------------------ | ----------------------------------------------------- | --------------------------------- |
| Assinatura         | US$ 10 por mês                                        | Até 10.000 créditos por pagamento |
| Recarga            | De US$ 25 a US$ 10.000, em centavos inteiros          | 25.000 – 10.000.000 créditos      |
| Recarga automática | De US$ 25 a US$ 10.000, em centavos inteiros, por vez | 25.000 – 10.000.000 créditos      |

Os impostos são cobrados à parte e não geram créditos. 1 USD antes dos impostos equivale a 1.000 créditos. O saldo e os custos são exibidos em créditos exatos com até três casas decimais.

## Iniciar a assinatura {#start}

1. Abra a conta de faturamento e, em seguida, **Visão geral**.
2. Selecione **Iniciar assinatura**.
3. Conclua o pagamento no checkout da Paddle. A Paddle salva a forma de pagamento para os próximos pagamentos e recargas.

O status fica como **Aguardando pagamento** até a Paddle confirmar o pagamento e, em seguida, muda para **Ativa**. O crédito pode aparecer um pouco depois da mudança de status. Se você fechou o checkout antes de pagar, selecione **Continuar para o pagamento**.

O crédito de um pagamento da assinatura corresponde ao valor que você pagou, antes dos impostos e após os descontos, até o limite de 10.000 créditos. Um pagamento com desconto de 100% não adiciona crédito.

| Status                   | Significado                                                           | Organizações vinculadas                       |
| ------------------------ | --------------------------------------------------------------------- | --------------------------------------------- |
| **Sem assinatura**       | Você não iniciou uma assinatura.                                      | Bloqueadas                                    |
| **Aguardando pagamento** | O primeiro pagamento ainda não foi confirmado.                        | Bloqueadas                                    |
| **Ativa**                | A assinatura está paga.                                               | Funcionam se o saldo for maior que 0 créditos |
| **Assinatura inativa**   | A assinatura está pausada ou o pagamento da renovação está em atraso. | Bloqueadas                                    |
| **Cancelada**            | A assinatura terminou. Você pode iniciar uma nova.                    | Bloqueadas                                    |

## Cancelar ou retomar a assinatura {#cancel}

Para cancelar, selecione **Cancelar assinatura** em **Visão geral** e confirme. A assinatura permanece ativa até o fim do período pago, e a página mostra a data de término. Antes dessa data, você pode selecionar **Retomar assinatura** para mantê-la.

Após a data de término, as organizações vinculadas são bloqueadas, mesmo que a conta de faturamento ainda tenha crédito. O crédito permanece na conta de faturamento até expirar. Você pode usá-lo novamente quando iniciar uma nova assinatura.

## Adicionar crédito com uma recarga {#top-up}

As recargas exigem uma assinatura ativa e são cobradas na forma de pagamento da assinatura.

1. Em **Visão geral**, selecione **Recarregar**.
2. Insira um valor de 25.000 a 10.000.000 créditos, em múltiplos de 10 créditos. Confira o pagamento antes dos impostos.
3. Selecione **Recarregar** para pagar.

A página confirma que a Paddle aceitou a recarga. O crédito aparece em **Saldo** quando a Paddle confirma o pagamento.

Novas contas de faturamento têm limites de recarga menores até 14 dias após a primeira concessão de crédito paga registrada. Esses limites também voltam a ser aplicados sempre que uma concessão registrada tiver uma disputa em aberto ou um chargeback não revertido: cada recarga manual ou automática tem limite de 100.000 créditos (US$ 100), e o total combinado de recargas manuais e automáticas tem limite de 200.000 créditos (US$ 200) por mês civil (UTC).

Se o resultado do pagamento for desconhecido, abra **Recarregar** novamente e selecione **Tentar recarga novamente**. A nova tentativa verifica a mesma recarga e não gera outra cobrança. Você pode tentar novamente por 24 horas enquanto permanecer na página. Se o prazo de 24 horas terminar ou se uma tentativa informar que a recarga não pode mais ser tentada novamente, nenhuma nova cobrança foi iniciada; verifique **Faturas** antes de selecionar **Fazer outra recarga**, pois uma nova recarga cria uma nova cobrança.

## Configurar a recarga automática {#automatic-top-up}

A recarga automática compra crédito quando o uso deixa o saldo baixo. Por padrão, ela fica desativada.

1. Abra as **Configurações** da conta de faturamento.
2. Ative **Recarga automática** e insira estes valores: Insira um múltiplo de 10 créditos.

   | Configuração                    | Limite                        | Efeito                                                                                     |
   | ------------------------------- | ----------------------------- | ------------------------------------------------------------------------------------------ |
   | **Saldo mínimo (créditos)**     | Pelo menos 10.000 créditos    | Uma recarga é iniciada quando uma cobrança de uso deixa o saldo abaixo desse valor.        |
   | **Valor da recarga (créditos)** | 25.000 – 10.000.000 créditos  | O valor do crédito comprado em cada recarga. Os impostos são acrescentados.                |
   | **Limite mensal (créditos)**    | Pelo menos o valor da recarga | O valor máximo de todas as recargas automáticas em um mês civil (UTC), antes dos impostos. |

3. Selecione **Salvar**.

**Exemplo:** O saldo mínimo é de 20.000 créditos, o valor da recarga é de 50.000 créditos e o limite mensal é de 150.000 créditos. Quando uma cobrança de uso reduz o saldo de 20.100 créditos para 19.900 créditos, a Delino compra 50.000 créditos, e o saldo passa a ser de 69.900 créditos. Isso pode ocorrer três vezes por mês. Uma quarta recarga ultrapassaria o limite mensal, por isso ela não é iniciada, e o saldo pode cair para 0 créditos ou menos.

- A assinatura e as recargas manuais não contam para a configuração **Limite mensal**. **Uso do limite mensal** mostra o valor das recargas automáticas do mês atual. No entanto, enquanto os limites para novas contas estiverem em vigor, as recargas manuais e automáticas compartilham o limite mensal de 200.000 créditos, e ativar a recarga automática com um **Valor da recarga** acima de 100.000 créditos ou um **Limite mensal** acima de 200.000 créditos falha.
- Só uma recarga automática é processada por vez.
- Após 2 falhas consecutivas nas recargas, a Delino desativa a recarga automática e envia um e-mail. Corrija a forma de pagamento e, em seguida, ative a recarga automática novamente. Recargas automáticas bloqueadas pelos limites para novas contas ou por uma disputa em aberto não contam para o limite de 2 falhas e não geram e-mail.

## Validade e ordem de uso do crédito {#expiry}

O crédito expira 12 meses após o pagamento. A seção **Crédito** em **Visão geral** lista cada compra com a data em que o crédito foi adicionado, a data de expiração e o valor restante.

- O uso consome primeiro o crédito que expira mais cedo.
- Quando o crédito expira, a parte não utilizada é deduzida do saldo. O extrato mostra essa dedução como **Crédito expirado**.
- Os proprietários e administradores recebem um e-mail nos 7 dias anteriores à expiração do crédito.

**Exemplo:** Você recebe 10.000 créditos em 10 de janeiro e compra 25.000 créditos em 20 de janeiro. O uso até março totaliza 18.000 créditos. Primeiro, são consumidos os 10.000 créditos de 10 de janeiro e, em seguida, 8.000 créditos de 20 de janeiro. Os 17.000 créditos restantes expiram em 20 de janeiro do ano seguinte.

O saldo também pode ficar negativo, pois o OwnSand informa o uso alguns minutos depois que ele ocorre. Um saldo negativo é uma dívida. Um novo crédito quita primeiro a dívida. Por exemplo, com um saldo de -4.000 créditos e uma recarga de 25.000 créditos, o novo saldo é de 21.000 créditos.

## Forma de pagamento {#payment-method}

Para alterar sua forma de pagamento, abra o portal do cliente da Paddle pelo e-mail da assinatura. Use o endereço de e-mail que você informou no pagamento.

## Faturas e recibos {#invoices}

Os proprietários e administradores podem abrir **Faturas** para ver os pagamentos, do mais recente ao mais antigo. Cada linha mostra o tipo, o valor sem impostos, a data e o ID da transação. Selecione **Abrir fatura** para obter o arquivo PDF da Paddle. O link funciona por pouco tempo, portanto, abra-o sempre a partir desta página.

Se o navegador bloquear a nova janela, o PDF será aberto na guia atual.

## Reembolsos e chargebacks {#refunds}

O crédito não é reembolsável. Isso inclui o crédito restante quando você cancela a assinatura ou exclui a conta de faturamento.

Se um pagamento for reembolsado ou sofrer chargeback (contestação), o crédito dessa compra será deduzido do saldo e aparecerá como **Reembolso** no extrato. O saldo pode ficar negativo e, nesse caso, as organizações vinculadas são bloqueadas. Se um chargeback for decidido a favor da Delino, o crédito será devolvido como **Reversão de chargeback**. Enquanto houver um chargeback em aberto, não é possível fazer recargas.

## E-mails de faturamento {#emails}

Os proprietários e administradores recebem estes e-mails. Eles são enviados em inglês.

| Assunto                                                     | Motivo                                                                                                        |
| ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| `A Delino payment failed`                                   | Houve uma falha na renovação da assinatura, em uma recarga ou em uma recarga automática.                      |
| `Delino turned off automatic top-up`                        | Duas recargas automáticas consecutivas falharam.                                                              |
| `Your Delino credit balance fell below its alert threshold` | O saldo caiu abaixo do limite de alerta de saldo baixo enquanto a recarga automática estava desativada.       |
| `Your Delino credit expires soon`                           | O crédito expira nos próximos 7 dias.                                                                         |
| `A linked organization was blocked for non-payment`         | Uma organização foi bloqueada. O e-mail informa quando ocorrerá a suspensão.                                  |
| `A linked organization was suspended for non-payment`       | Uma organização ficou bloqueada por 3 dias ou o vínculo de faturamento foi removido novamente em até 30 dias. |

Para alterar o valor do alerta de saldo baixo, abra **Configurações** e preencha **Limite do alerta (créditos)**. Insira um múltiplo de 10 créditos. O valor padrão é de 10.000 créditos, e o mínimo é de 0 créditos. Enquanto a recarga automática estiver desativada, você recebe um e-mail cada vez que o saldo cai abaixo do limite.

Cada proprietário e administrador pode deixar de receber esses e-mails: desative **Avisos de cobrança e da conta** na página **Preferências** do Delino Accounts. Os e-mails de convite são sempre enviados.

## Próximos passos

- [Preços e uso](/pt-BR/guide/accounts-billing/prices) ajuda você a estimar de quanto crédito precisa.
- [Quando o crédito acaba](/pt-BR/guide/accounts-billing/non-payment) descreve o que deixa de funcionar e como restabelecer o acesso.
