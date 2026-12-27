# SandCrew

O SandCrew executa o Claude Code ou o OpenAI Codex em um sandbox em um dos dispositivos da sua organização. Você envia mensagens, revisa alterações em arquivos e responde ao agente pelo navegador ou pelo [DeliDev](/pt-BR/guide/delidev). Não é necessário manter o navegador aberto.

## Experimente uma sessão

1. Abra o [SandCrew](https://console.delino.io/products/sandcrew) para uso pessoal. Para trabalhar em equipe, selecione primeiro a organização no [Delino Console](https://console.delino.io). Se esta for a primeira sessão, [prepare um executor e uma credencial do fornecedor](/pt-BR/guide/sandcrew/setup).
2. Selecione **Nova sessão**, escolha o agente e confira o perfil do executor. Dê à sessão um rótulo que a equipe possa ver. Escolha um modelo ou modo se o agente oferecer essa opção.
3. Deixe **Segredos da sessão** em branco. Como primeira mensagem, experimente enviar “Crie um arquivo chamado greeting.txt com o conteúdo Hello e depois me mostre a alteração.” Inicie a sessão.
4. Aguarde a inicialização do executor. Revise as chamadas de ferramentas e a alteração no arquivo no chat. Peça uma revisão ou selecione **Parar** para interromper um turno.

**Novas sessões aprovam automaticamente as solicitações de uso de ferramentas.** Use um espaço de trabalho descartável. O código executado nele pode ler a credencial do fornecedor e todos os segredos selecionados. Consulte [Credenciais e segredos](/pt-BR/guide/sandcrew/secrets) antes de dar a um agente acesso a outro serviço.

O espaço de trabalho começa vazio. O SandCrew não faz o checkout de um repositório nem abre uma pull request para você. Informe ao agente de qual repositório fazer o checkout e onde salvar o trabalho fora do sandbox antes de encerrar a sessão.

- [Gerencie sessões](/pt-BR/guide/sandcrew/sessions) para alterar permissões, retomar o trabalho ou reutilizar uma transcrição.
- [Solucione problemas de uma sessão](/pt-BR/guide/sandcrew/troubleshooting) se não for possível iniciá-la ou retomá-la.
- [Use o SandFlow](/pt-BR/guide/sandflow) para combinar o trabalho do agente com comandos e decisões.
