# Usar dispositivos do OwnSand

O SandRun usa os dispositivos do OwnSand da mesma organização. Você não precisa fornecer uma chave de API do OwnSand ao SandRun.

Entre no [Delino Console](https://console.delino.io). Sua organização pessoal é criada automaticamente. Selecione a organização proprietária dos dispositivos.

O proprietário administra todos os produtos. Em **Configurações** → **Permissões**, ele concede acesso por produto aos demais membros, inclusive aos administradores da organização.

1. [OwnSand](/pt-BR/guide/ownsand/quickstart) → [Faturamento](/pt-BR/guide/accounts-billing)
2. **SandRun** → **Visão geral**. Verifique o grupo de dispositivos.

## Como o SandRun usa os dispositivos

- O OwnSand seleciona o dispositivo para cada executor. O SandRun não pode selecionar um dispositivo pelo nome.
- O SandRun contabiliza os recursos de todos os sandboxes da organização do OwnSand, inclusive os criados por pessoas ou outros programas. O SandRun nunca exclui sandboxes que não criou.
- Você pode alterar os limites dos dispositivos e o overcommit de vCPU no console do OwnSand. O SandRun exibe essas configurações em **Pool de dispositivos** na página **Visão geral**.
- Os sandboxes dos executores têm os rótulos `sandrun.organization-id`, `sandrun.runner-id` e `sandrun.runner-profile-id` no OwnSand.

**Aviso:** Os membros da organização do OwnSand podem executar comandos em qualquer sandbox, inclusive nos sandboxes dos executores do SandRun. Conceda acesso ao OwnSand somente a pessoas autorizadas a ver todas as tarefas.

## Próximas etapas

- [Imagens de executor](/pt-BR/guide/sandrun/images)
- [Perfis de executor](/pt-BR/guide/sandrun/profiles)
