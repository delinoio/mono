---
title: Desenvolvedores
description: Execute gateways de IA, sandboxes privados em máquinas virtuais, filas de CI e agentes de programação para desktop no seu próprio hardware.
sidebar: false
outline: false
---

# Execute cargas de trabalho de IA, sandboxes e CI no seu próprio hardware

Use cada ferramenta da Delino de forma independente ou combine-as em uma infraestrutura de execução privada sob o controle da sua equipe.

[Leia a documentação](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## Produtos

### Delino Gateway

Ofereça aos seus aplicativos um único endpoint para acessar seus provedores de modelos. Gerencie aliases de modelos, chaves de espaços de trabalho, rotação de credenciais, orçamentos e visibilidade das solicitações sem modificar seus aplicativos. Disponível em versão prévia de desenvolvimento auto-hospedada sob a licença Apache 2.0 e em versão prévia hospedada (Gateway Cloud).

[Leia o guia do Delino Gateway](https://docs.delino.io/guide/gateway)

### OwnSand

Transforme suas máquinas Linux, macOS e Windows em uma nuvem privada de sandboxes. Cada sandbox é executado como uma máquina virtual isolada cujo disco permanece no seu dispositivo. Gerencie dispositivos e sandboxes pelo console web, pela CLI da Delino ou pelos SDKs para TypeScript e Go.

[Leia o guia do OwnSand](https://docs.delino.io/guide/ownsand)

### SandRun

Execute jobs do GitHub Actions e sessões interativas de desenvolvimento a partir de uma única fila com prioridades nos seus dispositivos OwnSand. Cada job ou sessão recebe um novo sandbox em uma máquina virtual, que é removido automaticamente quando o trabalho termina.

[Leia o guia do SandRun](https://docs.delino.io/guide/sandrun)

### BYOA by Delino

Integre agentes de programação — incluindo OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI e OpenCode — a aplicativos para desktop desenvolvidos com Tauri. Cada usuário executa o agente com seu próprio login e plano por meio do comando `byoa`, do plugin para Tauri e dos componentes React.

[Leia o guia do BYOA](https://docs.delino.io/guide/byoa)

## Como os produtos funcionam em conjunto

- **Delino Gateway** funciona de forma independente. Um gateway auto-hospedado não exige uma conta Delino.
- **OwnSand** funciona de forma independente com sua conta Delino, sua organização, sua conta de faturamento e pelo menos um dispositivo cadastrado.
- **SandRun** usa o OwnSand como base para que os jobs de CI e as sessões de desenvolvimento compartilhem uma única fila e as mesmas máquinas.
- **BYOA by Delino** funciona de forma independente e não exige uma conta Delino.

## Licenciamento transparente

Todo o código-fonte está disponível em [delinoio/mono](https://github.com/delinoio/mono).

| Componente                                                                                      | Licença                                    |
| ----------------------------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway, CLI da Delino, SDKs, BYOA e consoles web                                        | Licença Apache 2.0                         |
| Planos de controle hospedados, agente de dispositivo e auxiliar do sistema convidado do OwnSand | Functional Source License (`FSL-1.1-ALv2`) |

Cada versão lançada sob a licença `FSL-1.1-ALv2` passa a ser licenciada sob a Licença Apache 2.0 dois anos após o lançamento.

Procura um assistente pessoal de IA para anotações, links e monitoramento no dia a dia? [Conheça o Lino](/pt-BR/lino) ou consulte [Privacidade e hardware](/pt-BR/privacy) para saber onde os dados ficam armazenados.
