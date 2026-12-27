# Gerenciar dispositivos

O proprietário e os [administradores](/pt-BR/guide/ownsand/organizations#roles) do OwnSand podem definir os limites de um dispositivo, controlar suas atualizações e removê-lo. Qualquer pessoa com acesso ao OwnSand pode ver os dispositivos.

## Estados do dispositivo

A lista de dispositivos no console e o comando `delino ownsand device list` mostram estes estados:

| Estado   | Significado                                                                                                              |
| -------- | ------------------------------------------------------------------------------------------------------------------------ |
| Online   | O agente está conectado. O dispositivo pode receber sandboxes se os limites permitirem                                   |
| Offline  | O agente não está conectado. Os sandboxes do dispositivo aparecem como **Inacessível**, e ele não recebe novos sandboxes |
| Removido | O dispositivo foi removido da organização                                                                                |

O OwnSand marca um dispositivo como offline quando a conexão é encerrada ou 45 segundos após a última mensagem do agente. A página do dispositivo também mostra a capacidade do host, os sistemas operacionais convidados compatíveis e o horário do último contato.

Quando um dispositivo está offline, seus sandboxes podem continuar em execução. O agente aplica os limites de tempo deles mesmo sem conexão. Quando o dispositivo se conecta novamente, o OwnSand mostra o estado real de cada sandbox.

## Definir limites {#limits}

Os limites representam o total de recursos que todos os sandboxes do dispositivo podem usar em conjunto. Os limites de um novo dispositivo são 0, por isso ele não executa nenhum sandbox.

1. No console, abra **Dispositivos** e selecione o dispositivo.
2. Em **Limites**, altere os valores.
3. Selecione **Salvar limites**.

| Limite                      | Significado                                                                                      |
| --------------------------- | ------------------------------------------------------------------------------------------------ |
| **Limite de vCPUs**         | Total de vCPUs. Um único sandbox nunca pode ter mais vCPUs do que esse valor                     |
| **Limite de memória (MiB)** | Total de memória                                                                                 |
| **Limite de disco (GiB)**   | Tamanho total dos discos dos sandboxes                                                           |
| **Sobrealocação de vCPUs**  | De 100% a 400%, em incrementos de 25%. O OwnSand pode alocar essa porcentagem do limite de vCPUs |

- Escolha limites que deixem memória e espaço em disco disponíveis para o sistema operacional do dispositivo. O OwnSand não compara os limites definidos com a capacidade do host.
- Os snapshots e as imagens base não são contabilizados no limite de disco, mas ocupam espaço em disco. Além de verificar o limite, o OwnSand verifica o espaço livre em disco informado pelo dispositivo.
- Use a sobrealocação quando os sandboxes ficarem inativos a maior parte do tempo, por exemplo, no caso de agentes de programação que aguardam a resposta de um modelo. Não há sobrealocação de memória nem de disco.
- Você pode definir um limite abaixo do uso atual. Os sandboxes existentes continuam em execução, e o dispositivo não recebe novos sandboxes até que haja capacidade livre suficiente.
- Os sandboxes nos estados de criação, execução, pausa e exclusão consomem capacidade. Um sandbox pausado mantém suas vCPUs e sua memória.

## Drenar um dispositivo {#drain}

O OwnSand não tem uma opção para desativar um dispositivo. Para impedir que ele receba novos sandboxes, defina os limites como 0:

1. Anote os limites atuais.
2. Defina os limites de vCPUs, memória e disco como `0` e salve-os. Os novos sandboxes serão encaminhados para outros dispositivos.
3. Aguarde até que os sandboxes sejam encerrados ou exclua-os. Filtre a lista de sandboxes por dispositivo para vê-los. A lista não mostra os sandboxes que o SandRun cria. Aguarde o encerramento deles ou cancele o trabalho correspondente no SandRun.
4. Faça a manutenção.
5. Restaure os valores anteriores dos limites.

**Aviso:** Parar ou reiniciar o agente, ou reiniciar o computador, encerra todos os sandboxes do dispositivo, inclusive os pausados. Eles aparecem com o estado **Falhou** e o motivo **Perdido no dispositivo**. Os snapshots são mantidos.

## Atualizar o agente {#updates}

O agente pode se atualizar automaticamente. Ele baixa uma versão assinada, verifica a assinatura e o hash e instala a versão quando não há sandboxes no dispositivo nem transferências de snapshots em andamento. Em seguida, o serviço inicia a nova versão.

A política da organização determina qual versão os dispositivos recebem. Um proprietário ou administrador pode alterá-la em **Configurações**, **Geral e política**, **Política de versão do agente**:

| Modo de atualização        | Efeito                                                                                                                            |
| -------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| **Seguir a versão padrão** | Os dispositivos instalam a versão padrão selecionada pelo OwnSand. Esse é o modo padrão. Ele nunca instala uma versão mais antiga |
| **Fixar uma versão**       | Os dispositivos instalam a versão que você informa, mesmo que seja mais antiga                                                    |
| **Suspender atualizações** | Os dispositivos mantêm a versão atual                                                                                             |

A versão padrão pode ser mais antiga que a versão mais recente do GitHub. Se uma versão for revogada por motivos de segurança, os dispositivos com essa versão receberão a versão padrão em todos os modos.

A lista de dispositivos mostra o estado da atualização ao lado da versão do agente:

| Estado                                      | Significado                                                                                     |
| ------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| **Atualizado**                              | Nenhuma atualização é necessária                                                                |
| **Baixando**                                | O agente está baixando e verificando a versão                                                   |
| **Aguardando inatividade**                  | A atualização está pronta. O agente a instala quando não há nenhum sandbox                      |
| **Instalando**                              | O agente está instalando a atualização. O dispositivo não recebe sandboxes durante esse período |
| **Falha na atualização**                    | Houve uma falha no download, na verificação ou na instalação. O log do agente indica a causa    |
| **Versão revogada, aguardando inatividade** | A versão foi revogada. O dispositivo não recebe novos sandboxes até a instalação da atualização |

Se um dispositivo ficar mais de 24 horas aguardando inatividade, o OwnSand deixará de enviar novos sandboxes a ele até que a atualização seja instalada. Os sandboxes com TTL máximo são encerrados em até 7 dias. Um sandbox [sem TTL máximo](/pt-BR/guide/ownsand/sandboxes#no-maximum-ttl) pode atrasar a atualização por mais tempo. Exclua-o para permitir que o agente instale a atualização.

### Instalar uma versão manualmente

No Linux e no macOS, você pode substituir o executável. Primeiro, [drene o dispositivo](#drain). Em seguida, baixe a versão e verifique o hash, como na primeira instalação, e execute:

```sh
sudo install -m 0755 <downloaded-file> /usr/local/bin/ownsand-agent
```

Reinicie o serviço com o comando para [Linux](/pt-BR/guide/ownsand/linux-devices#service) ou [macOS](/pt-BR/guide/ownsand/macos-devices#service). O dispositivo permanece registrado e mantém suas imagens e snapshots.

No Windows, o serviço executa sua própria cópia do agente. Reinstale o serviço com o novo arquivo. No PowerShell, como administrador:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
.\ownsand-agent.exe service install
sc.exe start ownsand-agent
```

Se você usa [variáveis de ambiente](/pt-BR/guide/ownsand/agent#environment-variables) do agente, defina-as novamente antes de executar `service install`.

## Remover um dispositivo {#remove}

1. No console, abra **Dispositivos** e selecione o dispositivo.
2. Em **Remover dispositivo**, selecione **Remover dispositivo** e confirme a remoção.

A remoção de um dispositivo:

- revoga as credenciais do dispositivo,
- encerra seus sandboxes com o motivo **Dispositivo removido**,
- exclui seus snapshots e os modelos que os utilizam. Os snapshots exportados são mantidos, assim como aqueles dos quais outro dispositivo tem uma cópia,
- instrui o agente a excluir todos os dados locais, inclusive as imagens base. Se o dispositivo estiver offline, o agente fará isso quando se conectar novamente, desde que isso ocorra dentro de 1 ano.

Em seguida, desinstale o agente do dispositivo. No Linux:

```sh
sudo systemctl disable --now ownsand-agent
sudo rm /etc/systemd/system/ownsand-agent.service /usr/local/bin/ownsand-agent
sudo systemctl daemon-reload
```

No macOS:

```sh
sudo launchctl bootout system/io.delino.ownsand-agent
sudo rm /Library/LaunchDaemons/io.delino.ownsand-agent.plist /usr/local/bin/ownsand-agent
```

No Windows, no PowerShell, como administrador:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
Remove-Item -Recurse "$env:ProgramFiles\OwnSand Agent"
```

## Redefinir um dispositivo {#reset}

O comando `ownsand-agent reset --yes` exclui todos os sandboxes, snapshots e imagens base, além da chave do dispositivo, da máquina. Ele não avisa o OwnSand. Use-o nestes casos:

- O dispositivo foi removido da organização há mais de 1 ano ou não consegue mais se conectar.
- Você quer registrar a máquina em outra organização. Primeiro, remova-a da organização atual.

Pare o serviço antes da redefinição:

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

Para usar a máquina novamente, registre-a com um novo token, instale as imagens base e inicie o serviço. O OwnSand a trata como um novo dispositivo, portanto os limites dela são 0.

## Próximas etapas

- [Agente do dispositivo](/pt-BR/guide/ownsand/agent): comandos, variáveis e arquivos.
- [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting): dispositivos offline e falhas nas verificações.
