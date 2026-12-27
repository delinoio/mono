# SandCrew

SandCrew exécute Claude Code ou OpenAI Codex dans un bac à sable sur l’un des appareils de votre organisation. Vous envoyez des messages, examinez les modifications apportées aux fichiers et répondez à l’agent dans un navigateur ou dans [DeliDev](/fr/guide/delidev). Vous n’avez pas besoin de laisser le navigateur ouvert.

## Essayer une session

1. Ouvrez [SandCrew](https://console.delino.io/products/sandcrew) pour vos travaux personnels. Pour travailler en équipe, sélectionnez d’abord l’organisation dans [Delino Console](https://console.delino.io). S’il s’agit de votre première session, [préparez un exécuteur et un identifiant du fournisseur](/fr/guide/sandcrew/setup).
2. Sélectionnez **Nouvelle session**, choisissez l’agent et vérifiez le profil de l’exécuteur. Donnez à la session un libellé visible par l’équipe. Choisissez un modèle ou un mode si l’agent vous en offre la possibilité.
3. Laissez le champ **Secrets de session** vide. Pour votre premier message, essayez « Crée un fichier nommé greeting.txt contenant Hello, puis montre-moi la modification. » Démarrez la session.
4. Attendez que l’exécuteur démarre. Examinez les appels d’outils et la modification du fichier dans la discussion. Demandez une révision ou sélectionnez **Arrêter** pour interrompre le tour en cours.

**Les nouvelles sessions approuvent automatiquement les demandes d’utilisation des outils.** Utilisez un espace de travail jetable. Le code qui s’y exécute peut lire l’identifiant du fournisseur et tous les secrets sélectionnés. Consultez [Identifiants et secrets](/fr/guide/sandcrew/secrets) avant de donner à un agent accès à un autre service.

L’espace de travail est vide au départ. SandCrew ne récupère pas de dépôt et n’ouvre pas de pull request à votre place. Indiquez à l’agent quel dépôt récupérer et où enregistrer le travail en dehors du bac à sable avant de mettre fin à la session.

- [Gérez les sessions](/fr/guide/sandcrew/sessions) pour modifier les autorisations, reprendre le travail ou réutiliser une transcription.
- [Résolvez les problèmes d’une session](/fr/guide/sandcrew/troubleshooting) si elle ne peut pas démarrer ou reprendre.
- [Utilisez SandFlow](/fr/guide/sandflow) pour combiner le travail des agents avec des commandes et des décisions.
