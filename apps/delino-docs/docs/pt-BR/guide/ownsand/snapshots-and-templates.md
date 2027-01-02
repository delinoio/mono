# Snapshots e modelos

Um snapshot salva o disco de um sandbox. Um modelo dá um nome a um snapshot. Você pode criar vários sandboxes a partir de um único snapshot ou modelo, e cada um recebe sua própria cópia do disco.

Use-os para instalar as ferramentas uma única vez e tê-las prontas em todos os sandboxes seguintes.

## Preparar um modelo {#prepare}

Este exemplo exige uma [imagem Linux com um gerenciador de pacotes](/pt-BR/guide/ownsand/larger-linux-image).

1. Crie um sandbox e instale suas ferramentas:

   ```sh
   delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 4h
   delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y nodejs npm'
   ```

2. Remova as credenciais e os dados aos quais os próximos usuários não devem ter acesso. Um snapshot contém todos os arquivos do disco.
3. Crie o snapshot:

   ```sh
   delino ownsand snapshot create <sandbox-id>
   ```

   A saída contém um `snapshot_id` e o estado `SNAPSHOT_STATE_CREATING`.

4. Aguarde até que o snapshot esteja pronto. Repita este comando até que o estado seja `SNAPSHOT_STATE_READY`:

   ```sh
   delino ownsand snapshot get <snapshot-id>
   ```

5. Crie o modelo:

   ```sh
   delino ownsand template create --snapshot <snapshot-id> --name node-tools
   ```

6. Crie sandboxes a partir dele. O disco deve ter, no mínimo, o mesmo tamanho do disco do snapshot.

   ```sh
   delino ownsand sandbox create --template <template-id> --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 8h
   ```

Depois, você pode excluir o primeiro sandbox. O snapshot é mantido.

No console, abra o sandbox e selecione **Criar snapshot**. Em seguida, abra **Snapshots**. Cada snapshot pronto tem as ações **Exportar**, **Criar modelo** e **Excluir**. O modelo aparece na lista **Modelos** e como uma opção de origem no formulário **Criar um sandbox**.

## O que um snapshot contém {#contents}

- Um snapshot contém o disco inteiro. Um novo sandbox criado a partir dele é inicializado pelo disco, como um computador que você liga, portanto ainda não há programas em execução nele.
- Em um sandbox Linux, `/tmp`, `/run` e `/dev/shm` ficam na memória. Por isso, seus arquivos deixam de existir após uma nova inicialização.
- Um sandbox em execução é pausado por um curto período enquanto o dispositivo copia o disco e, em seguida, volta a funcionar. Em dispositivos Linux no modo `OUTBOUND`, snapshots apenas de disco executam uma sincronização de melhor esforço e congelam o sistema de arquivos raiz convidado por meio do `ownsand-guest`. Isso exige uma imagem Linux com um auxiliar convidado compatível; caso contrário, a captura falha com `FAILED_PRECONDITION`. Arquivos que um programa ainda não gravou no disco ainda podem não estar no snapshot. Para consistência em nível de aplicativo em bancos de dados, interrompa o programa primeiro.
- Você pode criar um snapshot de um sandbox em execução ou pausado.

### Estado da memória

Para um sandbox com o modo de rede `none` em um dispositivo Linux ou em um Mac, o snapshot também pode conter a memória. Nesse caso, o novo sandbox retoma os programas que estavam em execução. Todas estas condições devem ser atendidas:

- O novo sandbox é executado no dispositivo que criou o snapshot.
- Ele tem a mesma quantidade de vCPUs, a mesma quantidade de memória e o mesmo tamanho de disco do snapshot, além do modo de rede `none`.
- O hipervisor do dispositivo consegue ler a memória salva.

Se alguma dessas condições não for atendida, o OwnSand inicia o sandbox normalmente pelo disco. O campo `restore_path` do sandbox mostra o que aconteceu: `SANDBOX_RESTORE_PATH_MEMORY_STATE` ou `SANDBOX_RESTORE_PATH_DISK_COLD_BOOT`.

**Aviso:** A memória pode conter senhas e chaves dos programas que estavam em execução. Trate esse tipo de snapshot como um segredo.

## Snapshots locais e exportados {#export}

Um novo snapshot fica no dispositivo que o criou. Somente esse dispositivo pode criar sandboxes a partir dele. Se precisar usá-lo em outros dispositivos, exporte-o. O OwnSand então armazena uma cópia no armazenamento em nuvem da Delino.

1. No console, abra **Snapshots** e selecione **Exportar**. Na CLI:

   ```sh
   delino ownsand snapshot export <snapshot-id>
   ```

2. Aguarde até que o console mostre **Exportado**. Na CLI, o valor de `export_state` é `SNAPSHOT_EXPORT_STATE_EXPORTED`.
3. Crie um sandbox a partir do snapshot ou do modelo dele. Se o dispositivo selecionado não tiver uma cópia, ele baixará o snapshot primeiro. O sandbox permanece no estado de criação durante o download. O download deve ser concluído em até 2 horas e, se o sandbox tiver um TTL máximo, antes que ele expire.

| Estado da exportação                | Significado                                                                                                                              |
| ----------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| **Apenas no dispositivo de origem** | O snapshot é local                                                                                                                       |
| **Exportando**                      | O dispositivo está enviando o snapshot                                                                                                   |
| **Exportado**                       | A cópia está completa                                                                                                                    |
| **Falha na exportação**             | O envio foi interrompido, por exemplo, porque o dispositivo estava offline ou a exportação ficou inacabada por 7 dias. Exporte novamente |

Antes de exportar, considere estes pontos:

- Um snapshot exportado só funciona em dispositivos com o mesmo sistema operacional e a mesma arquitetura do dispositivo de origem. Um snapshot do macOS também exige um Mac compatível com o modelo de hardware do snapshot.
- O tamanho da exportação corresponde ao tamanho total do disco, não apenas à parte usada. Um snapshot de um sandbox com um disco de 20 GiB ocupa pelo menos 20 GiB. Você paga pelo [armazenamento](/pt-BR/guide/accounts-billing/prices) até excluir o snapshot, e por no mínimo 24 horas a cada exportação. Para modelos que você pretende exportar, use um disco pequeno.
- O dispositivo precisa de espaço livre em disco para uma cópia temporária durante a exportação ou o download.
- Exportações de snapshot inacabadas falham automaticamente após 7 dias, e o OwnSand limpa as partes enviadas.
- Um snapshot exportado é mantido quando o dispositivo de origem é removido. Um snapshot local é perdido com a remoção do dispositivo.

Não é possível excluir apenas a cópia exportada. Em vez disso, exclua o snapshot.

## Excluir snapshots e modelos {#delete}

```sh
delino ownsand template delete <template-id>
delino ownsand snapshot delete <snapshot-id>
```

- Você não pode excluir um snapshot enquanto um modelo o estiver usando. Exclua o modelo primeiro.
- Você não pode excluir um snapshot ou modelo enquanto um pool pré-aquecido ativo o estiver usando (`an active warm pool references this source`). Exclua o pool pré-aquecido primeiro.
- Quando você exclui um modelo, o snapshot dele é mantido.
- Os sandboxes que você criou a partir do snapshot continuam em execução.
- Se um dispositivo com uma cópia estiver offline, ele excluirá a cópia quando se conectar novamente.

O OwnSand não exclui snapshots antigos automaticamente. Eles ocupam espaço no disco do dispositivo, mas não são contabilizados no limite de disco do dispositivo.

## Atualizar um modelo

Não é possível alterar um modelo nem seu nome. Em vez disso, crie um sandbox a partir dele, altere o sandbox e crie um novo snapshot e um novo modelo. O nome de um modelo deve ser exclusivo na organização e ter no máximo 100 bytes. Por isso, use um novo nome, como `node-tools-2`. Informe o novo ID aos programas que usam o ID do modelo.

## Próximas etapas

- [Sandboxes](/pt-BR/guide/ownsand/sandboxes): todas as opções de criação.
- [SandRun](/pt-BR/guide/sandrun): use um modelo para executores.
