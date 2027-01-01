# Gatilhos e memória

## Escolha quando iniciar

Edite um fluxo de trabalho e confira a organização, o perfil do Linux e o agente. Deixe os dois campos de gatilho em branco para permitir apenas inicializações manuais. Mesmo com os gatilhos ativados, você ainda pode iniciar uma execução manualmente.

- **Intervalo em segundos:** Insira um intervalo de 60 a 31.536.000 segundos (365 dias). Após um atraso, o agendador agrupa os intervalos perdidos em uma única inicialização agendada. Se alguma execução do fluxo de trabalho estiver em andamento, aguardando dados de entrada ou aprovação, ou em pausa, o agendador registra que a inicialização foi ignorada e verifica novamente no próximo intervalo. As inicializações manuais e por evento continuam disponíveis enquanto uma execução anterior não tiver terminado.
- **Evento de início:** Informe um nome. Uma solicitação autenticada de `StartRun` deve corresponder a esse nome. Dê a cada entrega um ID de solicitação próprio, um UUID v7 em minúsculas, e reutilize-o ao tentar novamente a mesma entrega. Isso inicia uma execução. Já a opção **Enviar evento** na [linha do tempo](/pt-BR/guide/sandflow/runs) responde a uma etapa de uma execução existente.

Um agendamento não concede permissão para executar comandos. O gerenciador de um objetivo tem acesso somente para leitura e pede autorização antes de enviar comandos ou acionar agentes, a menos que você habilite explicitamente a delegação sem supervisão. Antes disso, revise as restrições e as permissões do trabalho delegado. No caso de um script, adicione [chamadas de aprovação](/pt-BR/guide/sandflow/typescript) sempre que precisar de uma decisão.

## Mantenha o contexto entre execuções

Abra **Memória** e salve uma nota em Markdown, por exemplo, com a data do último relatório. Não inclua segredos. Somente os fluxos de trabalho com objetivo recebem a nota; os fluxos em TypeScript não a recebem. Cada execução começa com uma cópia da definição e da memória. As alterações feitas nelas afetam as execuções futuras. O gerenciador do objetivo lê a nota e pode substituí-la ao concluir a execução, desde que a revisão não tenha mudado.

Pesquise no **Histórico de revisões** para encontrar um valor anterior. Se alguém tiver alterado a revisão em outra aba, copie suas alterações locais antes de descartar o rascunho e reaplique-as ao novo texto. Selecionar **Excluir memória** remove todas as revisões. Não é possível salvar um documento vazio. As execuções existentes mantêm seus registros.

Os nomes dos fluxos de trabalho e dos gatilhos podem ter até 200 bytes em UTF-8 cada. O limite para o código-fonte é de 128 KiB e para as restrições, de 16 KiB. Cada entrada JSON e cada documento de memória podem ter até 64 KiB. O limite para pesquisas de revisões é de 512 bytes.
