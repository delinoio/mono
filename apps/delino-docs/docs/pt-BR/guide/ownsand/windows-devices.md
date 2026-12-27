# Dispositivos Windows

Um dispositivo Windows executa sandboxes Linux e Windows com o Hyper-V.

## Requisitos

| Item        | Requisito                                                                                                        |
| ----------- | ---------------------------------------------------------------------------------------------------------------- |
| Windows     | Windows Server ou Windows 11 Pro, Enterprise ou Education. O Windows 11 Home não tem Hyper-V                     |
| Processador | x64. Os sandboxes Windows e a criação de imagens do Windows não funcionam no Windows on Arm                      |
| Hyper-V     | Habilitado                                                                                                       |
| Permissões  | Um prompt com privilégios de administrador para todos os comandos do agente. O serviço é executado como `SYSTEM` |
| Rede        | Conexões de saída para os hosts da [tabela de firewall](/pt-BR/guide/ownsand/networking#firewall)                |

Para habilitar o Hyper-V, abra o PowerShell como administrador, execute o comando correspondente à sua edição e reinicie o computador.

No Windows 11:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

No Windows Server:

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## Instalar o agente

Execute todas as etapas no PowerShell como administrador.

1. Siga a [etapa 1](/pt-BR/guide/ownsand/quickstart#create-an-organization) e a [etapa 2](/pt-BR/guide/ownsand/quickstart#link-billing) do guia de início rápido para selecionar sua organização e vincular uma conta de faturamento.
2. Baixe `ownsand-agent-windows-amd64.exe` e `SHA256SUMS` da [versão mais recente do agente de dispositivos](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Compare o hash com a entrada em `SHA256SUMS`:

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. Renomeie o arquivo e mova-o para uma pasta que somente administradores possam modificar. As próximas etapas usam `ownsand-agent.exe` na pasta atual.

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. No console, abra **Tokens de registro** e selecione **Criar token**. Em seguida, execute o comando para registrar o dispositivo, cole o token e pressione Enter:

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. Instale pelo menos uma das imagens base descritas nas próximas seções.
7. Instale e inicie o serviço:

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. Verifique o dispositivo com `.\ownsand-agent.exe status`. O estado da conexão é `connected` e o resultado da verificação `hyper-v` é `passed`.
9. No console, abra **Dispositivos**, selecione o dispositivo e defina seus limites.

O comando `service install` copia o agente para `C:\Program Files\OwnSand Agent`. O serviço executa essa cópia, e as atualizações a substituem.

## Adicionar a imagem base do Linux

Para usar a [imagem que a Delino fornece](/pt-BR/guide/ownsand/base-images#download-the-linux-image), execute `.\ownsand-agent.exe image install`. Se precisar da imagem base do Windows, continue em [a imagem base do Windows](#windows-base-image).

Você também pode compilar uma imagem pequena com um script de shell. Execute-o no Linux, em um Mac ou no WSL com o Docker e use a arquitetura `amd64`:

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

Em seguida, copie `vmlinux` e `rootfs.ext4` para o dispositivo. No PowerShell como administrador, acesse a pasta com os dois arquivos e execute:

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

Registre o dispositivo antes de criar essa pasta, pois o registro cria o diretório de estado com as permissões de acesso corretas.

Para usar uma distribuição Linux completa, crie uma [imagem Linux maior](/pt-BR/guide/ownsand/larger-linux-image).

## Adicionar a imagem base do Windows {#windows-base-image}

O agente cria a imagem a partir de uma ISO de instalação do Windows para x64. Você fornece a ISO. Sua organização é responsável por cumprir os termos de licença do Windows. A Delino não fornece a ISO nem a chave do produto.

1. Em um computador com Git e Go 1.26 ou posterior, compile o utilitário auxiliar do sistema convidado a partir do código-fonte da versão do seu agente. Em um shell `bash`:

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. Copie `ownsand-guest.exe` para a pasta do agente.
3. Crie a imagem:

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

Ao final, o comando exibe `Built the Windows base image`. O agente em execução informa o OwnSand sobre a nova imagem. Não é necessário reiniciá-lo.

| Opção            | Padrão                                                   | Significado                                               |
| ---------------- | -------------------------------------------------------- | --------------------------------------------------------- |
| `--os`           | `windows` em um dispositivo Windows                      | Sistema operacional convidado                             |
| `--iso`          | Nenhum, obrigatório                                      | ISO de instalação                                         |
| `--edition`      | `1`                                                      | Índice ou nome da edição do Windows na ISO                |
| `--guest-binary` | `ownsand-guest.exe` na pasta do agente, depois em `PATH` | Utilitário auxiliar do sistema convidado para Windows x64 |
| `--disk-gib`     | `32`, no mínimo `16`                                     | Tamanho do disco da imagem                                |
| `--cpus`         | `2`                                                      | vCPUs da máquina virtual usada para criar a imagem        |
| `--memory-mib`   | `4096`                                                   | Memória da máquina virtual usada para criar a imagem      |

Uma ISO pode conter várias edições, por exemplo, uma com ambiente de área de trabalho e outra sem ele. Para listar os índices, monte a ISO e execute este comando com a letra da unidade correspondente:

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Um sandbox Windows executa comandos como `LocalSystem`. Um sandbox criado a partir de uma imagem de uma edição cliente do Windows precisa de pelo menos 2 vCPUs e 4096 MiB de memória.

**Aviso:** Os sandboxes Windows não têm acesso à rede nesta versão. Sempre selecione **Sem rede** no console ou use `--network none` na CLI. O OwnSand rejeita sandboxes Windows com acesso de saída.

## Serviço {#service}

| Tarefa                 | Comando                                                      |
| ---------------------- | ------------------------------------------------------------ |
| Iniciar                | `sc.exe start ownsand-agent`                                 |
| Parar                  | `sc.exe stop ownsand-agent`                                  |
| Ler o log              | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| Ler o estado do agente | `.\ownsand-agent.exe status`                                 |

O serviço é iniciado com o Windows e reiniciado 5 segundos após uma falha. Se não conseguir abrir o próprio log, ele registra um erro no log de eventos de Aplicativo do Windows com a origem `ownsand-agent`.

**Aviso:** Parar ou reiniciar o serviço encerra todos os sandboxes no dispositivo. Antes de realizar uma manutenção planejada, [drene o dispositivo](/pt-BR/guide/ownsand/manage-devices#drain).

## Limites

- O disco de um sandbox Linux tem no máximo 2040 GiB.
- O Hyper-V exige um tamanho de memória com um número par de MiB. Se você solicitar uma quantidade ímpar de memória, o OwnSand contabilizará 1 MiB a mais no limite do dispositivo.
- Os snapshots de sandboxes em dispositivos Windows contêm apenas o disco, não a memória.

## Próximas etapas

- [Gerenciar dispositivos](/pt-BR/guide/ownsand/manage-devices): limites, atualizações e remoção.
- [Snapshots e modelos](/pt-BR/guide/ownsand/snapshots-and-templates): preservar um disco preparado.
