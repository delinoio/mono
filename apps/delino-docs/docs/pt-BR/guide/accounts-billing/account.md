# Conta Delino

Uma conta Delino identifica você no [Delino Console](https://console.delino.io) e no [Delino Accounts](https://accounts.delino.io).

## Criar uma conta

1. Abra o [Delino Console](https://console.delino.io) e selecione **Entrar com Delino**.
2. Na página de login, crie uma conta. Você pode usar uma conta do Google ou inserir um nome de usuário, uma senha e um endereço de e-mail.
3. Se você inseriu um endereço de e-mail, confirme-o com o código que receber.

Quando a conta estiver pronta, você volta ao console.

Seu endereço de e-mail é importante para o faturamento. Os convites para uma conta de faturamento funcionam apenas com o endereço de e-mail principal da sua conta, e os e-mails de faturamento são enviados para esse endereço.

## Entrar

Entre no [Delino Console](https://console.delino.io). Sua organização pessoal é criada automaticamente.

Use um destes métodos:

- Seu nome de usuário ou endereço de e-mail e sua senha.
- Seu endereço de e-mail e um código enviado pela página de login.
- Google.
- Uma chave de acesso que você adicionou à sua conta.

A página de login também pode solicitar que você configure um segundo fator de autenticação: um aplicativo autenticador, uma chave de acesso ou códigos de recuperação.

Se você esqueceu sua senha, entre com seu endereço de e-mail e um código. Não é possível redefinir a senha na página de login. Depois de entrar, você pode definir uma nova senha na página **Segurança** do [Delino Accounts](https://accounts.delino.io).

## Sair

Selecione **Sair** na parte superior da página. No Delino Console, em um celular ou em uma janela estreita, abra primeiro o menu **Conta e idioma**. Se a página informar que o encerramento da sessão compartilhada não foi iniciado, selecione **Tentar sair novamente**. Até que a saída seja concluída, sua sessão da Delino poderá permanecer ativa no navegador.

## Alterar o idioma

O Delino Console e o Delino Accounts têm um menu **Idioma** na parte superior da página. No Delino Console, em um celular ou em uma janela estreita, o menu fica dentro de **Conta e idioma** depois do login. Os idiomas disponíveis são inglês, coreano, japonês, chinês simplificado, espanhol, francês, alemão e português do Brasil.

- Inicialmente, o Delino Console e o Delino Accounts usam o idioma do seu navegador, se estiver disponível. Caso contrário, usam o inglês.
- O navegador armazena sua seleção separadamente para o Delino Console e para o Delino Accounts. Ela não é aplicada a outros navegadores ou dispositivos.
- No Delino Accounts, você também pode salvar um idioma na sua conta na página **Preferências**.
- A página de pagamento da Polar abre no idioma que você usa no Delino Accounts. A Polar não oferece suporte a chinês simplificado, portanto, nesse idioma, a página de pagamento aparece em inglês.
- Os e-mails sobre convites e faturamento são sempre enviados em inglês. Algumas mensagens de erro do servidor também estão em inglês.

Os valores e as datas seguem o formato do idioma selecionado. Insira os créditos em múltiplos de 10, por exemplo `25000` ou `25,000`.

## Gerenciar sua conta {#manage-account}

Selecione **Gerenciar conta** na página inicial do [Delino Accounts](https://accounts.delino.io). O grupo **Conta** na barra lateral tem estas páginas:

| Página                | O que você pode fazer                                                                                       |
| --------------------- | ----------------------------------------------------------------------------------------------------------- |
| **Perfil**            | Alterar seu nome de exibição, nome de usuário e foto. Para mudar de endereço, selecione **Alterar e-mail**. |
| **Segurança**         | Gerenciar chaves de acesso, senha, app autenticador e códigos de recuperação.                               |
| **Sessões**           | Encerrar a sessão em outros dispositivos e revogar o acesso de aplicativos autorizados.                     |
| **Contas conectadas** | Conectar ou desconectar os provedores com os quais você pode entrar.                                        |
| **Preferências**      | Definir idioma, fuso horário, tema de cores e notificações por e-mail.                                      |
| **Zona de perigo**    | Exportar os dados da conta ou excluir a conta.                                                              |

Algumas dessas tarefas abrem as configurações de acesso da Delino, que podem pedir que você verifique sua identidade novamente.

## Exportar seus dados ou excluir sua conta {#delete-account}

Para exportar seus dados, abra **Zona de perigo** e selecione **Solicitar exportação de dados**. A Delino envia seu perfil, suas preferências e suas participações em contas de faturamento em formato JSON para o seu e-mail principal. Você pode solicitar até três exportações em 24 horas.

Antes de excluir sua conta, faça o seguinte:

- Transfira ou exclua cada conta de faturamento da qual você é o proprietário. Consulte [Membros e funções](/pt-BR/guide/accounts-billing/members#transfer).
- Transfira ou exclua cada organização de equipe da qual você é o proprietário no [Delino Console](https://console.delino.io), em **Configurações** → **Membros**.
- Se o SandRun, o SandFlow e o Gateway Cloud estiverem vinculados à sua organização pessoal, desvincule-os. Na conta de faturamento, abra **Organizações**, insira o slug da sua organização pessoal e selecione **Desvincular serviços**. Se você não puder gerenciar essa conta de faturamento, peça ao proprietário ou a um administrador que faça isso.

Depois, em **Zona de perigo**, selecione **Excluir conta**, digite `DELETE` e confirme.

**Aviso:** A exclusão não pode ser desfeita. Ela remove seu perfil, preferências, chaves de acesso, sessões e organização pessoal, e encerra sua participação em equipes e contas de faturamento compartilhadas.

## Sair de uma conta de faturamento ou gerenciar uma equipe

- **Sair de uma conta de faturamento:** consulte [Membros e funções](/pt-BR/guide/accounts-billing/members#leave).
- **Excluir uma conta de faturamento:** consulte [Membros e funções](/pt-BR/guide/accounts-billing/members#delete).
- **Gerenciar os membros da equipe:** no [Delino Console](https://console.delino.io), abra **Configurações** → **Membros**. Somente o proprietário pode nomear administradores ou transferir a propriedade. Um administrador pode remover membros comuns.

## Dados no Delino Accounts

- Os membros de uma conta de faturamento veem seu nome de exibição, sua função e a data em que você entrou na conta. Se sua conta não tiver um nome de exibição, eles verão seu ID de usuário.
- Você insere os dados de pagamento apenas na página de pagamento da Polar. A Delino não recebe os números dos cartões.
- A Delino mantém os registros de uso, o extrato, os registros de crédito e os eventos de auditoria de faturamento por 7 anos, mesmo após a exclusão de uma conta de faturamento ou de uma organização.

## Próximas etapas

- [Configurar o faturamento](/pt-BR/guide/accounts-billing#set-up-billing).
- [Membros e funções](/pt-BR/guide/accounts-billing/members) explica como aceitar um convite.
