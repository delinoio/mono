# Introdução

O Delino cria ferramentas de desenvolvimento para equipes que executam cargas de trabalho de IA, sandboxes e jobs de CI em hardware próprio.

## Produtos

| Produto                                | Finalidade                                                                                                                                     |
| -------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/pt-BR/guide/gateway) | Oferece às aplicações um único endpoint para seus provedores de modelos. Você gerencia as rotas, as chaves e os orçamentos.                    |
| [OwnSand](/pt-BR/guide/ownsand)        | Transforma seus dispositivos Linux, macOS e Windows em uma nuvem privada de sandboxes.                                                         |
| [SandRun](/pt-BR/guide/sandrun)        | Executa jobs do GitHub Actions, sessões de agentes de programação e sessões de desenvolvimento nos dispositivos da sua organização do OwnSand. |

## Como os produtos funcionam juntos

- O Delino Gateway funciona sozinho. Você o hospeda, e ele não precisa de uma conta Delino.
- O OwnSand executa cada sandbox como uma máquina virtual em um dos seus dispositivos. O Delino hospeda o plano de controle, que seleciona um dispositivo e gerencia o acesso.
- O SandRun usa o OwnSand. Ele mantém uma única fila para todo o trabalho, de modo que um job de CI e uma sessão de agente podem usar os mesmos dispositivos.

## Onde seus dados ficam

- Um Delino Gateway auto-hospedado mantém o banco de dados, as identidades e as credenciais dos provedores na sua instalação.
- Os discos dos sandboxes e os snapshots locais ficam nos seus dispositivos. Um snapshot só sai de um dispositivo quando você o exporta.
- O OwnSand envia a saída dos comandos e o conteúdo dos arquivos diretamente entre seu computador e o dispositivo quando a rede permite. Caso contrário, um relay do Delino os encaminha e não os armazena.

## Código-fonte e licenças

O código-fonte está no repositório [delinoio/mono](https://github.com/delinoio/mono). O Delino Gateway, as ferramentas de linha de comando e os SDKs usam a Apache License 2.0. Os servidores hospedados, o agente de dispositivo do OwnSand e seu auxiliar para o sistema convidado usam a Functional Source License (`FSL-1.1-ALv2`).

## Próxima etapa

Acesse [Primeiros passos](/pt-BR/guide/getting-started) para escolher um produto.
