# Delino Gateway

O Delino Gateway é um gateway de IA auto-hospedado. Suas aplicações chamam um único endpoint com uma chave do workspace e um alias de modelo. Você pode mudar o modelo, o provedor ou as credenciais por trás de um alias sem alterar suas aplicações.

**O Delino Gateway é uma prévia de desenvolvimento.** Comece com um provedor simulado e leia o [guia do operador](https://github.com/delinoio/mono/blob/main/oss/gateway/OPERATIONS.md) antes de habilitar um provedor que cobra de você.

## Instalar o gateway

1. Abra as [versões do Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true).
2. Baixe `delino-gateway-v<version>-linux-<arch>.tar.gz` para `amd64` ou `arm64`.
3. Compare o arquivo com a entrada correspondente em `SHA256SUMS`.
4. Extraia o arquivo compactado e coloque `delino-gateway` no seu `PATH`.

O executável inclui o servidor, a ferramenta de linha de comando e o console web.

## Iniciar o gateway

Você precisa de um banco de dados PostgreSQL dedicado e de um papel de banco de dados que possa criar tabelas.

1. Defina `DATABASE_URL` com a URL de conexão do banco de dados.
2. Crie uma chave de instalação com `openssl rand -base64 32` e defina-a como `MASTER_KEY`. Guarde a chave em um gerenciador de segredos. Se você a perder, não poderá ler os dados armazenados.
3. Crie o proprietário e inicie o servidor. A senha deve ter de 12 a 1024 bytes.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   delino-gateway serve
   ```

4. Abra `http://127.0.0.1:8080` e entre no console web.

Antes de permitir o acesso remoto, coloque um endpoint TLS na frente do gateway.

## Enviar uma solicitação de teste

Este exemplo usa um provedor simulado, portanto não precisa de uma conta de provedor e não tem custo. Ele precisa de `curl` e `jq`.

1. Em um segundo terminal, entre e guarde a sessão em variáveis de ambiente:

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. Adicione o provedor simulado, o alias `coding` e uma chave do workspace:

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

3. Chame o alias pelo endpoint compatível com a OpenAI:

   ```bash
   curl http://127.0.0.1:8080/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

O console mostra a solicitação, o modelo selecionado e as tentativas com o provedor.

## Conectar um provedor

O gateway aceita os formatos de solicitação nativos da OpenAI, da Anthropic e do Gemini. Para usar um provedor real, registre o endpoint e a credencial, defina os limites de gastos e, em seguida, substitua a rota simulada do alias. A [configuração de provedores](https://github.com/delinoio/mono/blob/main/oss/gateway/README.md#connect-an-authorized-provider) mostra os comandos. Uma chamada a um provedor real pode gerar cobranças desse provedor.

## Usar o Gateway Cloud

O Delino Gateway Cloud é uma prévia hospedada com dois modos:

- **Inferência hospedada:** O Delino executa o gateway, e você fornece suas próprias credenciais de provedor.
- **Híbrido:** Sua instalação executa as solicitações, e você gerencia a política dela no Gateway Cloud.

Você paga diretamente ao provedor de modelos. O Gateway Cloud não acrescenta taxas durante a prévia. Consulte o [guia do Gateway Cloud](https://github.com/delinoio/mono/blob/main/oss/gateway/CLOUD.md) para configurá-lo.
