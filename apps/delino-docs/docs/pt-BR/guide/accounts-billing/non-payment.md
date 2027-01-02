# Quando o crédito acaba

Uma organização do OwnSand precisa de uma conta de faturamento vinculada com uma assinatura ativa e um saldo acima de 0 créditos. Se algum desses requisitos não for atendido, o OwnSand restringe a organização em duas fases e remove as restrições quando o problema de faturamento é resolvido.

## Fases

| Fase          | Início                                                                                       | Efeito                                                                                                                                              |
| ------------- | -------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Bloqueada** | Imediatamente                                                                                | O OwnSand rejeita novos sandboxes, pools aquecidos (warm pools), snapshots, modelos e dispositivos. Os sandboxes em execução continuam funcionando. |
| **Suspensa**  | 3 dias após o início do bloqueio ou imediatamente ao desvincular de novo em menos de 30 dias | O OwnSand também pausa os sandboxes em execução e rejeita comandos e transferências de arquivos.                                                    |

Esta tabela mostra o que você pode fazer em cada fase:

| Ação                                                                                    | Bloqueada | Suspensa |
| --------------------------------------------------------------------------------------- | --------- | -------- |
| Criar ou retomar um sandbox                                                             | Não       | Não      |
| Criar um pool aquecido (warm pool) ou aumentar seu tamanho desejado                     | Não       | Não      |
| Criar ou exportar um snapshot, criar um modelo                                          | Não       | Não      |
| Criar um token de registro, aprovar registro pelo navegador ou registrar um dispositivo | Não       | Não      |
| Executar um comando, ler ou gravar um arquivo                                           | Sim       | Não      |
| Pausar um sandbox                                                                       | Sim       | Sim      |
| Listar e obter recursos                                                                 | Sim       | Sim      |
| Excluir sandboxes, snapshots e modelos, remover dispositivos                            | Sim       | Sim      |
| Alterar o vínculo da conta de faturamento, transferir ou excluir a organização          | Sim       | Sim      |

- Uma nova organização sem conta de faturamento é bloqueada no momento da criação e suspensa 3 dias depois.
- Se uma conta de faturamento for desvinculada novamente antes de se completarem 30 dias desde a última desvinculação, a organização será suspensa imediatamente. Nos demais casos, uma organização com o faturamento em dia tem 72 horas antes da suspensão.
- Se você desvincular a conta de faturamento ou vincular outra que também não tenha crédito, a contagem dos 3 dias não recomeça.
- Um sandbox pausado mantém seu disco. Se ele tiver um tempo máximo de vida, a contagem desse tempo continua, e o OwnSand exclui o sandbox quando o prazo termina.
- O OwnSand não exclui snapshots exportados por falta de pagamento. O armazenamento deles continua gerando custos e aumenta a dívida. Exclua os snapshots de que você não precisa.
- Um dispositivo offline pausa seus sandboxes quando se reconecta.

O SandRun não pode iniciar executores nessas fases. As novas solicitações permanecem na fila e são iniciadas depois que você resolve o problema de faturamento, a menos que o tempo máximo de espera na fila se esgote antes.

## SandRun, SandFlow e Gateway Cloud {#shared-services}

Esses serviços compartilham com o OwnSand o mesmo [vínculo com uma conta de faturamento](/pt-BR/guide/accounts-billing#set-up-billing). Enquanto essa conta estiver bloqueada ou suspensa, ou quando não houver conta vinculada, eles não iniciam novos trabalhos pagos:

- O SandRun não registra novos executores do GitHub Actions. Os executores já registrados ainda podem aceitar trabalhos.
- O SandFlow rejeita novas execuções e adia a execução.
- O Gateway Cloud rejeita novas solicitações de modelos hospedados.

Você ainda pode consultar resultados e histórico, cancelar trabalhos e fazer a limpeza.

## Verificar o status

- **Console do OwnSand:** todos os membros veem um banner com o motivo e o horário da suspensão.
- **Delino Accounts:** a seção **Organizações** mostra o status **Ativa**, **Bloqueada** ou **Suspensa** de cada organização, com o motivo **Sem assinatura ativa** ou **Sem crédito disponível**.
- **E-mail:** o proprietário e os administradores da conta de faturamento recebem um e-mail quando uma organização é bloqueada e outro quando ela é suspensa. Se a organização não tiver uma conta de faturamento, nenhum e-mail será enviado. Proprietários e administradores que desativaram os [avisos de cobrança](/pt-BR/guide/accounts-billing/credit#emails) não recebem esses e-mails.
- **Linha de comando:** execute `delino ownsand billing status`. Informe o ID da organização em `OWNSAND_ORG` ou `--org`. O comando usa a chave de API de `OWNSAND_API_KEY` quando você a define. Caso contrário, usa o login de `delino login`.

Para uma organização bloqueada, o comando exibe uma saída como esta:

```text
organization: 0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b
status: blocked
reason: blocked
billing account: linked
```

Ele também exibe o início do bloqueio e o horário da suspensão. Se nenhuma conta de faturamento estiver vinculada, o motivo será `account-required`.

## Restaurar o acesso {#recover}

1. Identifique o motivo no banner do console do OwnSand.
2. Resolva o problema:

   | Motivo                                     | Solução                                                                                                                                                                                                      |
   | ------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
   | Nenhuma conta de faturamento vinculada     | O proprietário da organização [vincula uma conta de faturamento](/pt-BR/guide/accounts-billing#set-up-billing).                                                                                              |
   | Sem assinatura ou assinatura **Cancelada** | Um proprietário ou administrador da conta de faturamento [inicia a assinatura](/pt-BR/guide/accounts-billing/credit#start).                                                                                  |
   | **Assinatura inativa**                     | Houve uma falha no pagamento da renovação. [Corrija a forma de pagamento](/pt-BR/guide/accounts-billing/credit#payment-method) e aguarde até que a Paddle efetue a cobrança.                                 |
   | O saldo é igual ou inferior a 0 créditos   | [Adicione crédito](/pt-BR/guide/accounts-billing/credit#top-up) até que o saldo fique acima de 0 créditos. O crédito é usado primeiro para quitar a dívida, portanto, compre um valor superior ao da dívida. |

3. Aguarde alguns minutos. O OwnSand verifica o status do faturamento a cada minuto.

Em seguida, o OwnSand remove as restrições e retoma os sandboxes que pausou por falta de pagamento. Ele não retoma os sandboxes que você pausou. Os sandboxes que atingiram o tempo máximo de vida nesse intervalo são excluídos.

## Evitar uma interrupção

- Ative a [recarga automática](/pt-BR/guide/accounts-billing/credit#automatic-top-up) com um limite mensal superior ao seu consumo habitual.
- Se você não usa a recarga automática, configure o alerta de saldo baixo para um valor equivalente ao custo de alguns dias de uso.
- Adicione uma segunda pessoa como administradora da conta de faturamento para que mais de uma pessoa receba os e-mails e possa efetuar o pagamento.
- Antes de transferir a propriedade de uma organização, prepare uma conta de faturamento para o novo proprietário. Desvincule a conta de faturamento antes de transferir ou excluir uma equipe.

## Próximas etapas

- A página [Solução de problemas de faturamento](/pt-BR/guide/accounts-billing/troubleshooting) lista as mensagens de erro.
