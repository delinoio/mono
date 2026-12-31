# Gerenciar sessões

Abra **Sessões** → **Minhas sessões** e selecione um rótulo. A opção **Todas as sessões** também mostra os rótulos, proprietários, fornecedores, estados e horários das sessões de outros membros. Só você pode ler sua transcrição e controlar sua sessão, mesmo que outro membro seja administrador.

## Supervisionar um turno

Nas opções do chat, altere **Permissões** de **Aprovar automaticamente** para **Pedir aprovação antes de executar ferramentas** para revisar as próximas solicitações. Confira a ação proposta e escolha uma das respostas oferecidas pelo agente. A transcrição também registra as aprovações automáticas. Uma solicitação de confirmação não é uma barreira de segurança: o sandbox limita o que o código pode acessar.

Use os controles de modelo e modo do agente quando estiverem disponíveis. Uma sessão somente leitura tem uma política fixa e não oferece opções de permissão ou modo. **Parar** interrompe o turno, não a sessão. Essa ação não desfaz as alterações já realizadas.

Para receber notificações do navegador, ative-as em **Configurações** e conceda a permissão ao navegador. Essa escolha vale para sua conta em todas as organizações nesse navegador. Repita o procedimento em cada navegador que você usa.

## Retomar uma sessão pausada

Após o [intervalo para pausa](/pt-BR/guide/sandcrew/setup), uma sessão que aguarda sua próxima mensagem ou uma decisão sobre uma permissão é pausada. Ela continua ocupando espaço em disco. Um dispositivo que salva o estado da memória em disco libera recursos de CPU e memória. Os demais dispositivos mantêm a máquina pausada na memória.

Envie uma mensagem ou responda à solicitação pendente. Se a pausa ainda estiver em andamento, o SandCrew salva sua entrada e solicita a retomada após a pausa. **Retomada na fila** significa que é preciso haver capacidade disponível no dispositivo original. Não é necessário enviar a mensagem novamente.

## Salvar o trabalho ou recomeçar

Uma sessão não tem duração máxima fixa, mas sessões pausadas podem expirar. Salve os arquivos fora do sandbox antes do horário de exclusão. Quando o período de retenção expira, o SandCrew remove o sandbox e encerra a sessão.

Uma sessão encerrada mantém a transcrição. Selecione **Iniciar nova sessão a partir da transcrição** e descreva o que fazer a seguir. O novo espaço de trabalho contém o arquivo `.sandcrew/previous-session.md` com mensagens, planos, títulos das ferramentas, alterações e registros de permissões, mas não inclui os arquivos originais nem a saída bruta das ferramentas. Faça novamente o checkout do trabalho salvo.

**Excluir sessão** remove permanentemente a sessão e a transcrição. Não use essa opção para pausar o trabalho.
