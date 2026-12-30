# Usar dispositivos do OwnSand

O SandRun usa os dispositivos do OwnSand da mesma organização. Você não precisa fornecer uma chave de API do OwnSand ao SandRun.

Entre no [Delino Console](https://console.delino.io). Sua organização pessoal é criada automaticamente. Selecione a organização proprietária dos dispositivos.

O proprietário administra todos os produtos. Em **Configurações** → **Permissões**, ele concede acesso por produto aos demais membros, inclusive aos administradores da organização.

1. Vincule a conta de faturamento no Delino Accounts e adicione um dispositivo no OwnSand. Consulte o [início rápido do OwnSand](/pt-BR/guide/ownsand/quickstart) e [Contas e faturamento](/pt-BR/guide/accounts-billing).
2. Abra **SandRun** → **Visão geral** e verifique o pool de dispositivos.

## Como o SandRun usa os dispositivos

- O OwnSand seleciona o dispositivo para cada executor. O SandRun não pode selecionar um dispositivo pelo nome.
- O SandRun contabiliza os recursos de todos os sandboxes da organização do OwnSand, inclusive os criados por pessoas ou outros programas. O SandRun nunca exclui sandboxes que não criou.
- Você pode alterar os limites dos dispositivos e o overcommit de vCPU no console do OwnSand. O SandRun exibe essas configurações em **Pool de dispositivos** na página **Visão geral**.
- Os sandboxes dos executores são separados dos seus. O OwnSand não os lista, e os membros e as chaves de API da organização não podem executar comandos neles.

**Aviso:** Uma pessoa com acesso de administrador a um dispositivo pode ler os sandboxes nele, inclusive os dos executores do SandRun. Conceda esse acesso somente a pessoas autorizadas a ver todas as tarefas.

## Próximas etapas

- [Imagens de executor](/pt-BR/guide/sandrun/images)
- [Perfis de executor](/pt-BR/guide/sandrun/profiles)
