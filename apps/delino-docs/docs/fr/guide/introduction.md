# Introduction

Delino crée des outils de développement pour les équipes qui exécutent des charges de travail d’IA, des sandboxes et des tâches de CI sur leur propre matériel.

## Produits

| Produit                             | Utilité                                                                                                                                                     |
| ----------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/fr/guide/gateway) | Fournit aux applications un point de terminaison unique pour vos fournisseurs de modèles. Vous gérez les routes, les clés et les budgets.                   |
| [OwnSand](/fr/guide/ownsand)        | Transforme vos appareils Linux, macOS et Windows en un cloud privé de sandboxes.                                                                            |
| [SandRun](/fr/guide/sandrun)        | Exécute des tâches GitHub Actions, des sessions d’agents de programmation et des sessions de développement sur les appareils de votre organisation OwnSand. |

## Comment les produits fonctionnent ensemble

- Delino Gateway fonctionne seul. Vous l’hébergez, et il ne nécessite pas de compte Delino.
- OwnSand exécute chaque sandbox sous forme de machine virtuelle sur l’un de vos appareils. Delino héberge le plan de contrôle, qui sélectionne un appareil et gère les accès.
- SandRun utilise OwnSand. Il gère une seule file d’attente pour tout son travail : une tâche de CI et une session d’agent peuvent donc utiliser les mêmes appareils.

## Où restent vos données

- Une instance auto-hébergée de Delino Gateway conserve sa base de données, les identités et les identifiants des fournisseurs dans votre installation.
- Les disques des sandboxes et les snapshots locaux restent sur vos appareils. Un snapshot ne quitte un appareil que lorsque vous l’exportez.
- OwnSand envoie la sortie des commandes et le contenu des fichiers directement entre votre ordinateur et l’appareil lorsque le réseau le permet. Sinon, un relais Delino les transmet sans les stocker.

## Code source et licences

Le code source se trouve dans le dépôt [delinoio/mono](https://github.com/delinoio/mono). Delino Gateway, les outils en ligne de commande et les SDK utilisent la licence Apache License 2.0. Les serveurs hébergés, l’agent d’appareil OwnSand et son programme auxiliaire pour le système invité utilisent la Functional Source License (`FSL-1.1-ALv2`).

## Étape suivante

Consultez [Premiers pas](/fr/guide/getting-started) pour choisir un produit.
