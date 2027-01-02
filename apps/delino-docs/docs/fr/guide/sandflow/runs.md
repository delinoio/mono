# Examiner et rétablir les exécutions

Ouvrez **Exécutions**, sélectionnez l’exécution et développez l’étape concernée dans **Chronologie**. Comparez les tentatives, les horaires, les appareils, les erreurs et les résultats. Vérifiez les étapes parallèles et les sous-étapes associées. **Ouvrir la conversation** ouvre la session SandCrew dans l’organisation utilisée pour cette tentative.

## En attente d’une saisie ou de capacité disponible

Vérifiez l’heure du prochain réveil pour un minuteur ou une interrogation en attente. Si des tâches sont dans la file d’attente, vérifiez la [capacité des exécuteurs](/fr/guide/sandrun/queue). Pour une demande d’approbation, examinez le message et approuvez ou rejetez la demande. Pour un événement, sélectionnez précisément l’étape en attente et utilisez **Envoyer l’événement** avec des données JSON valides. Une exécution ayant atteint un état final ne peut plus accepter de données d’entrée.

## Une étape est en pause

1. Vérifiez l’erreur et les éventuelles données de sortie capturées. Un code de sortie non nul, un dépassement du délai imparti, une sortie manquante ou une sortie de plus de 512 Kio peuvent faire échouer une commande. La sortie d’un agent est également limitée à 512 Kio. Si le script ne démarre pas, vérifiez SJE sur l’image Linux.
2. Vérifiez si une action externe a déjà eu lieu. Si vous pouvez la répéter sans risque, choisissez **Réessayer** sur l’étape en pause. Les étapes parallèles qui ont réussi ne sont pas répétées.
3. Si l’action a réussi, choisissez plutôt **Fournir le résultat**. Fournissez le résultat vérifié au format JSON, dans la limite de 64 Kio. Par exemple, une commande réussie peut renvoyer `{"exitCode":0,"stdout":"Linux","stderr":""}`. Pour un agent, le champ `text` doit être non vide et le champ `sessionId` doit être vide. L’historique conserve l’échec et indique que la nouvelle tentative est manuelle.

Vous ne pouvez pas saisir de décision à la place d’un gestionnaire ou d’un script. Si la [réexécution](/fr/guide/sandflow/typescript) échoue parce que le code n’est pas déterministe, corrigez le flux de travail et lancez une nouvelle exécution. Les modifications ne changent pas la définition d’une exécution en cours. **Annuler l’exécution** empêche l’envoi de nouvelles tâches, mais n’arrête pas les tâches déjà soumises et ne peut pas annuler les effets externes.

## Obtenir de l’aide

Si le problème persiste, envoyez un e-mail à [support@delino.io](mailto:support@delino.io). Indiquez les identifiants du workflow et de l’exécution, l’étape en échec et le message d’erreur. N’incluez pas d’identifiants, de secrets ni d’entrées privées du workflow. Consultez [Obtenir de l’aide](/fr/guide/getting-started#get-help) pour les recommandations générales.
