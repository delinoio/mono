# Trabalhar no DeliDev

A barra lateral contém **Caixa de entrada**, **Sessões**, **Fluxos de trabalho**, **Computação**, **Ambientes**, **Administração**, **Conta e faturamento** e **Configurações**. Pressione `⌘K` ou `Ctrl+K` para pesquisar uma tela ou uma organização.

## Cuidar da caixa de entrada

A **Caixa de entrada** reúne o que precisa da sua atenção na organização selecionada:

- Sessões do SandCrew que precisam da sua intervenção, estão em processo de pausa ou já foram pausadas. Abra uma sessão para responder ou retome uma sessão pausada.
- Etapas de aprovação do SandFlow. Selecione **Aprovar** ou **Rejeitar**.
- Solicitações do SandRun com falha ou expiradas.
- Convites de organizações. Cole o ID ou o link do convite para aceitá-lo.

## Responder a um agente

A seção **Sessões** mostra apenas as suas sessões. Selecione **Nova sessão**, escolha o Claude Code ou o OpenAI Codex, um perfil de executor permitido e as permissões e insira a primeira mensagem. **Aprovar automaticamente** vem selecionado. Escolha **Pedir aprovação antes de executar ferramentas** para responder você mesmo a cada solicitação de permissão. Antes, [verifique o que o sandbox pode ler](/pt-BR/guide/sandcrew/secrets). Se não houver nenhum perfil de executor, consulte o [guia de configuração do SandCrew](/pt-BR/guide/sandcrew/setup).

Abra uma sessão para ler mensagens, verificar chamadas de ferramentas e alterações em arquivos e responder a solicitações de permissão pendentes. Envie uma mensagem ou uma decisão para [retomar uma sessão pausada](/pt-BR/guide/sandcrew/sessions). A opção **Parar** também funciona enquanto um agente aguarda permissão.

## Executar um agente local {#local-agents}

O aplicativo para desktop pode executar um agente de programação instalado no seu computador, com o login do próprio agente. Você não precisa entrar no Delino. Abra **Sessões** e selecione **Agentes locais** ou selecione **Usar agentes locais sem entrar** na tela de login. Adicione uma pasta permitida, escolha um [agente compatível com o BYOA](/pt-BR/guide/byoa/agents), insira a tarefa e selecione **Executar localmente**. Responda no aplicativo às solicitações de permissão do agente.

## Verificar uma execução

Abra **Computação** para ver as solicitações do SandRun, inclusive as encerradas. Para cancelar uma solicitação na fila, selecione **Cancelar solicitação** e confirme. Isso impede que o SandRun atribua um executor à solicitação. No caso de um trabalho do GitHub Actions, cancele o trabalho também no GitHub. Consulte [Gerenciar a fila](/pt-BR/guide/sandrun/queue). Em **Computação**, você também gerencia sessões de desenvolvimento, perfis de executor, integrações e chaves de API.

## Gerenciar um sandbox

Abra **Ambientes** para gerenciar dispositivos, [sandboxes do OwnSand](/pt-BR/guide/ownsand/sandboxes), snapshots, modelos, tokens de registro e chaves de API. Você pode pausar um sandbox em execução ou retomar um sandbox pausado. Gerencie as sessões de programação em **Sessões**, não na lista de sandboxes.

## Executar um fluxo de trabalho

Abra **Fluxos de trabalho** para criar e executar [fluxos de trabalho do SandFlow](/pt-BR/guide/sandflow), acompanhar as etapas de cada execução, aprovar ou rejeitar uma etapa pendente e adicionar entradas à memória do fluxo.

## Gerenciar sua equipe e o faturamento

Em **Administração**, você gerencia membros, convites, configurações da equipe, credenciais e segredos do SandCrew e a política do SandCrew. Somente o proprietário pode alterar o [acesso aos produtos](/pt-BR/guide/getting-started/console). O DeliDev não envia convites por e-mail: copie o ID do convite e envie-o ao seu colega. Em **Conta e faturamento**, você gerencia seu perfil e as [contas de faturamento](/pt-BR/guide/accounts-billing), incluindo a assinatura, as recargas e as faturas.

## Encontrar uma tela ou organização que não aparece

Se faltar uma tela na barra lateral, você não pode usar esse produto na organização selecionada. Troque de organização ou peça ao proprietário a [concessão de acesso ao produto](/pt-BR/guide/getting-started/console). Se faltar uma organização, verifique com qual conta você entrou.
