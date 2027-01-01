# Déclencheurs et mémoire

## Choisir quand démarrer une exécution

Modifiez un flux de travail et vérifiez l’organisation, le profil Linux et l’agent. Laissez les deux champs de déclenchement vides pour autoriser uniquement les démarrages manuels. Vous pouvez toujours démarrer une exécution manuellement lorsque les déclencheurs sont activés.

- **Intervalle en secondes :** Saisissez un intervalle de 60 à 31 536 000 secondes (365 jours). En cas de retard, le planificateur regroupe les intervalles manqués en un seul démarrage planifié. Si une exécution du workflow est en cours, en attente d’une saisie ou d’une approbation, ou en pause, le planificateur consigne le démarrage comme ignoré et effectue une nouvelle vérification à l’intervalle suivant. Les démarrages manuels et sur événement restent possibles tant qu’une exécution précédente n’est pas terminée.
- **Événement de départ :** saisissez un nom. Une requête `StartRun` authentifiée doit spécifier ce même nom. Attribuez à chaque envoi son propre identifiant de requête, un UUID v7 en minuscules, et réutilisez-le si vous réessayez le même envoi. Cette requête démarre une exécution. En revanche, l’action **Envoyer l’événement** dans la [chronologie](/fr/guide/sandflow/runs) permet de répondre à une étape d’une exécution en cours.

La planification n’accorde pas l’autorisation d’exécuter des commandes. Le gestionnaire d’un objectif dispose d’un accès en lecture seule et vous demande votre accord avant de lancer des commandes ou des agents, sauf si vous activez explicitement la délégation sans supervision. Vérifiez d’abord les contraintes et les autorisations associées aux tâches déléguées. Pour un script, ajoutez des [appels d’approbation](/fr/guide/sandflow/typescript) partout où une décision est nécessaire.

## Conserver le contexte entre les exécutions

Ouvrez **Mémoire** et enregistrez une note en Markdown, par exemple la date du dernier rapport. N’y incluez aucun secret. Seuls les flux de travail à objectif reçoivent la note, pas les flux TypeScript. Chaque exécution démarre avec une copie de la définition et de la mémoire. Les modifications que vous y apportez s’appliquent aux exécutions futures. Le gestionnaire de l’objectif lit la note et peut la remplacer à la fin de l’exécution si la révision n’a pas changé.

Effectuez une recherche dans l’**Historique des versions** pour retrouver une valeur antérieure. Si quelqu’un a modifié la révision dans un autre onglet, copiez vos modifications locales avant d’abandonner le brouillon, puis réappliquez-les au nouveau texte. L’action **Supprimer la mémoire** supprime toutes les révisions. Vous ne pouvez pas enregistrer un document vide. Les exécutions existantes conservent leurs données.

Les noms de flux de travail et de déclencheur sont limités à 200 octets chacun en UTF-8, le code source à 128 Kio et les contraintes à 16 Kio. Chaque entrée JSON et chaque document de mémoire sont limités à 64 Kio. Les recherches dans les révisions sont limitées à 512 octets.
