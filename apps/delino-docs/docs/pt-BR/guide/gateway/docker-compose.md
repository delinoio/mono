# Docker Compose

O comando `delino-gateway init` cria uma instalação completa para um único host: PostgreSQL, o gateway e uma chave de instalação aleatória. Use-o quando não tiver um servidor PostgreSQL.

## Antes de começar

- Instale o Docker com o Compose 2 ou posterior e o Bash.
- [Instale o executável](/pt-BR/guide/gateway/installation#archive) ou use a imagem de contêiner, como mostra a próxima seção. Você precisa da versão 0.3.0 ou posterior.

## Criar a instalação {#create}

1. Gere os arquivos. O comando cria o diretório `delino-gateway`:

   ```bash
   delino-gateway init delino-gateway
   cd delino-gateway
   ```

   Se não tiver o executável, por exemplo, no macOS, execute o mesmo comando usando a imagem de contêiner:

   ```bash
   docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
     ghcr.io/delinoio/mono/delino-gateway:v<version> init delino-gateway
   cd delino-gateway
   ```

2. Inicie os serviços e aguarde até que o gateway esteja pronto:

   ```bash
   docker compose up -d --wait
   curl --fail --silent --retry 30 --retry-delay 1 --retry-all-errors http://127.0.0.1:8080/readyz
   ```

3. Crie a conta do proprietário uma única vez. A senha deve ter de 12 a 1024 bytes.

   ```bash
   IFS= read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker compose run --rm -T gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

4. Abra `http://127.0.0.1:8080` e faça login.

Um agente de IA pode executar as duas primeiras etapas. Ele não deve ler o arquivo `.env`, e uma pessoa deve digitar a senha.

## Arquivos {#files}

| Arquivo        | Conteúdo                                                                                             |
| -------------- | ---------------------------------------------------------------------------------------------------- |
| `compose.yaml` | PostgreSQL e a imagem do gateway na mesma versão do comando. O gateway escuta em `127.0.0.1`.        |
| `.env`         | A chave de instalação aleatória e a senha do banco de dados. Somente seu usuário pode ler o arquivo. |
| `.gitignore`   | Exclui `.env` do controle de versão do Git.                                                          |

**Aviso:** Guarde uma cópia de `.env` em um gerenciador de segredos, separada dos backups do banco de dados. Se você perdê-la, ninguém poderá voltar a ler os dados armazenados.

O comando `init` nunca substitui arquivos. Se a instalação já existir, o comando listará os arquivos dela. Se apenas um dos arquivos `compose.yaml` e `.env` existir, o comando será interrompido e solicitará que você restaure o outro arquivo. Ele também será interrompido se o diretório contiver outro projeto do Compose ou um arquivo `.gitignore` que não exclua `.env`.

## Opções {#options}

| Opção           | Padrão                           | Significado                                                                                     |
| --------------- | -------------------------------- | ----------------------------------------------------------------------------------------------- |
| `--image <ref>` | Imagem publicada da mesma versão | Imagem do gateway. Um executável compilado por você a partir do código-fonte requer essa opção. |
| `--port <port>` | `8080`                           | Porta em `127.0.0.1`.                                                                           |
| `--dry-run`     | Desativada                       | Mostra os nomes dos arquivos, a imagem e o endereço, sem gravar nada.                           |
| `--json`        | Desativada                       | Exibe o resultado em JSON. O resultado não contém segredos.                                     |

## Gerenciar a instalação {#operate}

Execute estes comandos no diretório que contém `compose.yaml`.

- **Configurações:** Adicione outras [configurações](/pt-BR/guide/gateway/settings), como `REQUEST_TTL`, ao mapa `environment` do serviço `gateway`. Após a primeira inicialização, não altere `MASTER_KEY`, a senha do banco de dados nem o campo `name` do projeto.
- **Backup:** Faça um backup do banco de dados e mantenha o arquivo separado de `.env`. Você precisa de ambos para recuperar os dados.

  ```bash
  docker compose exec -T postgres pg_dump -U delino_gateway -Fc delino_gateway > gateway.dump
  ```

- **Atualização:** Leia [Atualização](/pt-BR/guide/gateway/backup-upgrade#upgrade) e faça um backup. Em seguida, altere a tag da imagem do serviço `gateway` e execute `docker compose up -d --wait`. Não altere a versão principal do PostgreSQL.
- **Acesso remoto:** A porta do gateway aceita conexões apenas do próprio host. Coloque um [endpoint TLS](/pt-BR/guide/gateway/deployment#tls) à frente do gateway. O PostgreSQL não tem porta pública.
- **Remoção:** `docker compose down` mantém os dados. `docker compose down --volumes` exclui permanentemente o banco de dados.

## Próximas etapas

- [Início rápido](/pt-BR/guide/gateway/quickstart) mostra como configurar um modelo simulado e enviar a primeira solicitação. Comece pela seção do console ou da CLI.
- [Provedores e chaves](/pt-BR/guide/gateway/providers) mostra como conectar um provedor real.
- [Pools das suas próprias contas](/pt-BR/guide/gateway/account-pools) mostra como conectar suas assinaturas de IA.
- [Operar com um agente de IA](/pt-BR/guide/gateway/ai-agents) explica como deixar um agente gerenciar a instalação.
