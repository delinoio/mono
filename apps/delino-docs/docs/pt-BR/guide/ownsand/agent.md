# Agente do dispositivo

Esta página lista os comandos, as configurações, os arquivos e os códigos de saída do `ownsand-agent`. Execute os comandos como root no Linux e no macOS e em um prompt com privilégios de administrador no Windows.

## Comandos

| Comando                         | Finalidade                                                                                  |
| ------------------------------- | ------------------------------------------------------------------------------------------- |
| `ownsand-agent enroll`          | Adiciona o dispositivo a uma organização com um token de registro de uso único              |
| `ownsand-agent run`             | Executa o agente. O serviço usa este comando                                                |
| `ownsand-agent status`          | Mostra o registro, a conexão, as verificações, os sandboxes, os snapshots e a atualização   |
| `ownsand-agent impact`          | Lista em JSON os sandboxes e os dados locais afetados por uma remoção                       |
| `ownsand-agent image install`   | Baixa a imagem Linux assinada ou mantém uma imagem completa que já exista                   |
| `ownsand-agent image build`     | Cria a imagem base do macOS ou do Windows                                                   |
| `ownsand-agent reset --yes`     | Exclui todos os dados locais e a chave do dispositivo                                       |
| `ownsand-agent service print`   | Exibe a definição do serviço sem fazer alterações                                           |
| `ownsand-agent service install` | Instala a definição do serviço                                                              |
| `ownsand-agent service migrate` | Somente no Windows: converte um serviço de uma versão antiga do agente para o formato atual |
| `ownsand-agent version`         | Exibe a versão                                                                              |

Todos os comandos aceitam `--state-dir <directory>` e `--no-color`. A variável `NO_COLOR` também desativa as cores.

### enroll

| Opção          | Padrão                                | Significado                    |
| -------------- | ------------------------------------- | ------------------------------ |
| `--token-file` | Lê uma linha da entrada padrão        | Arquivo que contém o token     |
| `--name`       | Nome do host da máquina               | Nome do dispositivo no OwnSand |
| `--api-url`    | `https://ownsand-relay.api.delino.io` | Endereço do plano de controle  |

Não é possível fornecer o token como argumento, pois outros usuários locais podem ler os argumentos de um processo. Se houver uma falha de rede durante o registro, execute o comando novamente com o mesmo token. Cada token adiciona um dispositivo.

Não é possível alterar o nome de um dispositivo após o registro.

### image build

As opções estão em [Dispositivos macOS](/pt-BR/guide/ownsand/macos-devices#macos-base-image) e [Dispositivos Windows](/pt-BR/guide/ownsand/windows-devices#windows-base-image).

### status

O comando `status` lê arquivos locais, portanto funciona mesmo quando o serviço não está em execução. A linha `Connection` mostra quando os dados foram registrados. Em um dispositivo Linux, a saída é semelhante a esta:

```text
Enrollment: enrolled (device <device-id>, organization <organization-id>)
Control plane: https://ownsand-relay.api.delino.io
Connection: connected (as of 2026-01-15 09:30:12)
Agent: 0.4.0, runtime firecracker
Update: up to date
Capabilities: guest OSes linux; base images linux (reported 2026-01-15 09:30:10)
  kvm-access: passed (/dev/kvm is readable and writable)
  firecracker-binary: passed (Firecracker v1.17.0)
  firecracker-jail: passed (Linux capabilities for per-VM chroot, namespaces and identity are present)
  linux-base-image: passed (kernel and root file system are present)
  outbound-network: passed (CAP_NET_ADMIN, ip and nft for tap devices and nftables)
Sandboxes: 2 records
Snapshots: 1
```

A página [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting#device-checks) explica cada verificação.

## Variáveis de ambiente {#environment-variables}

Defina as variáveis ao executar `service install`. O comando copia as variáveis que têm um valor definido para a definição do serviço. Se alterar algum valor posteriormente, execute `service install` novamente e reinicie o serviço. No Windows, um serviço já instalado impede uma segunda execução de `service install`, portanto, remova o serviço primeiro.

| Variável                             | Padrão                                                                 | Significado                                                          |
| ------------------------------------ | ---------------------------------------------------------------------- | -------------------------------------------------------------------- |
| `OWNSAND_AGENT_STATE_DIR`            | Consulte [Arquivos](#files)                                            | Diretório para todos os dados do agente                              |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                 | `debug`, `info`, `warn` ou `error`                                   |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `firecracker` no `PATH`                                                | Executável do Firecracker (Linux)                                    |
| `OWNSAND_AGENT_LINUX_KERNEL`         | `images/linux/vmlinux` no diretório de estado                          | Kernel da imagem do Linux                                            |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | `images/linux/rootfs.ext4` no diretório de estado                      | Sistema de arquivos raiz da imagem do Linux                          |
| `OWNSAND_AGENT_API_URL`              | O endereço usado no registro                                           | Endereço do plano de controle                                        |
| `OWNSAND_AGENT_RUNTIME`              | `firecracker` no Linux, `virtualization` no macOS, `hyperv` no Windows | Programa que executa as máquinas virtuais                            |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`               | Lista de versões para atualizações                                   |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | Nenhuma                                                                | Chaves públicas adicionais para atualizações, separadas por vírgulas |

Não é necessário alterar as quatro últimas variáveis. O valor `process` de `OWNSAND_AGENT_RUNTIME` serve para testar o próprio OwnSand.

**Aviso:** nunca use o ambiente de execução `process` em um dispositivo real. Ele executa comandos diretamente no host, sem isolamento.

## Arquivos {#files}

| Conteúdo        | Linux                                       | macOS                                                  | Windows                         |
| --------------- | ------------------------------------------- | ------------------------------------------------------ | ------------------------------- |
| Dados do agente | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent`  |
| Log do agente   | Diário do systemd                           | `/Library/Logs/ownsand-agent.log`                      | `agent.log` nos dados do agente |
| Serviço         | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | Serviço `ownsand-agent`         |

Os dados do agente incluem a chave do dispositivo, os discos dos sandboxes, os snapshots e as imagens base. Somente o usuário root ou, no Windows, a conta `SYSTEM` e os administradores podem ler esses dados. Não faça backup de `identity.json` para restaurá-lo em outra máquina, pois duas máquinas não podem compartilhar a mesma identidade de dispositivo.

O log está no formato JSON. Ele não contém comandos, saídas de comandos, conteúdo de arquivos nem credenciais.

## Códigos de saída

| Código | Significado                                                                              |
| ------ | ---------------------------------------------------------------------------------------- |
| `0`    | Sucesso                                                                                  |
| `1`    | Erro                                                                                     |
| `2`    | Comando, opção ou configuração inválidos                                                 |
| `3`    | O dispositivo não está registrado. O serviço não é reiniciado quando retorna este código |
