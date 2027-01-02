---
title: Desenvolvedores
description: Escolha um gateway de modelos, execute tarefas de CI e agentes de programação em sandboxes privados ou automatize um fluxo de trabalho com o SandFlow.
sidebar: false
outline: false
---

# Execute cargas de trabalho de IA, sandboxes e tarefas de CI no seu próprio hardware

Comece com uma máquina sob seu controle. Registre-a uma única vez e use-a para executar uma tarefa de CI, conversar com um agente de programação ou executar um fluxo de trabalho agendado. Você também pode usar o Delino Gateway ou o BYOA sem registrar uma máquina.

[Abrir o Delino Console](https://console.delino.io) · [Ler a documentação](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## Produtos

### Delino Gateway

Ofereça às suas aplicações um único endpoint para acessar seus provedores de modelos. Gerencie aliases de modelos, chaves virtuais, rotação de credenciais, orçamentos e logs de solicitações sem modificar o código das aplicações. Disponível em versão preliminar para desenvolvimento com hospedagem própria sob a licença Apache 2.0 e em versão preliminar hospedada (Gateway Cloud).

[Ler o guia do Delino Gateway](https://docs.delino.io/guide/gateway) · [Abrir o Gateway Cloud](https://console.delino.io/products/gateway)

### OwnSand

Transforme suas máquinas Linux, macOS e Windows em uma nuvem privada de sandboxes. Cada sandbox é executado como uma máquina virtual isolada cujo disco permanece no seu dispositivo. Gerencie dispositivos no console web e trabalhe com sandboxes pelo console, pela Delino CLI ou pelo SDK para Go.

[Ler o guia do OwnSand](https://docs.delino.io/guide/ownsand) · [Abrir o OwnSand](https://console.delino.io/products/ownsand)

### SandRun

Execute tarefas do GitHub Actions em seus dispositivos OwnSand a partir de uma fila com prioridades. Cada tarefa recebe um novo sandbox de máquina virtual, que é excluído automaticamente quando o trabalho termina.

[Ler o guia do SandRun](https://docs.delino.io/guide/sandrun) · [Abrir o SandRun](https://console.delino.io/products/sandrun)

### SandCrew

Inicie uma sessão de programação com o Claude Code ou o OpenAI Codex usando suas credenciais de provedor ou as da sua organização. Peça ao agente que investigue um teste com falha, examine as diferenças no código e responda às solicitações de permissão no chat. Pause a sessão e retome-a mais tarde sem abrir um pull request.

[Abrir o SandCrew](https://console.delino.io/products/sandcrew)

### SandFlow

Descreva um objetivo e suas restrições em linguagem natural ou escreva um fluxo de trabalho em TypeScript. Inicie o fluxo manualmente, de acordo com uma programação ou em resposta a um evento. Por exemplo, execute um comando de teste, peça a um agente que examine as falhas e aguarde aprovação antes de continuar. O histórico de execuções mostra o dispositivo, as tentativas e o resultado de cada etapa.

[Abrir o SandFlow](https://console.delino.io/products/sandflow)

### DeliDev

Use um único aplicativo nativo para computador para continuar uma conversa do SandCrew, responder a uma solicitação de permissão, aprovar uma etapa do SandFlow, consultar as tarefas na fila do SandRun ou controlar um sandbox do OwnSand. Ele também pode executar, por meio do BYOA, agentes de programação instalados no seu computador. Abra o mesmo produto e a mesma organização no Delino Console quando precisar da interface web. As versões para dispositivos móveis estão em testes internos.

[Baixar o DeliDev para Linux, macOS ou Windows](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)

### Delino CLI

Os binários distribuídos da CLI não incluem uma configuração integrada do Logto; portanto, `delino login` exige suas próprias configurações do Logto para a CLI. Use uma chave de API diferente para cada serviço:

- Crie uma chave de API pessoal ou de organização do OwnSand (`OWNSAND_API_KEY`) no Delino Console para listar dispositivos e gerenciar sandboxes com `delino ownsand` (e crie uma `SANDRUN_API_KEY` pessoal no Console para sessões de desenvolvimento do SandRun).
- Use `delino sandcrew` (`SANDCREW_API_KEY`) para gerenciar sessões de agentes de programação e `delino sandflow` (`SANDFLOW_API_KEY`) para gerenciar fluxos de trabalho com chaves criadas por meio de uma sessão configurada do `delino login`. Sem essa configuração, use o SandCrew e o SandFlow no [Delino Console](https://console.delino.io).
- Use `delino mcp` para executar o servidor MCP compartilhado entre os serviços configurados. Consulte as tarefas do GitHub Actions do SandRun no [Delino Console](https://console.delino.io/products/sandrun).

[Instalar a Delino CLI](https://docs.delino.io/guide/getting-started/downloads) · [Configurar chaves de API](https://docs.delino.io/guide/getting-started/downloads#access)

### BYOA by Delino

Integre agentes de programação como OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI e OpenCode a aplicativos para desktop desenvolvidos com Tauri. Cada usuário executa o agente com seu próprio login e plano por meio do comando `byoa`, do plugin para Tauri e dos componentes React.

[Ler o guia do BYOA](https://docs.delino.io/guide/byoa)

## Como os produtos funcionam em conjunto

No [Delino Console](https://console.delino.io), escolha uma organização e alterne entre produtos sem sair dela. Os links dos produtos nesta página abrem sua organização pessoal. Para trabalhar com uma equipe, primeiro selecione a equipe no Console e abra o produto por lá. Os proprietários concedem acesso a cada produto separadamente.

- O **Delino Gateway** funciona de forma independente. Um gateway com hospedagem própria não exige uma conta Delino.
- O **OwnSand** funciona de forma independente com sua conta Delino, uma organização, uma conta de faturamento e pelo menos um dispositivo registrado.
- O **SandRun** usa o OwnSand como base para agendar tarefas de CI do GitHub Actions a partir de uma fila com prioridades nas mesmas máquinas.
- O **SandCrew** executa sessões de agentes de programação diretamente em sandboxes do OwnSand ou em perfis legados de executor do SandRun quando configurados. Um administrador seleciona quais perfis a equipe pode usar.
- O **SandFlow** executa comandos de sandbox no OwnSand ou no SandRun e envia tarefas de agentes ao SandCrew. Abra a sessão vinculada a uma execução para ver o que o agente fez.
- O **DeliDev** e a **Delino CLI** são clientes. Você não precisa registrar o computador que usa para se conectar a um sandbox.
- O **BYOA by Delino** funciona de forma independente e não exige uma conta Delino.

[Configurar uma organização e o faturamento](https://docs.delino.io/guide/getting-started) · [Gerenciar sua conta](https://accounts.delino.io)

## Licenciamento

Todo o código-fonte está em [delinoio/mono](https://github.com/delinoio/mono).

| Componente                                                                                      | Licença                                    |
| ----------------------------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway com hospedagem própria, DeliDev, Delino CLI, SDKs, BYOA e consoles web           | Licença Apache 2.0                         |
| Planos de controle hospedados, agente de dispositivo e auxiliar do sistema convidado do OwnSand | Functional Source License (`FSL-1.1-ALv2`) |

Cada versão lançada sob a licença `FSL-1.1-ALv2` passa a usar a Licença Apache 2.0 dois anos após o lançamento.

Procura um assistente pessoal de IA para anotações, links e monitoramento no dia a dia? [Conheça o Lino](/pt-BR/lino) ou consulte [Privacidade e hardware](/pt-BR/privacy) para saber onde os dados ficam armazenados.

Precisa relatar um problema ou pedir ajuda? Envie um e-mail para [support@delino.io](mailto:support@delino.io).
