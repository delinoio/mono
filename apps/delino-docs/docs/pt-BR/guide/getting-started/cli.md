# Delino CLI

[Baixe e verifique o executável](/pt-BR/guide/getting-started/downloads) e abra um novo terminal. Estes comandos não exigem credenciais:

```sh
delino version
delino help
delino ownsand help
delino sandcrew help
delino sandflow help
delino sandrun help
```

## Escolha a chave para a tarefa

- Os [comandos do OwnSand](/pt-BR/guide/ownsand/cli#sign-in) usam uma chave pessoal ou da organização em `OWNSAND_API_KEY`. Defina `OWNSAND_ORG` como o ID da organização, não como o nome usado na URL. Teste com `delino ownsand device list`.
- Os [comandos do SandRun](/pt-BR/guide/sandrun/cli) usam uma chave pessoal em `SANDRUN_API_KEY` para as sessões de desenvolvimento. Defina `SANDRUN_ORG` como o ID da organização. Teste com `delino sandrun session profiles`. Use o console para tarefas administrativas.
- Os [comandos do SandCrew](/pt-BR/guide/sandcrew) usam `SANDCREW_API_KEY` e `SANDCREW_ORG`.
- Os [comandos do SandFlow](/pt-BR/guide/sandflow) usam `SANDFLOW_API_KEY` e `SANDFLOW_ORG`.
- O [servidor MCP do Delino](/pt-BR/guide/sandrun/mcp) (`delino mcp`) atende o Gateway (somente leitura por padrão) e os serviços Sand configurados. Ele usa a chave de API de cada serviço (ou `delino login` para os serviços Sand e as credenciais do Gateway para o Gateway) e oferece suporte a `delino mcp install` para registrar clientes compatíveis.

Não cole uma chave na linha de comando. [Leia a chave sem exibi-la na tela](/pt-BR/guide/getting-started/downloads#access) ou forneça-a por meio do repositório de segredos do seu sistema de automação. A chave de um produto não autoriza o acesso a outro produto.

## Comandos compartilhados

O comando `delino login` exige um locatário e um aplicativo registrados. Os arquivos distribuídos não têm um registro padrão. Se aparecer um erro indicando a ausência do endpoint do locatário ou do ID do aplicativo, use uma chave ou o [Delino Console](/pt-BR/guide/getting-started/console).

Quando você tem um locatário e um aplicativo do Logto registrados, `DELINO_LOGTO_ENDPOINT` e `DELINO_LOGTO_APP_ID` selecionam o registro. Siga as instruções do `delino login` para entrar pelo navegador. O comando `delino whoami` lê os dados de login salvos sem acessar a rede. Ele não verifica a chave de API nem o acesso atual. O comando `delino logout` exclui os dados de login e tenta revogar o login. Ele não revoga chaves de API. Revogue-as no produto que as emitiu.

Para scripts, experimente `delino version --output json`. Os comandos compartilhados aceitam `--output text` ou `--output json`, `--no-color`, `--verbose` e `--help` após o nome do comando. Os resultados são enviados para a saída padrão. As solicitações de entrada, os avisos e os erros são enviados para a saída de erro padrão. Os códigos de saída são 0 para sucesso, 1 para falha, 2 para uso incorreto e 130 para interrupção. Os comandos de cada produto têm suas próprias opções e códigos de saída.
