---
title: Privacidade e hardware
description: Onde seus dados ficam no Lino e nas ferramentas para desenvolvedores da Delino e como a Delino separa as permissões do controle de hardware.
sidebar: false
outline: false
---

# Privacidade e limites de acesso ao hardware

Os softwares da Delino são projetados com base em uma regra simples: manter a execução de tarefas e os dados confidenciais em máquinas sob seu controle e deixar explícitos todos os limites de permissão.

## Onde seus dados ficam

| Dados                                                          | Onde ficam                                                                                                                                                                                                    |
| -------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Notas, links e arquivos salvos e documentos gerados no Lino    | Armazenados pela Delino na conta com a qual você entrou, com acesso restrito a essa conta. Ao excluir uma memória, o conteúdo, as notas, as inferências e os links dela são removidos em uma única transação. |
| Execução de tarefas em segundo plano no Lino                   | Ocorre em um sandbox temporário somente leitura no seu dispositivo OwnSand. Os sandboxes não têm acesso à sua área de trabalho nem a outros arquivos locais.                                                  |
| Discos de sandbox e snapshots locais do OwnSand                | Permanecem no dispositivo que executa o sandbox. Um snapshot só sai do seu dispositivo se você o exportar explicitamente.                                                                                     |
| Saída de comandos e transferências de arquivos do sandbox      | São enviadas diretamente entre seu computador e seu dispositivo quando a rede permite. Caso contrário, são encaminhadas por um servidor de retransmissão da Delino, sem armazenamento.                        |
| Banco de dados, chaves e logs do Delino Gateway auto-hospedado | Permanecem inteiramente na sua própria instalação do Delino Gateway.                                                                                                                                          |
| Prompts e sessões de agentes BYOA                              | Ficam no computador do usuário e com o provedor de modelos do próprio agente. A Delino não recebe nada.                                                                                                       |
| Contas de faturamento, créditos e faturas                      | Gerenciados no [Delino Accounts](https://accounts.delino.io). A Polar processa os pagamentos e mantém os dados de pagamento.                                                                                  |

## Limites explícitos no Lino

- **Salvar nunca inicia tarefas ocultas:** Ao salvar uma nota, um arquivo ou um link, o Lino armazena o original sem acessar a URL nem iniciar uma tarefa de IA.
- **Somente leitura por definição:** O Lino executa as interações com o modelo em um sandbox somente leitura. Ele não pode controlar sua área de trabalho, modificar seus aplicativos locais, fazer compras nem enviar mensagens externas em seu nome.
- **A origem das informações permanece visível:** Os arquivos originais, suas notas pessoais e as interpretações do Lino são armazenados separadamente, e os resumos incluem links para as evidências em que se basearam.
- **Nenhuma remoção local sem aviso:** Por padrão, a desinstalação do Lino Desktop mantém intacto o serviço OwnSand já instalado, e a remoção do OwnSand sempre mostra primeiro quais dados locais serão afetados.

## Segurança e transparência

- O [Delino Docs](https://docs.delino.io) oferece guias públicos do Delino Gateway, OwnSand, SandRun e BYOA by Delino.
- O código-fonte e as somas de verificação das versões (`SHA256SUMS`) são publicados no [GitHub](https://github.com/delinoio/mono).

Saiba mais [sobre a Delino](/pt-BR/about), explore o [Lino](/pt-BR/lino) ou consulte as [ferramentas para desenvolvedores](/pt-BR/developers).
