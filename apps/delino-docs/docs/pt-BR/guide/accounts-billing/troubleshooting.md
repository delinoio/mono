# Solução de problemas de cobrança

Esta página lista as mensagens do Delino Accounts e as mensagens de cobrança do OwnSand, com as respectivas causas e soluções.

## Login

| Mensagem                                                            | Causa                                                         | Solução                                                                                        |
| ------------------------------------------------------------------- | ------------------------------------------------------------- | ---------------------------------------------------------------------------------------------- |
| `Sign-in is unavailable because your browser blocks local storage.` | O navegador bloqueia o armazenamento necessário para o login. | Permita o armazenamento de dados do site ou use outro perfil do navegador.                     |
| `Sign-in did not start. Check your connection and try again.`       | O serviço de login não respondeu.                             | Verifique a rede e os bloqueadores de conteúdo e tente novamente.                              |
| `The sign-in could not be completed. Sign in again.`                | O processo de login foi interrompido ou expirou.              | Selecione **Entrar com Delino** novamente. Depois de entrar, abra o link do convite novamente. |
| `Your session ended. Sign in again.`                                | A sessão não é mais válida.                                   | Entre novamente.                                                                               |

## Convites

| Mensagem                                                                                  | Causa                                                                            | Solução                                                                                                                                        |
| ----------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `the invitation was sent to another email address`                                        | O endereço de e-mail principal da sua conta não é o que recebeu o convite.       | Entre com a conta correta ou peça um convite para o seu endereço.                                                                              |
| `the invitation is no longer valid`                                                       | O convite expirou, foi revogado ou já foi usado.                                 | Peça um novo convite a um proprietário ou administrador.                                                                                       |
| `the caller is already a member of the billing account`                                   | Você já aceitou um convite.                                                      | Abra **Cobrança** para ver a conta de cobrança.                                                                                                |
| `This page needs the link from an invitation email.`                                      | O endereço não contém o convite.                                                 | Abra o link completo do e-mail.                                                                                                                |
| `a pending invitation for this email address exists`                                      | Você já enviou um convite para esse endereço.                                    | Aguarde ou selecione **Revogar** e convide a pessoa novamente.                                                                                 |
| `too many invitations; try again later`                                                   | Você enviou mais de 30 convites ou mais de 5 para um único endereço em 24 horas. | Aguarde até que tenham se passado 24 horas desde o envio dos convites anteriores.                                                              |
| `Delino Accounts is not available right now. Try again in a moment.` ao enviar um convite | O servidor não conseguiu confirmar o envio do e-mail.                            | Verifique **Convites pendentes**. Se o convite estiver lá, peça à pessoa que verifique o e-mail ou revogue o convite. Depois, tente novamente. |

## Assinatura e pagamentos

| Mensagem ou problema                                                              | Causa                                                                                                                                                    | Solução                                                                                                  |
| --------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| O status permanece como **Aguardando pagamento**                                  | A página de pagamento foi fechada ou o Paddle ainda não confirmou o pagamento.                                                                           | Selecione **Continuar pagamento** ou aguarde se já tiver pago.                                           |
| `the billing account already has a subscription`                                  | A página mostra um status desatualizado.                                                                                                                 | Recarregue a página.                                                                                     |
| A assinatura está **Ativa**, mas não há crédito                                   | O Paddle confirma o crédito separadamente.                                                                                                               | Aguarde alguns minutos e recarregue a página. Um pagamento com desconto de 100% não adiciona crédito.    |
| **Adicionar crédito** não está disponível, `Top-ups need an active subscription.` | A assinatura não está ativa.                                                                                                                             | Inicie a assinatura ou corrija a forma de pagamento.                                                     |
| `the payment provider rejected the top-up`                                        | O Paddle não efetuou a cobrança na forma de pagamento. A recarga também é recusada quando faltam menos de 30 minutos para o início da próxima renovação. | Verifique a forma de pagamento ou tente novamente após a renovação.                                      |
| `The payment result is unknown. Retry this top-up to check its result.`           | O Paddle não respondeu a tempo.                                                                                                                          | Selecione **Tentar recarga novamente**. Você não receberá uma cobrança em duplicidade.                   |
| `The safe retry period has ended.`                                                | Já se passaram mais de 24 horas desde a primeira tentativa.                                                                                              | Verifique **Faturas** primeiro. Depois, selecione **Fazer outra recarga** se o pagamento não estiver lá. |
| A recarga automática está desativada, mas você a ativou                           | Duas recargas automáticas consecutivas falharam.                                                                                                         | Corrija a forma de pagamento e ative a recarga automática novamente.                                     |
| Não ocorre nenhuma recarga automática, embora o saldo esteja baixo                | O limite mensal foi atingido, a assinatura não está ativa ou não houve nenhuma cobrança por uso após a ativação da recarga automática.                   | Compare o **Uso do limite mensal** com o limite. Adicione crédito agora com uma recarga manual.          |
| `the transaction has no invoice yet`                                              | O Paddle ainda não gerou o PDF.                                                                                                                          | Tente novamente mais tarde.                                                                              |
| `Enter an amount in USD, for example 25.00.`                                      | O valor contém uma vírgula como separador decimal ou contém texto.                                                                                       | Use um ponto como separador decimal, por exemplo, `1,000.00`.                                            |

## Membros e exclusão

| Mensagem                                                              | Causa                                                            | Solução                                                                                                           |
| --------------------------------------------------------------------- | ---------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `the caller's role in the billing account does not allow this action` | Sua função mudou ou não concede as permissões necessárias.       | Fale com o proprietário ou com um administrador. Consulte [Funções](/pt-BR/guide/accounts-billing/members#roles). |
| `It was not found, or you no longer have access to it.`               | A conta de cobrança foi excluída ou você não é mais membro dela. | Peça um convite a um proprietário ou administrador.                                                               |
| `a billing account with a negative balance cannot be deleted`         | A conta de cobrança tem uma dívida.                              | Adicione crédito até que o saldo seja de US$ 0 ou mais.                                                           |
| `a billing account with linked organizations cannot be deleted`       | Ainda há uma organização vinculada.                              | Desvincule cada organização no console do OwnSand.                                                                |
| `a top-up payment is still awaiting confirmation`                     | O Paddle ainda não confirmou o pagamento de uma recarga.         | Aguarde a confirmação e tente novamente.                                                                          |

## Organizações do OwnSand

Se a situação da cobrança não permitir uma ação, o OwnSand a recusará com uma destas mensagens. A ferramenta de linha de comando e os SDKs mostram o texto da segunda coluna, que termina com o endereço do Delino Accounts. Não envie a mesma solicitação novamente até resolver o problema de cobrança.

| A mensagem no console começa com                                       | A mensagem na CLI e nos SDKs começa com | Causa                                                       | Solução                                                                                                                                                |
| ---------------------------------------------------------------------- | --------------------------------------- | ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `No billing account is linked to this organization.`                   | `billing account required`              | Não há nenhuma conta de cobrança vinculada.                 | O proprietário da organização deve [vincular uma conta de cobrança](/pt-BR/guide/accounts-billing#set-up-billing).                                     |
| `The linked billing account has no active subscription or no balance.` | `billing blocked`                       | A assinatura não está ativa ou o saldo é de US$ 0 ou menos. | [Regularize a conta de cobrança](/pt-BR/guide/accounts-billing/non-payment#recover).                                                                   |
| `This organization is suspended`                                       | `billing suspended`                     | O bloqueio durou 3 dias.                                    | [Regularize a conta de cobrança](/pt-BR/guide/accounts-billing/non-payment#recover). Em seguida, o OwnSand retoma a execução das sandboxes que pausou. |

Estas mensagens podem aparecer quando você vincula uma conta de cobrança no console:

| Mensagem                                                     | Causa                                                      | Solução                                                               |
| ------------------------------------------------------------ | ---------------------------------------------------------- | --------------------------------------------------------------------- |
| `You are not an owner or admin of any billing account.`      | Você não tem nenhuma conta de cobrança que possa vincular. | Crie uma conta de cobrança ou solicite a função de **Administrador**. |
| `the organization is linked to another billing account`      | Cada organização pode ter no máximo uma conta de cobrança. | Desvincule primeiro a conta de cobrança atual.                        |
| `OwnSand is not available right now. Try again in a moment.` | O OwnSand não conseguiu confirmar a vinculação.            | Aguarde um minuto e vincule a mesma conta de cobrança novamente.      |

Se não encontrar os dados de uso de uma organização, verifique o mês (UTC) e aguarde 10 minutos. O uso anterior à vinculação da conta de cobrança não aparece e não é cobrado.

Se nenhuma dessas soluções resolver o problema, [obtenha ajuda](/pt-BR/guide/getting-started#get-help). Em caso de problema com um pagamento, inclua o ID da transação, mas não inclua faturas nem dados de pagamento.
