# Configurer un ordinateur

Utilisez **Mon ordinateur** sous macOS ou Windows pour exécuter des tâches, avec ou sans chat. Choisissez **Discuter uniquement** si vous ne pouvez pas exécuter de système invité Linux ou si cet ordinateur appartient déjà à une autre organisation. Ce choix ne modifie ni le service OwnSand existant ni les tâches qu’il exécute. L’application Linux n’a pas de vue **Mon ordinateur**. Elle propose la discussion, les souvenirs, les tâches et les synthèses, mais ne permet pas de configurer un ordinateur.

## Préparer l’organisation

1. Connectez-vous à [Delino Console](https://console.delino.io). Choisissez l’organisation dont les appareils doivent exécuter les tâches. Les autres membres d’OwnSand peuvent également utiliser cette capacité.
2. Vérifiez que vous avez accès à OwnSand, à SandRun et à SandCrew dans cette organisation. SandRun [utilise les appareils OwnSand de l’organisation](/fr/guide/sandrun/ownsand-link) : vous n’avez donc pas à connecter les deux. La configuration ne crée pas d’équipe.
3. Demandez au propriétaire de [lier le compte de facturation](/fr/guide/accounts-billing#set-up-billing). Vérifiez l’abonnement et assurez-vous que le solde est positif dans [Delino Accounts](https://accounts.delino.io). Un propriétaire ou un administrateur d’OwnSand doit enregistrer l’appareil.

## Tester l’ordinateur

Sélectionnez explicitement l’organisation. Installez ou réparez OwnSand lorsque vous y êtes invité. Vérifiez les limites avant de les accepter. Les valeurs par défaut pour un nouvel appareil sont de deux vCPU, 4 096 Mio de mémoire et 32 Gio d’espace disque. Le programme de configuration prépare l’image Linux et démarre un bac à sable temporaire sur cet ordinateur. Attendez la fin du test.

Le programme de configuration utilise le profil de session de développement Linux `lino-assistant`, avec accès réseau sortant et sans limite de durée. La configuration autorise automatiquement `lino-assistant` dans SandCrew si vous disposez des droits nécessaires ; sinon, demandez à un propriétaire ou à un administrateur SandCrew de l’autoriser. Associez votre propre [identifiant d’agent](/fr/guide/sandcrew/setup) dans SandCrew. Si la configuration s’interrompt, vérifiez l’organisation sélectionnée, l’état de l’appareil, l’image et le profil avant de réessayer. Ne remplacez pas l’enregistrement d’un appareil sans rapport avec cette configuration.

## Mettre en pause ou supprimer

Mettez l’appareil en pause pour empêcher l’exécution de nouvelles tâches, et non pour arrêter une [tâche précise](/fr/guide/lino/tasks). Par défaut, la suppression de Lino laisse OwnSand en fonctionnement. Avant de désinstaller le service, passez en revue les tâches et les données locales concernées, puis confirmez uniquement si vous souhaitez les supprimer.
