# Gerenciar dispositivos

O proprietário e os [administradores](/pt-BR/guide/ownsand/organizations#roles) do OwnSand podem definir os limites de um dispositivo, controlar suas atualizações e removê-lo. Todos que têm acesso ao OwnSand podem ver os dispositivos.

## Estados dos dispositivos

A lista de dispositivos no console e o comando `delino ownsand device list` mostram estes estados:

| Estado   | Significado                                                                                                         |
| -------- | ------------------------------------------------------------------------------------------------------------------- |
| Online   | O agente está conectado. O dispositivo pode receber sandboxes se os limites permitirem                              |
| Offline  | O agente não está conectado. Os sandboxes aparecem como **Inacessível**, e o dispositivo não recebe novos sandboxes |
| Removido | O dispositivo foi removido da organização                                                                           |

O OwnSand marca um dispositivo como offline quando a conexão é encerrada ou 45 segundos após a última mensagem do agente. A página do dispositivo também mostra a capacidade do host, os sistemas operacionais convidados compatíveis e o horário do último contato. `delino ownsand device list` e `delino ownsand device get` também mostram a carga em tempo real do host (`CPU_BUSY`, `AVAILABLE_MEMORY`) e se novos trabalhos estão pausados localmente (`NEW_WORK_PAUSED`).

Quando um dispositivo está offline, os sandboxes podem continuar em execução. O agente aplica os limites de tempo dos sandboxes mesmo sem conexão. Quando o dispositivo se reconecta, o OwnSand mostra o estado real de cada sandbox.

## Definir limites {#limits}

Os limites representam o total de recursos que todos os sandboxes do dispositivo podem usar em conjunto. Os limites de um novo dispositivo são 0, por isso ele não executa nenhum sandbox.

1. No console, abra **Dispositivos** e selecione o dispositivo.
2. Em **Limites**, altere os valores.
3. Selecione **Salvar limites**.

| Limite                      | Significado                                                                                     |
| --------------------------- | ----------------------------------------------------------------------------------------------- |
| **Limite de vCPUs**         | Total de vCPUs. Um único sandbox nunca pode ter mais vCPUs do que esse valor                    |
| **Limite de memória (MiB)** | Memória total                                                                                   |
| **Limite de disco (GiB)**   | Tamanho total dos discos dos sandboxes                                                          |
| **Sobrealocação de vCPUs**  | De 100% a 400%, em incrementos de 25%. O OwnSand pode alocar esse percentual do limite de vCPUs |

- Escolha limites que deixem memória e espaço em disco disponíveis para o sistema operacional do dispositivo. O OwnSand não compara os limites definidos com a capacidade do host.
- Os snapshots e as imagens base não entram no cálculo do limite de disco, mas ocupam espaço em disco. Além de verificar o limite, o OwnSand verifica o espaço livre em disco informado pelo dispositivo.
- Use a sobrealocação quando os sandboxes ficarem ociosos a maior parte do tempo, por exemplo, no caso de agentes de programação que aguardam a resposta de um modelo. Não é possível usar a sobrealocação de memória ou disco.
- Você pode definir um limite abaixo do uso atual. Os sandboxes existentes continuam em execução, e o dispositivo não recebe novos sandboxes até que haja capacidade livre suficiente.
- Os sandboxes consomem recursos durante a criação, a execução, a pausa ou a exclusão. Um sandbox pausado mantém suas vCPUs e sua memória, a menos que o agente [salve a memória em disco](/pt-BR/guide/ownsand/sandboxes#pause). Sandboxes não reivindicados de pools pré-aquecidos também contam para os limites do dispositivo e cedem capacidade para cargas de trabalho comuns.

## Esvaziar um dispositivo {#drain}

O console e a CLI não têm uma opção remota para desativar um dispositivo (aplicativos desktop locais, como o Lino, podem pausar novos trabalhos localmente no dispositivo). Para impedir remotamente que o dispositivo receba novos sandboxes, defina os limites como 0:

1. Anote os limites atuais.
2. Defina os limites de vCPUs, memória e disco como `0` e salve-os. Os novos sandboxes são direcionados para outros dispositivos.
3. Aguarde o encerramento dos sandboxes ou exclua-os. Filtre a lista de sandboxes por dispositivo para vê-los. A lista não mostra os sandboxes criados pelo SandRun. Aguarde o encerramento deles ou cancele as tarefas correspondentes no SandRun.
4. Faça a manutenção.
5. Restaure os valores anteriores dos limites.

**Aviso:** Parar ou reiniciar o agente ou reiniciar o computador encerra todos os sandboxes, exceto os que estão pausados e têm o [estado completo da memória salvo](/pt-BR/guide/ownsand/sandboxes#pause). Os sandboxes perdidos aparecem com o estado **Falhou** e o motivo **Perdido no dispositivo**. Os snapshots são mantidos.

## Atualizar o agente {#updates}

O agente pode se atualizar automaticamente. Ele baixa uma versão assinada, verifica a assinatura e o hash e instala a versão quando o dispositivo está ocioso. Um sandbox impede a atualização, a menos que esteja pausado e tenha o estado completo da memória salvo. As transferências e restaurações de snapshots também impedem a instalação. Após a instalação, o serviço inicia a nova versão.

A política da organização determina qual versão os dispositivos recebem. O proprietário ou um administrador pode alterá-la em **Configurações** → **Geral e política** → **Política de versão do agente**:

| Modo de atualização        | Efeito                                                                                                                         |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| **Seguir a versão padrão** | Os dispositivos instalam a versão padrão selecionada pelo OwnSand. Este é o modo padrão. Ele nunca instala uma versão anterior |
| **Fixar uma versão**       | Os dispositivos instalam a versão que você informar, mesmo que seja anterior à atual                                           |
| **Suspender atualizações** | Os dispositivos mantêm a versão atual                                                                                          |

A versão padrão pode ser anterior à versão mais recente disponível no GitHub. Se uma versão for revogada por motivos de segurança, os dispositivos que usam essa versão receberão a versão padrão em qualquer modo.

A lista de dispositivos mostra o estado da atualização ao lado da versão do agente:

| Estado                                      | Significado                                                                                          |
| ------------------------------------------- | ---------------------------------------------------------------------------------------------------- |
| **Atualizado**                              | Nenhuma atualização é necessária                                                                     |
| **Baixando**                                | O agente está baixando e verificando a versão                                                        |
| **Aguardando inatividade**                  | A atualização está pronta. O agente a instala quando o dispositivo fica ocioso                       |
| **Instalando**                              | O agente está instalando a atualização. O dispositivo não recebe sandboxes durante esse período      |
| **Falha na atualização**                    | Houve uma falha no download, na verificação ou na instalação. O log do agente indica a causa         |
| **Versão revogada, aguardando inatividade** | A versão foi revogada. O dispositivo não recebe novos sandboxes até que a atualização seja instalada |

Se um dispositivo estiver aguardando ociosidade há mais de 24 horas, o OwnSand deixará de enviar novos sandboxes para ele até que a atualização seja instalada. Os sandboxes com TTL máximo são encerrados em até 7 dias. Um sandbox [sem TTL máximo](/pt-BR/guide/ownsand/sandboxes#no-maximum-ttl) pode atrasar a atualização por mais tempo. Exclua-o para que o agente possa instalar a atualização.

### Instalar uma versão manualmente

No Linux e no macOS, você pode substituir o executável. Primeiro, [esvazie o dispositivo](#drain). Depois, baixe a versão, verifique o hash como fez na primeira instalação e execute:

```sh
sudo install -m 0755 <downloaded-file> /usr/local/bin/ownsand-agent
```

Reinicie o serviço com o comando para [Linux](/pt-BR/guide/ownsand/linux-devices#service) ou [macOS](/pt-BR/guide/ownsand/macos-devices#service). O dispositivo permanece registrado e mantém suas imagens e seus snapshots.

No Windows, o serviço executa uma cópia própria do agente. Instale o serviço novamente com o novo arquivo. No PowerShell como administrador:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
.\ownsand-agent.exe service install
sc.exe start ownsand-agent
```

Se você usa as [variáveis de ambiente](/pt-BR/guide/ownsand/agent#environment-variables) do agente, defina-as novamente antes de executar `service install`.

## Remover um dispositivo {#remove}

1. No console, abra **Dispositivos** e selecione o dispositivo.
2. Em **Remover dispositivo**, selecione **Remover dispositivo** e confirme.

Ao remover um dispositivo, o OwnSand:

- revoga as credenciais do dispositivo,
- encerra os sandboxes do dispositivo com o motivo **Dispositivo removido**,
- exclui os snapshots do dispositivo e os modelos que os utilizam. Os snapshots exportados e os snapshots copiados para outro dispositivo são mantidos,
- instrui o agente a excluir todos os dados locais, inclusive as imagens base. Se o dispositivo estiver offline, o agente exclui os dados quando se reconecta em até 1 ano.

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

No Windows, no PowerShell como administrador:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
Remove-Item -Recurse "$env:ProgramFiles\OwnSand Agent"
```

## Redefinir um dispositivo {#reset}

O comando `ownsand-agent reset --yes` exclui todos os sandboxes, snapshots e imagens base, além da chave do dispositivo, presentes no computador. Ele não notifica o OwnSand. Use-o nestes casos:

- O dispositivo foi removido da organização há mais de 1 ano ou não consegue mais se conectar.
- Você quer registrar o computador em outra organização. Primeiro, remova-o da organização atual.

Pare o serviço antes de redefinir o dispositivo:

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

Para usar o computador novamente, [registre-o](/pt-BR/guide/ownsand/quickstart#enroll-the-device), instale as imagens base e inicie o serviço. O OwnSand o trata como um novo dispositivo, por isso os limites são 0.

## Próximas etapas

- [Agente do dispositivo](/pt-BR/guide/ownsand/agent): comandos, variáveis e arquivos.
- [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting): dispositivos offline e falhas nas verificações.
