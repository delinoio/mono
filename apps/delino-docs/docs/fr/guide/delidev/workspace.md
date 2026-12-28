# Travailler dans DeliDev

La barre latérale contient **Boîte de réception**, **Sessions**, **Flux de travail**, **Calcul**, **Environnements**, **Administration**, **Compte et facturation** et **Réglages**. Appuyez sur `⌘K` ou `Ctrl+K` pour rechercher une vue ou une organisation.

## Traiter la boîte de réception

La **Boîte de réception** rassemble ce qui requiert votre attention dans l’organisation sélectionnée :

- Les sessions SandCrew qui nécessitent votre intervention, qui sont en cours de mise en pause ou qui sont en pause. Ouvrez une session pour répondre, ou reprenez une session en pause.
- Les étapes d’approbation SandFlow. Sélectionnez **Approuver** ou **Rejeter**.
- Les demandes SandRun en échec ou expirées.
- Les invitations à des organisations. Collez l’identifiant ou le lien de l’invitation pour l’accepter.

## Répondre à un agent

La vue **Sessions** affiche uniquement vos sessions. Sélectionnez **Nouvelle session**, choisissez Claude Code ou OpenAI Codex, un profil d’exécuteur autorisé et les autorisations, puis saisissez le premier message. **Autoriser automatiquement** est sélectionné au départ. Choisissez **Demander avant d’exécuter les outils** pour répondre vous-même à chaque demande d’autorisation. [Vérifiez d’abord ce que le bac à sable peut lire](/fr/guide/sandcrew/secrets). S’il n’existe aucun profil d’exécuteur, consultez le [guide de configuration de SandCrew](/fr/guide/sandcrew/setup).

Ouvrez une session pour lire les messages, vérifier les appels d’outils et les modifications de fichiers, et répondre aux demandes d’autorisation en attente. Envoyez un message ou une décision pour [reprendre une session en pause](/fr/guide/sandcrew/sessions). Le bouton **Arrêter** fonctionne aussi lorsqu’un agent attend une autorisation.

## Exécuter un agent local {#local-agents}

L’application de bureau peut exécuter un agent de programmation installé sur votre ordinateur, avec la connexion propre à cet agent. Vous n’avez pas besoin de vous connecter à Delino. Ouvrez **Sessions** et sélectionnez **Agents locaux**, ou sélectionnez **Utiliser les agents locaux sans connexion** sur l’écran de connexion. Ajoutez un dossier autorisé, choisissez un [agent pris en charge par BYOA](/fr/guide/byoa/agents), saisissez la tâche et sélectionnez **Exécuter localement**. Répondez dans l’application aux demandes d’autorisation de l’agent.

## Vérifier une exécution

Ouvrez la vue **Calcul** pour consulter les demandes SandRun, y compris celles qui sont terminées. Pour annuler une demande dans la file d’attente, sélectionnez **Annuler la demande** et confirmez. SandRun ne lui attribuera alors aucun exécuteur. S’il s’agit d’une tâche GitHub Actions, annulez-la également dans GitHub. Consultez la section [Gérer la file d’attente](/fr/guide/sandrun/queue). La vue **Calcul** gère aussi les sessions de développement, les profils d’exécuteur, les intégrations et les clés API.

## Gérer un bac à sable

Ouvrez la vue **Environnements** pour gérer les appareils, les [bacs à sable OwnSand](/fr/guide/ownsand/sandboxes), les instantanés, les modèles, les jetons d’inscription et les clés API. Vous pouvez mettre en pause un bac à sable en cours d’exécution ou reprendre un bac à sable en pause. Gérez les sessions de programmation depuis la vue **Sessions**, et non depuis la liste des bacs à sable.

## Exécuter un flux de travail

Ouvrez **Flux de travail** pour créer et exécuter des [flux de travail SandFlow](/fr/guide/sandflow), suivre les étapes de chaque exécution, approuver ou rejeter une étape en attente et ajouter des entrées à la mémoire du flux.

## Gérer votre équipe et la facturation

La vue **Administration** gère les membres, les invitations, les paramètres de l’équipe, les identifiants et les secrets SandCrew, ainsi que la politique SandCrew. Seul le propriétaire peut modifier [l’accès aux produits](/fr/guide/getting-started/console). DeliDev n’envoie pas les invitations par e-mail : copiez l’identifiant de l’invitation et transmettez-le à votre collaborateur. La vue **Compte et facturation** gère votre profil et les [comptes de facturation](/fr/guide/accounts-billing), dont l’abonnement, les recharges et les factures.

## Retrouver une vue ou une organisation manquante

S’il manque une vue dans la barre latérale, vous ne pouvez pas utiliser ce produit dans l’organisation sélectionnée. Changez d’organisation ou demandez au propriétaire [l’accès au produit](/fr/guide/getting-started/console). S’il manque une organisation, vérifiez avec quel compte vous êtes connecté.
