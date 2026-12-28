# Credenciais e segredos

Uma credencial de fornecedor permite que o agente use um modelo. Os segredos de sessão são variáveis de ambiente opcionais para outros serviços. Não use nenhum desses recursos para armazenar valores que o código no sandbox não deva ler.

## Escolher uma credencial de fornecedor

Na organização correta, abra **Configurações** → **Suas credenciais de fornecedores**. Selecione **Configurar** para o fornecedor, escolha o tipo e salve o valor.

- **Claude Code:** forneça uma chave de API ou o token gerado por `claude setup-token`.
- **OpenAI Codex:** forneça uma chave de API ou escolha um arquivo `auth.json`. O arquivo deve conter um objeto JSON de no máximo 64 KiB. Um JSON válido não garante que o fornecedor aceite o login.

Sua credencial tem prioridade sobre a credencial da organização para esse fornecedor. Se você excluir a sua, as novas sessões usarão a credencial compartilhada, desde que ela possa ser usada. Os proprietários e administradores do SandCrew podem definir uma credencial por fornecedor em **Configurações da organização**. Só compartilhe uma credencial se você confiar em todos os membros que podem usá-la.

Para o OpenAI Codex, a organização pode compartilhar uma chave de API. Você pode usar um arquivo de login `auth.json` em **Suas credenciais de fornecedores**. Se a organização compartilhava um arquivo `auth.json` anteriormente, adicione sua própria credencial do Codex antes de iniciar uma nova sessão. Os proprietários e administradores do SandCrew podem excluir o arquivo antigo em **Configurações da organização** ou substituí-lo por uma chave de API. As sessões já iniciadas mantêm o arquivo que receberam.

O SandCrew não volta a exibir os valores salvos. Use **Substituir** para alterar um valor. Alterar uma credencial de fornecedor não revoga a credencial que uma sessão em andamento recebeu. Em caso de vazamento, revogue a credencial junto ao fornecedor e substitua-a antes de iniciar uma nova sessão.

## Passar um segredo para uma única sessão

1. Em **Configurações** → **Segredos da sessão**, selecione **Adicionar segredo**. Escolha um nome como `PROJECT_READ_TOKEN` e cole um valor de curta duração que conceda apenas o acesso necessário para a tarefa.
2. Em **Nova sessão**, selecione o segredo. Por padrão, nenhum segredo é selecionado. No prompt, faça referência à variável pelo nome. Não cole o valor no chat nem peça ao agente que o exiba.
3. Ao terminar, revogue o valor na origem. Exclua o segredo salvo se não precisar mais dele. Se for necessário reiniciar o processo do agente ao retomar a sessão, ele receberá os valores atuais dos segredos selecionados e ignorará os que foram excluídos.

Você pode salvar 100 segredos por organização para uso próprio. Os nomes devem ser únicos e conter de 1 a 128 caracteres ASCII, entre letras, dígitos e sublinhados. Não comece o nome com um dígito ou com `SANDCREW_` nem use uma variável reservada do agente. Cada valor pode ter até 32 KiB e não pode conter o caractere NUL. Os nomes e valores selecionados podem somar até 192 KiB. Se a solicitação completa de inicialização exceder 256 KiB, selecione menos segredos ou segredos menores.
