# Início rápido

Este procedimento inicia um gateway no seu computador e envia uma solicitação por meio de um provedor simulado. Um provedor simulado retorna uma resposta fixa, portanto você não precisa de uma conta de provedor e não tem nenhum custo.

## Antes de começar

- [Instale](/pt-BR/guide/gateway/installation) o `delino-gateway`.
- Instale o `curl` e o `jq`.
- Prepare um banco de dados PostgreSQL vazio. Para um teste, basta um contêiner:

  ```sh
  docker run -d --name gateway-db -p 127.0.0.1:5432:5432 \
    -e POSTGRES_USER=gateway -e POSTGRES_HOST_AUTH_METHOD=trust postgres:18
  ```

  Esse banco de dados aceita conexões sem senha. Use-o apenas para este teste.

Os comandos desta página são para Bash.

## Inicie o gateway

1. No primeiro terminal, defina a URL do banco de dados e uma nova chave de instalação:

   ```bash
   export DATABASE_URL='postgres://gateway@127.0.0.1:5432/gateway?sslmode=disable'
   export MASTER_KEY="$(openssl rand -base64 32)"
   ```

   Mantenha este terminal aberto. Se você iniciar o gateway novamente com outra chave, ele não conseguirá ler o banco de dados.

2. Crie a conta do proprietário. Use uma senha de pelo menos 12 caracteres.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

3. Inicie o servidor:

   ```bash
   delino-gateway serve
   ```

   O terminal exibe `gateway started address=127.0.0.1:8080`.

## Configure um modelo simulado no console

1. Abra `http://127.0.0.1:8080`. Entre com `owner@example.org` e sua senha. A página **Visão geral** será aberta.
2. Abra **Provedores** e selecione **Adicionar provedor simulado**. Digite o nome `demo` e selecione **Adicionar provedor simulado**.
3. Abra **Aliases** e selecione **Vincular alias**. Insira os valores a seguir e selecione **Vincular alias**:

   | Campo                            | Valor       |
   | -------------------------------- | ----------- |
   | **Nome do alias**                | `coding`    |
   | **Nome do provedor**             | `demo`      |
   | **Modelo upstream**              | `demo-v1`   |
   | **Limite de contexto em tokens** | `8192`      |
   | **Este modelo é gratuito**       | Selecionado |

4. Abra **Chaves virtuais** e selecione **Emitir chave virtual**. Digite o nome `local-demo` e selecione **Emitir chave virtual**.
5. A caixa de diálogo **Copie seu token agora** exibe o token. Copie-o, pois o gateway não o exibirá novamente.

A próxima seção apresenta as mesmas etapas com a ferramenta de linha de comando. Use apenas um dos dois métodos.

## Configure um modelo simulado com a CLI

1. Em um segundo terminal, entre na sua conta. Os comandos armazenam a sessão em variáveis de ambiente.

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. Adicione o provedor e o alias. Cada comando exibe o objeto salvo.

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   ```

3. Emita uma chave virtual e armazene o token em uma variável:

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

   Se você criou a chave no console, use este comando em vez do anterior e cole o token:

   ```bash
   read -rs -p 'Virtual key: ' virtual_key
   ```

## Envie uma solicitação

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

O provedor simulado responde:

```json
{
  "id": "chatcmpl-mock",
  "object": "chat.completion",
  "model": "demo-v1",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Mock" },
      "finish_reason": "stop"
    }
  ]
}
```

O modelo na resposta é `demo-v1`, embora a aplicação tenha enviado `coding`.

## Examine a solicitação

No console, abra **Requisições** e selecione a solicitação. A página mostra o alias, o modelo selecionado, o status e cada tentativa.

Com a CLI, liste as solicitações:

```bash
delino-gateway rpc request.list
```

A solicitação também aparece nas métricas como tráfego simulado. A página **Uso** permanece vazia, pois o gateway não registra o uso nem o custo das solicitações simuladas.

## Altere o modelo sem modificar a aplicação

Vincule o mesmo alias a outro modelo e envie a mesma solicitação novamente:

```bash
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v2","Context":8192,"Free":true}]}' |
  delino-gateway rpc alias.set --input -
```

Agora a resposta contém `"model":"demo-v2"`.

## Limpeza

1. Uma sessão expira após 12 horas. Para encerrar as sessões antes disso, selecione **Sair** no console. Para a sessão do segundo terminal, use `delino-gateway rpc session.list` e `session.revoke`.
2. Remova as credenciais do terminal:

   ```bash
   unset DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE virtual_key
   ```

3. No primeiro terminal, pressione Ctrl+C para interromper o servidor.
4. Se você usou o banco de dados de teste, remova-o:

   ```sh
   docker rm -f gateway-db
   ```

## Próximas etapas

- [Provedores e chaves](/pt-BR/guide/gateway/providers) explica como conectar um provedor real.
- [Conectar um aplicativo](/pt-BR/guide/gateway/applications) explica como configurar o SDK.
- [Conectar um agente de programação](/pt-BR/guide/gateway/applications#coding-agents) explica como configurar o Claude Code, o Codex ou o OpenCode.
- [Políticas e orçamentos](/pt-BR/guide/gateway/policies) explica como definir limites antes de começar a gastar.
