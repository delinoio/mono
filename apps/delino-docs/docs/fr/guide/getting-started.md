# Premiers pas

Choisissez le produit adapté à votre besoin, puis préparez votre compte et votre matériel.

## Choisir un produit

| Besoin                                                                                                    | Produit                                                                 |
| --------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------- |
| Envoyer des requêtes à des modèles via un point de terminaison unique                                     | [Delino Gateway](/fr/guide/gateway)                                     |
| Créer des sandboxes isolées sur vos appareils                                                             | [OwnSand](/fr/guide/ownsand)                                            |
| Exécuter des tâches de CI, des agents de programmation ou des sessions de développement sur des appareils | D’abord [OwnSand](/fr/guide/ownsand), puis [SandRun](/fr/guide/sandrun) |

## Vérifier les prérequis

| Produit        | Compte Delino | Compte de facturation | Autres prérequis                                         |
| -------------- | ------------- | --------------------- | -------------------------------------------------------- |
| Delino Gateway | Non           | Non                   | Un hôte Linux et une base de données PostgreSQL          |
| OwnSand        | Oui           | Oui                   | Un appareil compatible avec la virtualisation matérielle |
| SandRun        | Oui           | Via OwnSand           | Une organisation OwnSand avec au moins un appareil       |

La page [Comptes et facturation](/fr/guide/accounts-billing) décrit le compte de facturation et les tarifs.

## Se connecter

1. Ouvrez la [console OwnSand](https://ownsand.delino.io) ou la [console SandRun](https://sandrun.delino.io).
2. Sélectionnez **Se connecter avec Delino**. Le même compte fonctionne dans les deux consoles.
3. Créez une organisation. Si un administrateur vous a invité, ouvrez plutôt le lien d’invitation.

## Télécharger les outils en ligne de commande

Chaque outil a ses propres versions sur GitHub :

- [Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)
- [CLI OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)
- [Agent d’appareil OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)
- [CLI SandRun](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)

Téléchargez le fichier correspondant à votre système d’exploitation et `SHA256SUMS` depuis la même version. Sous Linux, vérifiez le téléchargement avant de l’utiliser :

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

## Obtenir de l’aide

Pour signaler un problème, [ouvrez un ticket GitHub](https://github.com/delinoio/mono/issues/new). Indiquez la version, le résultat attendu et le résultat obtenu. N’incluez ni identifiants ni données privées.
