# Configurar um computador

Use **Meu computador** no macOS ou no Windows para executar tarefas, com ou sem chat. Escolha **Apenas conversar** se você não puder executar uma máquina virtual Linux ou se este computador já pertencer a outra organização. Essa opção não interfere no serviço do OwnSand já instalado nem nos trabalhos que ele executa. O aplicativo para Linux não tem **Meu computador**. Ele oferece chat, memórias, tarefas e resumos, mas não configura um computador.

## Preparar a organização

1. Entre no [Delino Console](https://console.delino.io). Escolha a organização cujos dispositivos devem executar os trabalhos. Outros membros do OwnSand também podem usar essa capacidade.
2. Verifique se você tem acesso ao OwnSand, ao SandRun e ao SandCrew nessa organização. O SandRun [usa os dispositivos do OwnSand da organização](/pt-BR/guide/sandrun/ownsand-link), portanto não é preciso conectar os dois. A configuração não cria uma equipe.
3. Peça ao proprietário que [vincule a conta de faturamento](/pt-BR/guide/accounts-billing#set-up-billing). Confira a assinatura e verifique se o saldo é positivo no [Delino Accounts](https://accounts.delino.io). Um proprietário ou administrador do OwnSand deve registrar o dispositivo.

## Testar o computador

Selecione explicitamente a organização. Instale ou repare o OwnSand quando solicitado. Confira os limites antes de aceitá-los. Os valores padrão para um novo dispositivo são duas vCPUs, 4.096 MiB de memória e 32 GiB de espaço em disco. A configuração prepara a imagem do Linux e inicia um sandbox temporário neste computador. Aguarde a conclusão do teste.

A configuração usa o perfil de sessão de desenvolvimento Linux `lino-assistant`, com acesso de saída à rede e sem limite máximo de duração. A configuração autoriza `lino-assistant` automaticamente no SandCrew se você tiver permissão; caso contrário, peça a um proprietário ou administrador do SandCrew que o autorize. Conecte sua própria [credencial de agente](/pt-BR/guide/sandcrew/setup) no SandCrew. Se a configuração for interrompida, verifique a organização selecionada, o status do dispositivo, a imagem e o perfil antes de tentar novamente. Não substitua o registro de um dispositivo que não tenha relação com essa configuração.

## Pausar ou remover

Pause o dispositivo para impedir que ele receba novos trabalhos, não para interromper uma [tarefa específica](/pt-BR/guide/lino/tasks). Por padrão, o OwnSand continua em execução após a remoção do Lino. Antes de desinstalar o serviço, verifique quais trabalhos e dados locais serão afetados e só confirme se você pretende removê-los.
