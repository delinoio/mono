# Solução de problemas do SandCrew

## Nenhum perfil de executor disponível

Verifique a organização e peça ao proprietário ou ao administrador do SandCrew que [autorize um perfil elegível](/pt-BR/guide/sandcrew/setup). Se o perfil aparecer como ausente, remova-o da lista de perfis permitidos e selecione um perfil existente. Se a opção que você escolheu desapareceu enquanto você editava o formulário, selecione outra antes de iniciar.

## O agente não consegue iniciar

- **Credencial ausente:** Verifique o fornecedor selecionado em **Configurações**. Uma credencial pessoal tem prioridade sobre uma credencial compartilhada que esteja funcionando. Substitua a credencial expirada ou exclua-a para usar a compartilhada.
- **As opções do agente não foram carregadas:** Tente fazer a consulta novamente ou inicie com as configurações padrão do fornecedor.
- **Limite de sessões atingido** (`resource_exhausted`): Salve o trabalho que precisa manter, exclua uma sessão que não esteja em uso ou peça a um administrador que revise o limite.
- **Sem resposta após iniciar:** Verifique primeiro **Minhas sessões**. Tente novamente com os mesmos valores no mesmo formulário. Alterar os campos pode criar outra sessão.

## A sessão não avança

**Na fila** significa que a sessão está aguardando um dispositivo compatível. Peça à equipe que verifique a capacidade e os [limites da fila do perfil](/pt-BR/guide/sandrun/queue). Se o tempo de espera inicial se esgotar, inicie uma nova sessão. Se o tempo de espera para retomar a sessão se esgotar, ela permanecerá pausada. Selecione **Tentar retomar novamente** quando houver capacidade disponível no dispositivo original.

O estado **Desconectada** significa que o dispositivo está temporariamente offline. Aguarde até que ele se reconecte. Se o SandCrew informar que o dispositivo foi perdido ou que houve uma falha na restauração, a sessão foi encerrada. [Inicie uma nova sessão a partir da transcrição](/pt-BR/guide/sandcrew/sessions) e recupere seus arquivos do local onde você os salvou.

## Obter ajuda

Se o problema persistir, envie um e-mail para [support@delino.io](mailto:support@delino.io). Inclua o ID da sessão, a mensagem de erro e as etapas que levaram ao problema. Não inclua credenciais, segredos nem prompts. Consulte [Obtenha ajuda](/pt-BR/guide/getting-started#get-help) para ver as orientações gerais.
