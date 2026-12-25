# Contas e faturamento

Você usa uma única conta Delino para todos os serviços hospedados do Delino. Você gerencia contas de faturamento, crédito e faturas no [Delino Accounts](https://accounts.delino.io).

## Contas de faturamento

Uma conta de faturamento guarda crédito pré-pago em dólares americanos. Ela pode pagar por mais de uma organização, e cada organização tem no máximo uma conta de faturamento.

- **Assinatura:** Os serviços precisam de uma assinatura ativa de $10 por mês. Cada pagamento adiciona até $10 de crédito.
- **Recargas:** Você pode adicionar de $25 a $10,000 por vez. Também pode ativar a recarga automática.
- **Validade:** O crédito expira 12 meses após a compra. O uso do OwnSand consome primeiro o crédito que expira antes.
- **Impostos:** Os preços não incluem impostos. O Paddle processa os pagamentos e adiciona os impostos.

Um proprietário ou administrador da conta de faturamento pode convidar outras pessoas por e-mail.

## Configurar o faturamento

1. Entre no [Delino Accounts](https://accounts.delino.io) e selecione **Criar conta de faturamento**.
2. Abra a conta de faturamento e inicie a assinatura.
3. No [console do OwnSand](https://ownsand.delino.io), abra **Configurações** e depois **Faturamento e uso**. Vincule a conta de faturamento. Você precisa ser o proprietário da organização e proprietário ou administrador da conta de faturamento.

## Preços do OwnSand

| Uso                                                                                               | Preço                        |
| ------------------------------------------------------------------------------------------------- | ---------------------------- |
| Dados que o relay do Delino envia                                                                 | $0.09 por GiB                |
| Armazenamento de snapshots exportados                                                             | $0.03 por GiB ao mês         |
| Chamadas de API que iniciam um comando, leem ou gravam um arquivo, ou criam ou alteram um recurso | $4.50 por milhão de chamadas |
| Chamadas de API que apenas obtêm ou listam recursos, como dispositivos e sandboxes                | $0.36 por milhão de chamadas |

O OwnSand não cobra por dispositivos, membros nem pelo tempo de execução dos sandboxes. Não há nível gratuito nem período de teste. Os dados que vão diretamente entre seu computador e um dispositivo não usam o relay.

O SandRun não cobra de você nesta versão. Um Delino Gateway auto-hospedado não precisa de uma conta de faturamento.

## Quando o crédito acaba

Uma organização precisa de uma conta de faturamento vinculada, uma assinatura ativa e um saldo acima de $0.

1. Se faltar um desses itens, o OwnSand rejeita imediatamente novos sandboxes, snapshots, modelos e dispositivos. Os sandboxes em execução continuam.
2. Após 3 dias, o OwnSand pausa os sandboxes em execução. Ele também rejeita comandos e transferências de arquivos.
3. Quando o saldo e a assinatura voltam a ficar corretos, o OwnSand remove as restrições. Ele retoma os sandboxes que pausou.

Para verificar o status, execute `ownsand billing status` ou abra **Faturamento e uso** no console.
