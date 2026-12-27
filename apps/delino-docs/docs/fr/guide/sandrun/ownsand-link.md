# Utiliser les appareils OwnSand

SandRun utilise les appareils OwnSand de la même organisation. Vous n’avez pas à fournir de clé API OwnSand à SandRun.

Connectez-vous à [Delino Console](https://console.delino.io). Votre organisation personnelle est créée automatiquement. Sélectionnez l’organisation propriétaire des appareils.

Le propriétaire administre tous les produits. Dans **Paramètres** → **Autorisations**, il accorde aux autres membres, y compris aux administrateurs de l’organisation, un accès par produit.

1. [OwnSand](/fr/guide/ownsand/quickstart) → [Facturation](/fr/guide/accounts-billing)
2. **SandRun** → **Vue d’ensemble**. Vérification du parc d’appareils.

## Comment SandRun utilise les appareils

- OwnSand sélectionne l’appareil pour chaque exécuteur. SandRun ne peut pas sélectionner un appareil par son nom.
- SandRun comptabilise les ressources de tous les bacs à sable de l’organisation OwnSand, y compris ceux créés par des utilisateurs ou d’autres programmes. SandRun ne supprime jamais les bacs à sable qu’il n’a pas créés.
- Vous pouvez modifier les limites des appareils et la surallocation des vCPU dans la console OwnSand. SandRun affiche ces paramètres dans la section **Parc d’appareils** de la page **Vue d’ensemble**.
- Dans OwnSand, les bacs à sable des exécuteurs portent les étiquettes `sandrun.organization-id`, `sandrun.runner-id` et `sandrun.runner-profile-id`.

**Avertissement :** les membres de l’organisation OwnSand peuvent exécuter des commandes dans tous les bacs à sable, y compris ceux des exécuteurs SandRun. N’accordez l’accès à OwnSand qu’aux personnes autorisées à voir l’ensemble des tâches.

## Étapes suivantes

- [Images d’exécuteur](/fr/guide/sandrun/images)
- [Profils d’exécuteur](/fr/guide/sandrun/profiles)
