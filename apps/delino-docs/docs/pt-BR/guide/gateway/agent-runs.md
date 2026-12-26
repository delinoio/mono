# Execuções de agentes

Uma execução agrupa as solicitações que um agente faz ao ser executado uma vez. Você pode definir limites para uma execução, ver suas solicitações e chamadas de ferramentas em um único rastreamento e interrompê-la junto com suas execuções filhas.

O gateway não inicia nem interrompe o processo de um agente. Ele controla apenas as solicitações da execução enviadas ao modelo.

## Iniciar uma execução

No console, abra **Execuções de agentes** e selecione **+ Iniciar execução**. Com a CLI:

```bash
run="$(printf '%s\n' '{"KeyID":"<virtual-key-id>","Requests":200,"MicroUSD":5000000}' |
  delino-gateway rpc run.start --input - --json)"
run_id="$(printf '%s\n' "$run" | jq -er '.ID')"
```

| Campo                            | Significado                                                                                                        |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `KeyID`                          | Chave virtual da execução. Você deve ser o proprietário da chave ou ter a permissão `manage`.                      |
| `ParentID`                       | A execução que iniciou esta execução. O uso também é contabilizado nos limites das execuções pai.                  |
| `Runtime`                        | Nome de um [webhook](/pt-BR/guide/gateway/settings#webhooks) registrado que recebe uma notificação de interrupção. |
| `Requests`, `Tokens`, `MicroUSD` | Limites da execução. Um valor zero ou a omissão do campo indica que não há limite.                                 |

Você precisa da permissão `use`.

## Enviar solicitações na execução

Envie o ID da execução no cabeçalho `X-Delino-Gateway-Run` de cada solicitação:

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H "X-Delino-Gateway-Run: $run_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

Uma solicitação sem o cabeçalho não pertence à execução. Para que um agente só possa trabalhar na própria execução, forneça a ele uma [chave efêmera](/pt-BR/guide/gateway/virtual-keys#ephemeral) com o `RunID`:

```bash
printf '%s\n' "{\"KeyID\":\"<virtual-key-id>\",\"RunID\":\"$run_id\",\"ExpiresAt\":\"2027-01-15T04:00:00Z\"}" |
  delino-gateway rpc key.derive --input - --json
```

Essa chave só funciona com o cabeçalho da execução correspondente. Sem o cabeçalho, a solicitação recebe o status 401.

## Registrar chamadas de ferramentas

O gateway vê as chamadas de ferramentas que um modelo propõe, mas não se elas são de fato executadas. O programa que executa as ferramentas pode informar o resultado de cada chamada:

```bash
printf '%s\n' '{
  "RunID": "<run-id>",
  "RequestID": "<request-id>",
  "CallID": "call-1",
  "Name": "read_file",
  "DurationMS": 12,
  "Outcome": "success"
}' | delino-gateway rpc tool.record --input -
```

- `RequestID` é o `X-Request-ID` de uma solicitação da execução.
- `Outcome` pode ser `success`, `failed` ou `blocked`. Para `blocked`, envie também a `Rule` que bloqueou a chamada.
- Você só pode informar um ID de chamada uma vez por solicitação.
- Não envie argumentos nem resultados. O gateway não tem campos para eles.

## Ver o rastreamento

Selecione uma execução em **Execuções de agentes**. O rastreamento mostra a árvore de execuções, a linha do tempo das solicitações, tentativas e fallbacks, além das chamadas de ferramentas informadas. Com a CLI, use `run.list` e `run.get` com o `RunID`. O resultado também contém o uso da execução e de suas execuções filhas.

## Interromper uma execução {#stop}

1. No rastreamento, selecione **Interromper execução**. Com a CLI, você precisa da permissão `manage`:

   ```bash
   printf '%s\n' '{"RunID":"<run-id>"}' | delino-gateway rpc run.stop --input -
   ```

2. O gateway interrompe a execução e todas as suas execuções filhas. Ele recusa novas solicitações com o status 401, remove as solicitações em espera, cancela as solicitações ativas e revoga as chaves efêmeras das execuções. Ele envia uma notificação `run.stop` a cada ambiente de execução registrado.
3. Verifique se o processo do agente foi encerrado. O gateway não pode fazer essa verificação.
4. Selecione **Confirmar encerramento** ou use `run.confirm`. A execução passa a exibir **Encerramento confirmado**.

Não é possível reiniciar uma execução interrompida. Se `NotificationFailures` no resultado contiver uma execução, o webhook dela não está registrado e você deverá interromper o ambiente de execução por conta própria. Uma solicitação cancelada ainda pode gerar custos. Consulte [Liquidar uma solicitação de custo incerto](/pt-BR/guide/gateway/usage#settle).

## Próximos passos

- [Uso e custos](/pt-BR/guide/gateway/usage) explica como agrupar os custos por execução.
- [Solicitações e monitoramento](/pt-BR/guide/gateway/monitoring) descreve os webhooks.
- [Operar com um agente de IA](/pt-BR/guide/gateway/ai-agents) explica como deixar um agente gerenciar o próprio gateway.
