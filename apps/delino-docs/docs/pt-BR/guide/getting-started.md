# Primeiros passos

Escolha o produto para sua tarefa e, em seguida, prepare sua conta e seu hardware.

## Escolher um produto

| Tarefa                                                                                    | Produto                                                                               |
| ----------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Enviar solicitações a modelos por um único endpoint                                       | [Delino Gateway](/pt-BR/guide/gateway)                                                |
| Criar sandboxes isolados nos seus dispositivos                                            | [OwnSand](/pt-BR/guide/ownsand)                                                       |
| Executar jobs de CI, agentes de programação ou sessões de desenvolvimento em dispositivos | Primeiro o [OwnSand](/pt-BR/guide/ownsand) e depois o [SandRun](/pt-BR/guide/sandrun) |

## Verificar os requisitos

| Produto        | Conta Delino | Conta de faturamento | Outros requisitos                                        |
| -------------- | ------------ | -------------------- | -------------------------------------------------------- |
| Delino Gateway | Não          | Não                  | Um host Linux e um banco de dados PostgreSQL             |
| OwnSand        | Sim          | Sim                  | Um dispositivo compatível com virtualização de hardware  |
| SandRun        | Sim          | Pelo OwnSand         | Uma organização do OwnSand com pelo menos um dispositivo |

[Contas e faturamento](/pt-BR/guide/accounts-billing) descreve a conta de faturamento e os preços.

## Entrar

1. Abra o [console do OwnSand](https://ownsand.delino.io) ou o [console do SandRun](https://sandrun.delino.io).
2. Selecione **Entrar com o Delino**. A mesma conta funciona nos dois consoles.
3. Crie uma organização. Se um administrador convidou você, abra o link do convite.

## Baixar as ferramentas de linha de comando

Cada ferramenta tem suas próprias versões no GitHub:

- [Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)
- [CLI do OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)
- [Agente de dispositivo do OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)
- [CLI do SandRun](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)

Baixe o arquivo para seu sistema operacional e `SHA256SUMS` da mesma versão. No Linux, verifique o download antes de usá-lo:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

## Obter ajuda

Para relatar um problema, [abra uma issue no GitHub](https://github.com/delinoio/mono/issues/new). Inclua a versão, o resultado esperado e o resultado real. Não inclua credenciais nem dados privados.
