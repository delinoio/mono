# Chaves virtuais

Uma chave virtual é o token que um aplicativo usa para enviar solicitações de inferência. Ela funciona em um único espaço de trabalho. Você pode limitar, rotacionar e revogar a chave sem alterar a chave do provedor.

Para emitir, rotacionar ou derivar uma chave, você precisa das permissões `manage` e `use` no espaço de trabalho. Para alterar ou revogar uma chave, basta ter a permissão `manage`.

## Emitir uma chave

No console, abra **Chaves virtuais** e selecione **Emitir chave virtual**. Insira um nome e, se quiser, os limites, e selecione **Emitir chave virtual**.

Com a CLI:

```bash
printf '%s\n' '{
  "Name": "checkout-service",
  "Models": ["<upstream-model>"],
  "MicroUSD": 50000000,
  "ExpiresAt": "2027-06-30T00:00:00Z"
}' | delino-gateway rpc key.issue --input - --json
```

O resultado contém `KeyID`, `VersionID` e `Token`. O gateway armazena apenas um hash do token, portanto, copie o token agora. O token começa com `dgv_`.

| Campo       | Rótulo no console                                                     | Significado                                                                  |
| ----------- | --------------------------------------------------------------------- | ---------------------------------------------------------------------------- |
| `Name`      | **Nome**                                                              | Um nome para identificar a chave.                                            |
| `Owner`     | **ID da conta de serviço**                                            | Usuário ou conta de serviço a quem pertence a chave. Por padrão, é você.     |
| `ExpiresAt` | **Expiração**                                                         | Fim da validade, no formato de data e hora RFC 3339. Por padrão, não expira. |
| `Models`    | **Modelos, separados por vírgula, ou [] para não conceder nenhum**    | Modelos permitidos.                                                          |
| `Providers` | **Provedores, separados por vírgula, ou [] para não conceder nenhum** | Provedores permitidos.                                                       |
| `Requests`  | **Limite de requisições**                                             | Número máximo de solicitações durante a vida útil da chave.                  |
| `Tokens`    | **Limite de tokens**                                                  | Número máximo de tokens durante a vida útil da chave.                        |
| `MicroUSD`  | **Orçamento em micro-USD**                                            | Custo máximo durante a vida útil da chave. USD 1 equivale a 1000000.         |

- `Models` compara o ID do modelo no provedor, não o nome do alias. Uma chave que tenha o nome do alias nessa lista não pode usar o alias.
- Se você omitir `Models` ou `Providers`, a chave não adicionará nenhuma restrição. Uma lista vazia não permite nada.
- Um limite de zero significa que não há limite. Os limites nunca são redefinidos. Para um orçamento diário, semanal ou mensal, use uma [política](/pt-BR/guide/gateway/policies#budgets).

Uma chave funciona apenas enquanto o proprietário tem a permissão `use` no espaço de trabalho. Se o proprietário sair da equipe, as solicitações feitas com a chave receberão o código de status 403. Para aplicativos, use uma [conta de serviço](/pt-BR/guide/gateway/access#service-accounts) como proprietária. A conta de serviço precisa da permissão `use`.

Para usar as suas [próprias contas](/pt-BR/guide/gateway/account-pools), emita e rotacione a chave você mesmo. Se outra pessoa emitiu, rotacionou ou derivou a chave para você, a chave não pode usá-las.

## Alterar uma chave

Na linha da chave, selecione **Editar**. Com a CLI, envie o `KeyID` e os campos que deseja alterar:

```bash
printf '%s\n' '{"KeyID":"<key-id>","MicroUSD":80000000}' |
  delino-gateway rpc key.update --input -
```

Os campos omitidos mantêm seus valores. Os novos valores valem a partir da próxima solicitação. Não é possível alterar uma chave revogada, expirada ou efêmera.

Para definir limites de taxa, regras de acesso e regras de conteúdo para uma única chave, configure uma [política de chave](/pt-BR/guide/gateway/policies).

## Rotacionar uma chave {#rotate}

A rotação cria um novo token para a mesma chave. O ID da chave, os limites e o uso registrado permanecem inalterados.

1. Na linha da chave, selecione **Rotacionar**. Insira um período de sobreposição em segundos, durante o qual o token antigo também funcionará. Com a CLI:

   ```bash
   printf '%s\n' '{"KeyID":"<key-id>","OverlapSeconds":3600}' |
     delino-gateway rpc key.rotate --input - --json
   ```

2. Copie o novo token para o aplicativo.
3. Verifique em **Chaves virtuais** ou com `key.list` se a nova versão tem um horário de último uso em `LastUsed`.

**Aviso:** Sem um período de sobreposição, o token antigo para de funcionar imediatamente.

Para encerrar a sobreposição antes do prazo, revogue apenas a versão antiga:

```bash
printf '%s\n' '{"KeyID":"<key-id>","VersionID":"<old-version-id>"}' |
  delino-gateway rpc key.revoke --input -
```

### Agendar uma rotação {#schedule}

O gateway pode rotacionar uma chave em um horário específico e gravar o novo token em um armazenamento de segredos. O operador registra o destino na [configuração `SECRET_STORES`](/pt-BR/guide/gateway/settings#secret-stores) com a finalidade `delivery`.

No console, selecione **Inspecionar** na linha da chave e, em seguida, **Agendar rotação**. Com a CLI:

```bash
printf '%s\n' '{
  "KeyID": "<key-id>",
  "At": "2027-01-15T03:00:00Z",
  "Destination": "<store-ref>",
  "OverlapSeconds": 86400
}' | delino-gateway rpc key.schedule --input -
```

`key.list` mostra o status da rotação:

| Status        | Significado                                                                                                             |
| ------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `scheduled`   | Ainda não chegou o horário agendado.                                                                                    |
| `unconfirmed` | O gateway iniciou a entrega, mas não recebeu a confirmação. O novo token não funciona.                                  |
| `delivered`   | O armazenamento de segredos confirmou o novo token. Ele está ativo e o período de sobreposição do token antigo começou. |
| `failed`      | A entrega falhou. O token antigo continua funcionando e o novo não funciona.                                            |
| `cancelled`   | Alguém cancelou a rotação ou a chave não estava mais ativa.                                                             |

O gateway nunca envia o mesmo token uma segunda vez. Após o status `failed`, corrija o problema no armazenamento e agende uma nova rotação. Se o status permanecer como `unconfirmed`, primeiro cancele a rotação com **Cancelar rotação** ou `key.cancel`. O valor no armazenamento será inválido, portanto rotacione a chave e salve o novo token.

## Revogar uma chave

Na linha da chave, selecione **Revogar**. Com a CLI:

```bash
printf '%s\n' '{"KeyID":"<key-id>"}' | delino-gateway rpc key.revoke --input -
```

Todos os tokens da chave e todas as suas chaves efêmeras param de funcionar imediatamente e recebem o status 401. Não é possível desfazer uma revogação. A chave permanece na lista e os dados de uso continuam disponíveis.

## Chaves efêmeras {#ephemeral}

Uma chave efêmera é uma chave filha de uma chave virtual. Use-a em uma tarefa de curta duração no lugar da chave pai. O token começa com `dge_`.

No console, selecione **Inspecionar** na linha da chave e, em seguida, **Emitir chave efêmera**. Com a CLI:

```bash
printf '%s\n' '{
  "KeyID": "<parent-key-id>",
  "ExpiresAt": "2027-01-15T04:00:00Z",
  "Requests": 100
}' | delino-gateway rpc key.derive --input - --json
```

- `ExpiresAt` é obrigatório e não pode ser posterior à expiração da chave pai.
- A chave filha não pode ter mais modelos ou provedores do que a chave pai.
- O uso da chave filha também conta para os limites da chave pai.
- Com um `RunID`, a chave funciona apenas para uma [execução de agente](/pt-BR/guide/gateway/agent-runs).
- Não é possível alterar ou rotacionar uma chave efêmera nem derivar outra chave a partir dela. Você pode revogá-la.

## Próximas etapas

- [Conectar um aplicativo](/pt-BR/guide/gateway/applications) mostra onde inserir o token.
- [Políticas e orçamentos](/pt-BR/guide/gateway/policies) explica como adicionar limites de taxa e orçamentos.
