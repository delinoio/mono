# Vínculo com o OwnSand

Uma organização do SandRun executa suas tarefas nos dispositivos de uma única organização do OwnSand. O vínculo com o OwnSand conecta as duas organizações por meio de uma chave de API do OwnSand.

Uma organização do OwnSand só pode se vincular a uma organização do SandRun. As duas organizações têm membros separados, portanto um membro do SandRun não precisa ter uma conta no OwnSand.

## Antes de começar

- Você precisa ser proprietário ou administrador da organização do SandRun.
- Você precisa de uma organização do OwnSand com pelo menos um dispositivo e uma conta de faturamento. O [guia de início rápido do OwnSand](/pt-BR/guide/ownsand/quickstart) explica como configurar ambos.
- Um proprietário ou administrador da organização do OwnSand precisa criar a chave de API. Todas as chaves de API de uma organização do OwnSand têm as mesmas permissões, portanto não há permissões a selecionar.

Crie uma chave exclusiva para o SandRun. Assim, você poderá revogá-la sem afetar outros programas.

## Criar o vínculo

1. No [console do OwnSand](https://ownsand.delino.io), abra **Chaves de API** e selecione **Criar chave de API**. Copie a chave.
2. Copie o ID da organização do OwnSand. É o UUID que aparece no endereço do console do OwnSand depois de `/orgs/`.
3. No [console do SandRun](https://sandrun.delino.io), abra **Integrações** e selecione **Vincular OwnSand**.
4. Insira o **ID da organização OwnSand** e a **Chave de API do OwnSand** e selecione **Vincular**.

Primeiro, o SandRun testa a chave com uma chamada ao OwnSand. Se o OwnSand rejeitar a chave ou se ela pertencer a outra organização, o SandRun exibirá o erro e não salvará nada.

Quando o vínculo fica **Ativo**, o SandRun inicia os executores das solicitações em espera e a página **Visão geral** exibe os dispositivos.

## Estados do vínculo

| Estado       | Significado                                                                                                   |
| ------------ | ------------------------------------------------------------------------------------------------------------- |
| **Ativo**    | O SandRun pode criar sandboxes.                                                                               |
| **Inválido** | O OwnSand rejeitou a chave salva, por exemplo, porque alguém a revogou. O SandRun não inicia nenhum executor. |

Quando o vínculo está **Inválido**, todas as páginas exibem a mensagem **O despacho de solicitações foi interrompido**. As solicitações novas e as que já estavam em espera permanecem na fila até atingir o tempo máximo de espera. Substitua a chave para continuar.

## Substituir a chave de API

Substitua a chave se ela tiver sido revogada, quando alguém que a conhecia sair da organização ou periodicamente.

1. Crie uma nova chave no console do OwnSand.
2. No console do SandRun, abra **Integrações** e selecione **Substituir chave de API**. Insira a nova chave e selecione **Substituir chave**.
3. Verifique se o vínculo está **Ativo**.
4. Revogue a chave antiga no console do OwnSand.

Siga as etapas nessa ordem. As tarefas em execução continuam normalmente quando você substitui a chave. Se você revogar a chave antiga primeiro, os comandos e as transferências de arquivos das sessões de desenvolvimento falharão até que você insira a nova chave.

Não é possível alterar a organização do OwnSand associada ao vínculo dessa forma. Para usar outra organização do OwnSand, remova o vínculo e crie um novo.

## Remover o vínculo

**Aviso:** Esta ação interrompe todas as tarefas da organização. O SandRun encerra todas as solicitações na fila, em inicialização e em execução e exclui todos os executores e a chave de API salva.

1. Abra **Integrações** e selecione **Remover vínculo**. Confirme a ação.
2. No console do OwnSand, revogue a chave de API que o SandRun usava.

O SandRun exclui os sandboxes antes de remover o vínculo. Se um dispositivo estiver offline, a remoção poderá falhar com uma mensagem informando que a exclusão está pendente. Tente novamente quando o dispositivo voltar a ficar online.

Seus perfis de executor, instalações do GitHub e integrações de agentes são mantidos. Os perfis que usam um modelo mantêm o ID do modelo da organização anterior do OwnSand. Por isso, altere esses perfis antes de usar um novo vínculo.

## Como o SandRun usa os dispositivos

- O OwnSand seleciona o dispositivo para cada executor. O SandRun não pode selecionar um dispositivo pelo nome.
- O SandRun contabiliza os recursos de todos os sandboxes da organização do OwnSand, inclusive os criados por pessoas ou outros programas. O SandRun nunca exclui sandboxes que não criou.
- Você pode alterar os limites dos dispositivos e o overcommit de vCPU no console do OwnSand. O SandRun exibe essas configurações em **Pool de dispositivos** na página **Visão geral**.
- Os sandboxes dos executores têm os rótulos `sandrun.organization-id`, `sandrun.runner-id` e `sandrun.runner-profile-id` no OwnSand.

**Aviso:** Os membros da organização do OwnSand podem executar comandos em qualquer sandbox, inclusive nos sandboxes dos executores do SandRun. Conceda acesso ao OwnSand somente a pessoas autorizadas a ver todas as tarefas.

## Próximas etapas

- [Imagens de executor](/pt-BR/guide/sandrun/images)
- [Perfis de executor](/pt-BR/guide/sandrun/profiles)
