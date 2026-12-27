# Trabalhar no DeliDev

## Responder a um agente

A **Caixa de entrada** lista as sessões do SandCrew que precisam da sua intervenção, estão em processo de pausa ou já foram pausadas. Abra uma sessão para ler mensagens, verificar chamadas de ferramentas e alterações em arquivos e responder a solicitações de permissão pendentes. Envie uma mensagem ou uma decisão para [retomar uma sessão pausada](/pt-BR/guide/sandcrew/sessions). A opção **Parar** também funciona enquanto um agente aguarda permissão.

A seção **Sessões** mostra apenas as suas sessões. Selecione **Nova sessão**, escolha o Claude Code ou o OpenAI Codex e um perfil permitido e insira a primeira mensagem. O DeliDev inicia as sessões com aprovação automática. Antes, [verifique o que o sandbox pode ler](/pt-BR/guide/sandcrew/secrets). Se não houver nenhum perfil, consulte o [guia de configuração do SandCrew](/pt-BR/guide/sandcrew/setup).

## Verificar uma execução

Abra **Execuções** para ver as solicitações do SandRun, inclusive as encerradas. Para cancelar uma solicitação na fila, selecione-a e confirme o cancelamento. Isso impede que o SandRun atribua um executor à solicitação. No caso de um trabalho do GitHub Actions, cancele o trabalho também no GitHub. Consulte [Gerenciar a fila](/pt-BR/guide/sandrun/queue).

## Gerenciar um sandbox

Abra **Ambientes** para verificar os dispositivos e os [sandboxes do OwnSand](/pt-BR/guide/ownsand/sandboxes). Selecione um sandbox em execução para pausá-lo ou um sandbox pausado para retomá-lo. Gerencie as sessões de programação em **Sessões**, não na lista de sandboxes.

## Encontrar uma organização que não aparece

Verifique a conta e solicite ao proprietário a [concessão de acesso ao produto](/pt-BR/guide/getting-started/console) correspondente a essa visualização. Ao abrir o Delino Console pelo espaço de trabalho, você acessa a organização selecionada. Se nenhuma organização estiver selecionada, o link do produto abrirá sua organização pessoal. Verifique a conta usada no navegador se aparecer outra equipe.
