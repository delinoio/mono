# Delino Console

Connectez-vous à [Delino Console](https://console.delino.io) pour choisir une organisation et ouvrir un produit. Delino crée automatiquement une organisation personnelle pour vous. Les liens suivants ouvrent toujours votre organisation personnelle, même si vous avez travaillé en équipe lors de votre dernière session :

- [OwnSand](https://console.delino.io/products/ownsand) pour les appareils et les bacs à sable.
- [SandRun](https://console.delino.io/products/sandrun) pour les profils d’exécuteur, GitHub Actions et les sessions de développement.
- [SandCrew](https://console.delino.io/products/sandcrew) pour les sessions de programmation et les identifiants des agents.
- [SandFlow](https://console.delino.io/products/sandflow) pour les flux de travail et leurs exécutions.
- [Gateway Cloud](https://console.delino.io/products/gateway) pour les passerelles hébergées et hybrides. Une [passerelle autohébergée](/fr/guide/gateway) possède sa propre console et ses propres utilisateurs.

## Accorder l’accès à un membre de votre équipe

1. Sélectionnez l’équipe ou choisissez **Créer une organisation**. La personne qui crée l’organisation en devient propriétaire. Enregistrez votre travail avant de changer d’organisation. Le changement d’organisation entraîne le rechargement de la console.
2. Dans **Paramètres** → **Membres**, le propriétaire ou un administrateur de l’organisation saisit l’adresse e-mail de la personne à inviter et lui communique le lien d’invitation en privé. Le destinataire se connecte avec cette adresse e-mail principale vérifiée et accepte l’invitation dans un délai de sept jours.
3. Dans **Paramètres** → **Autorisations**, le propriétaire accorde l’accès à chaque produit nécessaire. Seul le propriétaire dispose automatiquement des droits d’administrateur sur tous les produits. Un administrateur de l’organisation doit lui aussi obtenir des autorisations d’accès aux produits.
4. Demandez au destinataire de sélectionner l’équipe et d’ouvrir le produit depuis le catalogue de l’équipe. Si des ressources manquent, vérifiez le compte, l’organisation et l’autorisation d’accès avant de créer une deuxième ressource.

Par exemple, accordez à un développeur l’accès à SandCrew pour qu’il puisse utiliser un exécuteur autorisé. L’équipe peut [préparer les appareils et les profils](/fr/guide/sandcrew/setup) dans la même organisation sans partager de clé API OwnSand ni accorder de droits d’administration sur les appareils.

## Ajouter la console à l’écran d’accueil {#home-screen}

Vous pouvez installer Delino Console depuis le menu **Installer** ou **Ajouter à l’écran d’accueil** de votre navigateur. L’icône ouvre la console dans sa propre fenêtre, sur sa page de départ, même si vous l’avez installée depuis la page d’un produit ou un lien d’invitation. Une connexion réseau reste nécessaire et vous vous connectez comme d’habitude.

## Gérer les membres et la facturation

Un administrateur de l’organisation peut inviter et retirer des membres ordinaires. Le propriétaire peut également modifier les rôles, transférer la propriété, renommer l’équipe ou la supprimer. Si vous êtes propriétaire d’une équipe, transférez-en la propriété avant de la quitter. Vérifiez d’abord les [conséquences sur la facturation d’OwnSand](/fr/guide/ownsand/organizations). Si OwnSand, SandRun, SandFlow et Gateway Cloud sont associés à un compte de facturation, [dissociez-les](/fr/guide/accounts-billing#change-link) avant de transférer la propriété ou de supprimer l’équipe.

Utilisez [Delino Accounts](https://accounts.delino.io) pour gérer votre compte personnel et vos comptes de facturation. Une invitation à rejoindre une équipe n’est pas une [invitation à rejoindre un compte de facturation](/fr/guide/accounts-billing/members). La simple ouverture des paramètres de facturation ne suffit pas à [associer un compte de facturation](/fr/guide/accounts-billing#set-up-billing).
