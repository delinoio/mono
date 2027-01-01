# SandFlow

SandFlow exécute une séquence de commandes, de conversations avec des agents et de prises de décision. Utilisez un objectif lorsque vous souhaitez qu’un agent choisisse l’étape suivante. Utilisez TypeScript lorsque vous avez besoin d’un ordre précis ou d’une règle de décision que vous pouvez examiner.

## Exécuter un premier flux de travail

1. Ouvrez [SandFlow](https://console.delino.io/products/sandflow) pour un usage personnel ou sélectionnez l’équipe dans [Delino Console](https://console.delino.io). Demandez au propriétaire de vous donner accès au produit. SandFlow ne lance des exécutions que si l’organisation est associée à un compte de facturation disposant d’un abonnement actif et de crédit : [configurez la facturation](/fr/guide/accounts-billing#set-up-billing) au préalable. Chaque étape réussie de commande, d’agent, de tour de suivi, de provisionnement de bac à sable, d’exécution dans un bac à sable ou d’instantané coûte 1 crédit, et le stockage des exécutions archivées coûte 30 crédits par Gio pour 730 heures. Utilisez un [profil de session de développement Linux](/fr/guide/sandrun/profiles) disposant de ressources dans OwnSand. Pour travailler avec un agent, [autorisez le profil et connectez un fournisseur](/fr/guide/sandcrew/setup).
2. Sélectionnez **Nouveau**. Nommez le flux de travail, sélectionnez le mode objectif et choisissez le profil et l’agent. Saisissez « Indiquez le système d’exploitation de l’exécuteur » comme objectif et « Utilisez uniquement uname -s » comme contrainte.
3. Laissez la délégation sans supervision désactivée et les deux champs de déclenchement vides. Sélectionnez **Enregistrer**. Saisissez `{}` comme entrée JSON et sélectionnez **Lancer**.
4. Ouvrez l’exécution, vérifiez les actions proposées et n’approuvez que la commande attendue. Examinez la sortie dans la chronologie. Si vous rejetez une proposition, le lot correspondant est ignoré et la décision est transmise au gestionnaire.

Dans l’organisation sélectionnée, vous seul avez accès au flux de travail, à la mémoire et à l’historique. Même les administrateurs du produit n’y ont pas accès. Les actions sont exécutées avec vos autorisations sur les appareils de l’organisation. La fermeture de l’onglet n’interrompt pas l’exécution.

- [Écrivez un flux de travail en TypeScript](/fr/guide/sandflow/typescript) avec des décisions explicites et des étapes parallèles.
- [Configurez les déclencheurs et la mémoire](/fr/guide/sandflow/triggers) pour les tâches récurrentes.
- [Examinez et reprenez les exécutions](/fr/guide/sandflow/runs) sans répéter une action déjà effectuée.
