# Liaison avec OwnSand

Une organisation SandRun exécute ses tâches sur les appareils d’une seule organisation OwnSand. La liaison avec OwnSand relie les deux organisations à l’aide d’une clé API OwnSand.

Une organisation OwnSand ne peut être liée qu’à une seule organisation SandRun. Les deux organisations ont des membres distincts : un membre de SandRun n’a pas besoin de compte OwnSand.

## Avant de commencer

- Vous devez être propriétaire ou administrateur de l’organisation SandRun.
- Vous avez besoin d’une organisation OwnSand disposant d’au moins un appareil et d’un compte de facturation. Le [guide de démarrage rapide d’OwnSand](/fr/guide/ownsand/quickstart) explique comment configurer ces deux éléments.
- Un propriétaire ou un administrateur de l’organisation OwnSand doit créer la clé API. Toutes les clés API d’une organisation OwnSand ont les mêmes autorisations : il n’y a donc rien à sélectionner.

Créez une clé distincte pour SandRun. Vous pourrez ainsi la révoquer sans affecter les autres programmes.

## Créer la liaison

1. Dans la [console OwnSand](https://ownsand.delino.io), ouvrez **Clés API** et sélectionnez **Créer une clé API**. Copiez la clé.
2. Copiez l’identifiant de l’organisation OwnSand. Il s’agit de l’UUID qui figure après `/orgs/` dans l’adresse de la console OwnSand.
3. Dans la [console SandRun](https://sandrun.delino.io), ouvrez **Intégrations** et sélectionnez **Associer OwnSand**.
4. Saisissez l’**ID de l’organisation OwnSand** et la **Clé API OwnSand**, puis sélectionnez **Associer**.

SandRun teste d’abord la clé en appelant OwnSand. Si OwnSand refuse la clé ou si celle-ci appartient à une autre organisation, SandRun affiche l’erreur et n’enregistre rien.

Lorsque la liaison est **Active**, SandRun démarre des exécuteurs pour les demandes en attente et la page **Vue d’ensemble** affiche les appareils.

## États de la liaison

| État           | Signification                                                                                                      |
| -------------- | ------------------------------------------------------------------------------------------------------------------ |
| **Active**     | SandRun peut créer des bacs à sable.                                                                               |
| **Non valide** | OwnSand a refusé la clé enregistrée, par exemple parce qu’elle a été révoquée. SandRun ne démarre aucun exécuteur. |

Lorsque la liaison est **Non valide**, toutes les pages affichent le message **La distribution des demandes est interrompue**. Les nouvelles demandes et celles qui sont déjà en attente restent dans la file jusqu’à l’expiration de leur délai d’attente maximal. Remplacez la clé pour reprendre la distribution.

## Remplacer la clé API

Remplacez la clé si elle a été révoquée, lorsqu’une personne qui la connaissait quitte l’organisation ou à intervalles réguliers.

1. Créez une nouvelle clé dans la console OwnSand.
2. Dans la console SandRun, ouvrez **Intégrations** et sélectionnez **Remplacer la clé API**. Saisissez la nouvelle clé et sélectionnez **Remplacer la clé**.
3. Vérifiez que la liaison est **Active**.
4. Révoquez l’ancienne clé dans la console OwnSand.

Suivez ces étapes dans cet ordre. Les tâches en cours se poursuivent lorsque vous remplacez la clé. Si vous révoquez d’abord l’ancienne clé, les commandes et les transferts de fichiers des sessions de développement échouent jusqu’à ce que vous saisissiez la nouvelle clé.

Vous ne pouvez pas changer l’organisation OwnSand associée à une liaison de cette manière. Pour utiliser une autre organisation OwnSand, supprimez la liaison et créez-en une nouvelle.

## Supprimer la liaison

**Avertissement :** cette opération interrompt toutes les tâches de l’organisation. SandRun met fin à toutes les demandes en attente, en cours de démarrage ou en cours d’exécution, et supprime tous les exécuteurs ainsi que la clé API enregistrée.

1. Ouvrez **Intégrations** et sélectionnez **Supprimer l’association**. Confirmez l’opération.
2. Dans la console OwnSand, révoquez la clé API qu’utilisait SandRun.

SandRun supprime les bacs à sable avant de supprimer la liaison. Si un appareil est hors ligne, la suppression de la liaison peut échouer et un message peut indiquer que la suppression des bacs à sable est en attente. Réessayez lorsque l’appareil est de nouveau en ligne.

Vos profils d’exécuteur, vos installations GitHub et vos intégrations d’agents sont conservés. Les profils qui utilisent un modèle conservent l’identifiant du modèle de l’ancienne organisation OwnSand. Modifiez donc ces profils avant d’utiliser une nouvelle liaison.

## Comment SandRun utilise les appareils

- OwnSand sélectionne l’appareil pour chaque exécuteur. SandRun ne peut pas sélectionner un appareil par son nom.
- SandRun comptabilise les ressources de tous les bacs à sable de l’organisation OwnSand, y compris ceux créés par des utilisateurs ou d’autres programmes. SandRun ne supprime jamais les bacs à sable qu’il n’a pas créés.
- Vous pouvez modifier les limites des appareils et la surallocation des vCPU dans la console OwnSand. SandRun affiche ces paramètres dans la section **Parc d’appareils** de la page **Vue d’ensemble**.
- Dans OwnSand, les bacs à sable des exécuteurs portent les étiquettes `sandrun.organization-id`, `sandrun.runner-id` et `sandrun.runner-profile-id`.

**Avertissement :** les membres de l’organisation OwnSand peuvent exécuter des commandes dans tous les bacs à sable, y compris ceux des exécuteurs SandRun. N’accordez l’accès à OwnSand qu’aux personnes autorisées à voir l’ensemble des tâches.

## Étapes suivantes

- [Images d’exécuteur](/fr/guide/sandrun/images)
- [Profils d’exécuteur](/fr/guide/sandrun/profiles)
