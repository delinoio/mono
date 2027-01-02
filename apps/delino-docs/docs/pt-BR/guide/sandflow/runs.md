# Inspecionar e recuperar execuções

Abra **Execuções**, selecione a execução e expanda a etapa afetada em **Linha do tempo**. Compare as tentativas, os horários, os dispositivos, os erros e os resultados. Verifique as etapas paralelas e as subetapas relacionadas. A opção **Abrir conversa** abre a sessão do SandCrew na organização usada naquela tentativa.

## Aguardando entrada ou capacidade

Verifique o próximo horário de ativação de um temporizador ou de uma consulta periódica pendente. Se houver trabalho na fila, verifique a [capacidade dos executores](/pt-BR/guide/sandrun/queue). Se houver uma solicitação de aprovação, analise a mensagem e aprove ou rejeite a solicitação. No caso de um evento, selecione a etapa exata que está aguardando o evento e use **Enviar evento** com um JSON válido. Uma execução em estado terminal não aceita mais entradas.

## Uma etapa foi pausada

1. Verifique o erro e as saídas capturadas. Um código de saída diferente de zero, um tempo limite excedido, a ausência de saída ou uma saída superior a 512 KiB podem causar a falha de um comando. A saída de um agente também tem um limite de 512 KiB. Se o script não iniciar, verifique o SJE na imagem do Linux.
2. Verifique se uma ação externa já ocorreu. Se for seguro repeti-la, selecione **Tentar novamente** na etapa pausada. As etapas paralelas concluídas com sucesso não são repetidas.
3. Se a ação foi bem-sucedida, selecione **Fornecer resultado** em vez de tentar novamente. Forneça o resultado verificado em JSON, com até 64 KiB. Por exemplo, um comando executado com sucesso pode retornar `{"exitCode":0,"stdout":"Linux","stderr":""}`. Para um agente, o campo `text` não pode estar vazio e o campo `sessionId` deve estar vazio. O histórico mantém o registro da falha e marca a nova tentativa como manual.

Você não pode inserir uma decisão de um gerenciador ou de um script. Se a [reprodução](/pt-BR/guide/sandflow/typescript) falhar porque o código não é determinístico, corrija o fluxo de trabalho e inicie uma nova execução. As edições não alteram a definição de uma execução em andamento. A opção **Cancelar execução** impede o envio de novas tarefas, mas não interrompe as já enviadas nem desfaz os efeitos externos.

## Obter ajuda

Se o problema persistir, envie um e-mail para [support@delino.io](mailto:support@delino.io). Inclua os IDs do fluxo de trabalho e da execução, a etapa que falhou e a mensagem de erro. Não inclua credenciais, segredos nem entradas privadas do fluxo de trabalho. Consulte [Obtenha ajuda](/pt-BR/guide/getting-started#get-help) para ver as orientações gerais.
