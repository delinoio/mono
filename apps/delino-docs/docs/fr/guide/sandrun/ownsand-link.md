# Utiliser les appareils OwnSand

SandRun utilise les appareils OwnSand de la même organisation. Vous n’avez pas à fournir de clé API OwnSand à SandRun.

Connectez-vous à [Delino Console](https://console.delino.io). Votre organisation personnelle est créée automatiquement. Sélectionnez l’organisation propriétaire des appareils.

Le propriétaire administre tous les produits. Dans **Paramètres** → **Autorisations**, il accorde aux autres membres, y compris aux administrateurs de l’organisation, un accès par produit.

1. Associez le compte de facturation dans Delino Accounts et ajoutez un appareil dans OwnSand. Consultez le [démarrage rapide d’OwnSand](/fr/guide/ownsand/quickstart) et [Comptes et facturation](/fr/guide/accounts-billing).
2. Ouvrez **SandRun** → **Vue d’ensemble** et vérifiez le parc d’appareils.

## Comment SandRun utilise les appareils

- OwnSand sélectionne l’appareil pour chaque exécuteur. SandRun ne peut pas sélectionner un appareil par son nom.
- SandRun comptabilise les ressources de tous les bacs à sable de l’organisation OwnSand, y compris ceux créés par des utilisateurs ou d’autres programmes. SandRun ne supprime jamais les bacs à sable qu’il n’a pas créés.
- Vous pouvez modifier les limites des appareils et la surallocation des vCPU dans la console OwnSand. SandRun affiche ces paramètres dans la section **Parc d’appareils** de la page **Vue d’ensemble**.
- Les bacs à sable des exécuteurs sont séparés des vôtres. OwnSand ne les affiche pas, et les membres comme les clés API de l’organisation ne peuvent pas y exécuter de commandes.

**Avertissement :** une personne disposant d’un accès administrateur à un appareil peut lire le contenu des bacs à sable qui s’y trouvent, y compris ceux des exécuteurs SandRun. N’accordez cet accès qu’aux personnes autorisées à voir l’ensemble des tâches.

## Étapes suivantes

- [Images d’exécuteur](/fr/guide/sandrun/images)
- [Profils d’exécuteur](/fr/guide/sandrun/profiles)
