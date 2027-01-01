# SandFlow

O SandFlow executa uma sequência de comandos, conversas com agentes e decisões. Use um objetivo quando quiser que um agente escolha a próxima etapa. Use TypeScript quando precisar de uma ordem específica ou de uma regra de decisão que você possa inspecionar.

## Execute seu primeiro fluxo de trabalho

1. Abra o [SandFlow](https://console.delino.io/products/sandflow) para uso pessoal ou selecione a equipe no [Delino Console](https://console.delino.io). Solicite ao proprietário acesso ao produto. O SandFlow só inicia execuções quando a organização está vinculada a uma conta de faturamento com assinatura ativa e créditos, portanto [configure o faturamento](/pt-BR/guide/accounts-billing#set-up-billing) primeiro. Cada etapa concluída com sucesso de comando, agente, turno de acompanhamento, provisionamento de sandbox, execução em sandbox ou snapshot custa 1 crédito, e o armazenamento de execuções arquivadas custa 30 créditos por GiB a cada 730 horas. Use um [perfil de sessão de desenvolvimento Linux](/pt-BR/guide/sandrun/profiles) com capacidade disponível no OwnSand. Para trabalhar com agentes, [autorize o perfil e conecte um fornecedor](/pt-BR/guide/sandcrew/setup).
2. Selecione **Novo**. Dê um nome ao fluxo de trabalho, selecione o modo de objetivo e escolha o perfil e o agente. Insira “Informe o sistema operacional do executor” como objetivo e “Use apenas uname -s” como restrição.
3. Mantenha a delegação sem supervisão desativada e deixe os dois gatilhos em branco. Selecione **Salvar**. Insira `{}` como entrada JSON e selecione **Iniciar execução**.
4. Abra a execução, confira o trabalho proposto e aprove apenas o comando esperado. Inspecione a saída na linha do tempo. Se você rejeitar uma proposta, o lote correspondente será ignorado e a decisão será enviada de volta ao gerente.

Na organização selecionada, somente você tem acesso ao fluxo de trabalho, à memória e ao histórico. Nem mesmo os administradores do produto têm acesso a esses dados. O trabalho é executado com suas permissões e nos dispositivos da organização. Fechar a aba não interrompe uma execução.

- [Escreva um fluxo de trabalho em TypeScript](/pt-BR/guide/sandflow/typescript) com decisões explícitas e etapas paralelas.
- [Configure gatilhos e memória](/pt-BR/guide/sandflow/triggers) para trabalhos recorrentes.
- [Inspecione e recupere execuções](/pt-BR/guide/sandflow/runs) sem repetir uma ação já concluída.
