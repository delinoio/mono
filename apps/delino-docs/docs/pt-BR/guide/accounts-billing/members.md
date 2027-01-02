# Membros e funções

Uma conta de faturamento tem um proprietário e pode ter outros membros. Os membros dela são independentes dos membros das organizações pelas quais ela paga.

## Criar uma conta de faturamento

1. No [Delino Accounts](https://accounts.delino.io), abra **Cobrança** e selecione **Criar conta de faturamento**.
2. Insira um nome de 1 a 100 caracteres. Ele não precisa ser exclusivo.
3. Selecione **Criar**.

Você se torna o proprietário. Uma nova conta de faturamento não tem crédito e não pode pagar pelo uso até que você [inicie a assinatura](/pt-BR/guide/accounts-billing/credit#start). Você pode criar mais de uma conta de faturamento, mas cada uma precisa de uma assinatura própria.

Proprietários e administradores podem alterar o nome em **Configurações**.

## Funções {#roles}

| Ação                                                                                             | Proprietário | Administrador | Visualizador |
| ------------------------------------------------------------------------------------------------ | ------------ | ------------- | ------------ |
| Consultar o saldo, o crédito, o extrato, o uso, a assinatura, as configurações e as organizações | Sim          | Sim           | Sim          |
| Ver os membros                                                                                   | Sim          | Sim           | Sim          |
| Abrir as faturas                                                                                 | Sim          | Sim           | Não          |
| Iniciar, cancelar e retomar a assinatura                                                         | Sim          | Sim           | Não          |
| Adicionar crédito e alterar a recarga automática e o alerta de saldo baixo                       | Sim          | Sim           | Não          |
| Vincular uma organização da qual seja proprietário                                               | Sim          | Sim           | Não          |
| Alterar o nome                                                                                   | Sim          | Sim           | Não          |
| Convidar pessoas, alterar funções e remover administradores e visualizadores                     | Sim          | Sim           | Não          |
| Sair da conta de faturamento                                                                     | Não          | Sim           | Sim          |
| Transferir a propriedade                                                                         | Sim          | Não           | Não          |
| Excluir a conta de faturamento                                                                   | Sim          | Não           | Não          |

Proprietários e administradores também recebem os [e-mails de faturamento](/pt-BR/guide/accounts-billing/credit#emails).

## Convidar uma pessoa {#invite}

1. Abra a conta de faturamento e, em seguida, **Membros**.
2. Selecione **Convidar por e-mail**.
3. Insira o endereço de e-mail. Ele deve ser o endereço de e-mail principal da conta Delino que a pessoa usará.
4. Selecione a função, **Visualizador** ou **Administrador**, e depois **Enviar convite**.

A pessoa recebe um e-mail com um link. O convite aparece em **Convites pendentes** até que a pessoa o aceite.

- O link funciona uma única vez e expira após 7 dias.
- Cada endereço de e-mail pode ter apenas um convite pendente por conta de faturamento.
- Você pode criar no máximo 30 convites em 24 horas. Cada endereço de e-mail pode receber no máximo 5 convites em 24 horas. Esses limites incluem os convites para todas as contas de faturamento, inclusive os que você revogou.

Para cancelar um convite, selecione **Revogar** ao lado dele. Para enviar um novo link à mesma pessoa, revogue primeiro o convite pendente.

## Aceitar um convite {#accept}

1. Abra o link no e-mail de convite.
2. Selecione **Entrar para aceitar** e entre com o endereço de e-mail que recebeu o convite.
3. Selecione **Aceitar convite**.

A conta de faturamento será aberta. Se você entrou com uma conta que tem outro endereço de e-mail, saia, abra o link novamente e use a conta correta.

## Alterar uma função ou remover um membro

Em **Membros**, proprietários e administradores podem selecionar **Administrador** ou **Visualizador** para qualquer outro membro. A alteração entra em vigor imediatamente. Para remover uma pessoa, selecione **Remover** e depois **Remover membro**.

Remover um membro (inclusive quando ele sai da conta) ou alterar a função de um administrador para **Visualizador** também revoga os convites pendentes e não expirados desse membro na conta de faturamento. Promovê-lo novamente mais tarde não restaura os convites revogados.

Alterações nos membros não afetam as organizações vinculadas. Elas permanecem vinculadas mesmo que a pessoa que as vinculou saia da conta.

Ninguém pode alterar a função do proprietário nem removê-lo.

## Sair de uma conta de faturamento {#leave}

Administradores e visualizadores podem selecionar **Sair da conta de faturamento** em **Membros**. Você perde o acesso imediatamente, mas um proprietário ou administrador pode convidar você novamente. O proprietário precisa transferir a propriedade antes de sair.

## Transferir a propriedade {#transfer}

1. Se o novo proprietário ainda não for membro, convide-o.
2. Em **Membros**, selecione **Tornar proprietário** ao lado da pessoa e depois **Transferir propriedade**.

A pessoa se torna a proprietária imediatamente, e você passa a ser administrador. Somente o novo proprietário pode transferir a propriedade de volta para você.

## Excluir uma conta de faturamento {#delete}

**Aviso:** A exclusão não pode ser desfeita. A assinatura termina imediatamente, e a Delino não reembolsa o crédito restante.

Somente o proprietário pode excluir uma conta de faturamento. Todas as condições a seguir devem ser atendidas:

- A dívida da conta é inferior a US$ 0,01 (10 créditos).
- Nenhuma organização está vinculada. Em **Organizações**, insira o slug de cada organização e selecione **Desvincular serviços**. O OwnSand bloqueia organizações que não têm uma conta de faturamento.
- Nenhuma recarga está aguardando a confirmação do pagamento.

Para excluir a conta de faturamento, abra **Configurações**, selecione **Excluir conta de faturamento** e confirme. Todos os membros perdem o acesso, e os convites pendentes deixam de funcionar. Baixe as faturas de que precisa antes de excluir a conta de faturamento, pois as páginas da conta não estarão mais disponíveis após a exclusão.

## Próximas etapas

- [Iniciar a assinatura](/pt-BR/guide/accounts-billing/credit#start).
- [Vincular uma organização](/pt-BR/guide/accounts-billing#set-up-billing).
