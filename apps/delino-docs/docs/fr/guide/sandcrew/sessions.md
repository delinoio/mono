# Gérer les sessions

Ouvrez **Sessions** → **Mes sessions** et sélectionnez un libellé. La vue **Toutes les sessions** affiche également les libellés, les propriétaires, les fournisseurs, les états et les horaires des sessions des autres membres. Vous seul pouvez lire votre transcription et contrôler votre session, même si un autre membre est administrateur.

## Superviser un tour

Dans les options de la discussion, sous **Autorisations**, remplacez **Autoriser automatiquement** par **Demander avant d’exécuter les outils** pour examiner les prochaines demandes. Vérifiez l’action proposée et choisissez l’une des réponses proposées par l’agent. La transcription consigne également les approbations automatiques. Une demande de confirmation ne constitue pas une barrière de sécurité : c’est le bac à sable qui limite les ressources auxquelles le code peut accéder.

Utilisez les commandes de sélection du modèle et du mode de l’agent lorsqu’elles sont disponibles. Une session en lecture seule applique une politique fixe et ne permet pas de choisir les autorisations ni le mode. **Arrêter** interrompt le tour, mais pas la session. Cette action n’annule pas les modifications déjà effectuées.

Pour recevoir les notifications du navigateur, activez-les dans **Paramètres** et accordez l’autorisation au navigateur. Ce choix s’applique à votre compte dans toutes les organisations pour ce navigateur. Répétez l’opération dans chaque navigateur que vous utilisez.

## Reprendre une session en pause

Une fois le [délai de mise en pause](/fr/guide/sandcrew/setup) écoulé, une session en attente de votre prochain message ou d’une décision de votre part concernant une demande d’autorisation se met en pause. Elle continue d’occuper de l’espace disque. Un appareil qui enregistre l’état de la mémoire sur disque libère des ressources processeur et mémoire. Les autres appareils conservent la machine en pause en mémoire.

Envoyez un message ou répondez à la demande en attente. Si la mise en pause est encore en cours, SandCrew enregistre votre saisie et demande la reprise de la session une fois la mise en pause terminée. **Reprise en file d’attente** signifie que l’appareil d’origine doit disposer de ressources libres. Il est inutile de renvoyer le message.

## Conserver votre travail ou recommencer

Une session n’a pas de durée de vie maximale fixe, mais les sessions en pause peuvent expirer. Enregistrez vos fichiers en dehors du bac à sable avant l’heure de suppression prévue. À l’expiration du délai de conservation, SandCrew supprime le bac à sable et met fin à la session.

Une session terminée conserve sa transcription. Sélectionnez **Démarrer une nouvelle session à partir de la transcription** et décrivez la suite du travail à effectuer. Le nouvel espace de travail contient le fichier `.sandcrew/previous-session.md`, qui regroupe les messages, les plans, les titres des outils, les modifications et l’historique des autorisations, mais pas les fichiers d’origine ni les sorties brutes des outils. Récupérez à nouveau le travail enregistré depuis le dépôt.

**Supprimer la session** efface définitivement la session et sa transcription. N’utilisez pas cette commande pour mettre votre travail en pause.
