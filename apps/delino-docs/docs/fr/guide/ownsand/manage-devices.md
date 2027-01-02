# Gérer les appareils

Le propriétaire et les [administrateurs](/fr/guide/ownsand/organizations#roles) d’OwnSand peuvent définir les limites d’un appareil, contrôler ses mises à jour et le supprimer. Toute personne ayant accès à OwnSand peut consulter la liste des appareils.

## États des appareils

La liste des appareils dans la console et la commande `delino ownsand device list` affichent les états suivants :

| État       | Signification                                                                                                                     |
| ---------- | --------------------------------------------------------------------------------------------------------------------------------- |
| En ligne   | L’agent est connecté. L’appareil peut recevoir des bacs à sable si ses limites le permettent                                      |
| Hors ligne | L’agent n’est pas connecté. Ses bacs à sable s’affichent comme **Inaccessible** et l’appareil ne reçoit aucun nouveau bac à sable |
| Supprimé   | L’appareil a été supprimé de l’organisation                                                                                       |

OwnSand marque un appareil comme hors ligne lorsque sa connexion se ferme ou 45 secondes après le dernier message de l’agent. La page de l’appareil indique également la capacité de l’hôte, les systèmes d’exploitation invités pris en charge et l’heure du dernier contact. `delino ownsand device list` et `delino ownsand device get` affichent aussi la charge en direct de l’hôte (`CPU_BUSY`, `AVAILABLE_MEMORY`) et indiquent si les nouvelles tâches sont mises en pause localement (`NEW_WORK_PAUSED`).

Lorsqu’un appareil est hors ligne, ses bacs à sable peuvent continuer à fonctionner. L’agent fait respecter leurs limites de durée même sans connexion. Lorsque l’appareil se reconnecte, OwnSand affiche l’état réel de chaque bac à sable.

## Définir les limites {#limits}

Les limites correspondent au total des ressources que les bacs à sable de l’appareil peuvent utiliser ensemble. Les limites d’un nouvel appareil sont fixées à 0. Il n’exécute donc aucun bac à sable.

1. Dans la console, ouvrez **Appareils** et sélectionnez l’appareil.
2. Dans **Limites**, modifiez les valeurs.
3. Sélectionnez **Enregistrer les limites**.

| Limite                           | Signification                                                                                      |
| -------------------------------- | -------------------------------------------------------------------------------------------------- |
| **Limite de vCPU**               | Nombre total de vCPU. Un même bac à sable ne peut jamais disposer de plus de vCPU que cette valeur |
| **Limite de mémoire (Mio)**      | Quantité totale de mémoire                                                                         |
| **Limite d’espace disque (Gio)** | Taille totale des disques des bacs à sable                                                         |
| **Surallocation de vCPU**        | De 100 % à 400 % par pas de 25 %. OwnSand peut allouer ce pourcentage de la limite de vCPU         |

- Choisissez des limites qui laissent suffisamment de mémoire et d’espace disque au système d’exploitation de l’appareil. OwnSand ne compare pas vos limites à la capacité de l’hôte.
- Les instantanés et les images de base ne sont pas pris en compte dans la limite de disque, mais ils occupent de l’espace disque. En plus de la limite, OwnSand vérifie l’espace disque disponible indiqué par l’appareil.
- Utilisez la surallocation lorsque les bacs à sable sont inactifs la plupart du temps, par exemple dans le cas d’agents de programmation qui attendent la réponse d’un modèle. Vous ne pouvez pas surallouer la mémoire ni le disque.
- Vous pouvez fixer une limite inférieure à l’utilisation actuelle. Les bacs à sable existants continuent de fonctionner et l’appareil ne reçoit aucun nouveau bac à sable tant que les ressources disponibles ne sont pas suffisantes.
- Les bacs à sable mobilisent des ressources pendant leur création, leur exécution, leur mise en pause ou leur suppression. Un bac à sable en pause conserve ses vCPU et sa mémoire, sauf si l’agent [enregistre sa mémoire sur le disque](/fr/guide/ownsand/sandboxes#pause). Les bacs à sable non réclamés des pools préchauffés sont également comptabilisés dans les limites de l’appareil et cèdent la place aux charges de travail ordinaires.

## Vider un appareil {#drain}

La console et la CLI ne proposent pas de bouton distant pour désactiver un appareil (les applications de bureau locales, telles que Lino, peuvent mettre en pause les nouvelles tâches localement sur l’appareil). Pour empêcher l’arrivée de nouveaux bacs à sable à distance, fixez les limites à 0 :

1. Notez les limites actuelles.
2. Fixez les limites de vCPU, de mémoire et de disque à `0`, puis enregistrez-les. Les nouveaux bacs à sable sont affectés à d’autres appareils.
3. Attendez que les bacs à sable se terminent ou supprimez-les. Filtrez la liste des bacs à sable par appareil pour les voir. La liste n’affiche pas les bacs à sable créés par SandRun. Attendez qu’ils se terminent ou annulez leurs tâches dans SandRun.
4. Effectuez les opérations de maintenance.
5. Rétablissez les valeurs précédentes des limites.

**Avertissement :** L’arrêt ou le redémarrage de l’agent, de même que le redémarrage de l’ordinateur, met fin à tous les bacs à sable, sauf à ceux qui sont en pause et dont [l’état de la mémoire a été intégralement enregistré](/fr/guide/ownsand/sandboxes#pause). Les bacs à sable perdus affichent l’état **Échec** avec le motif **Perdu sur l’appareil**. Les instantanés sont conservés.

## Mettre à jour l’agent {#updates}

L’agent peut se mettre à jour automatiquement. Il télécharge une version signée, vérifie la signature et l’empreinte de hachage, puis installe la version lorsque l’appareil est inactif. Tout bac à sable bloque la mise à jour, sauf s’il est en pause et que l’état de sa mémoire a été intégralement enregistré. Les transferts et les restaurations d’instantanés bloquent également l’installation. Le service démarre ensuite la nouvelle version.

La politique de l’organisation détermine la version que reçoivent les appareils. Le propriétaire ou un administrateur peut la modifier dans **Paramètres** → **Général et politique** → **Politique de version de l’agent** :

| Mode de mise à jour              | Effet                                                                                                                                        |
| -------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| **Suivre la version par défaut** | Les appareils installent la version par défaut choisie par OwnSand. Ce mode est celui par défaut. Il n’installe jamais de version antérieure |
| **Épingler une version**         | Les appareils installent la version que vous indiquez, même si elle est antérieure                                                           |
| **Suspendre les mises à jour**   | Les appareils conservent leur version actuelle                                                                                               |

La version par défaut peut être antérieure à la dernière version publiée sur GitHub. Si une version est révoquée pour des raisons de sécurité, les appareils qui l’utilisent reçoivent la version par défaut, quel que soit le mode choisi.

La liste des appareils affiche l’état de la mise à jour à côté de la version de l’agent :

| État                                          | Signification                                                                                                       |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| **À jour**                                    | Aucune mise à jour n’est nécessaire                                                                                 |
| **Téléchargement en cours**                   | L’agent télécharge et vérifie la version                                                                            |
| **En attente d’inactivité**                   | La mise à jour est prête. L’agent l’installe lorsque l’appareil est inactif                                         |
| **Installation en cours**                     | L’agent installe la mise à jour. L’appareil ne reçoit aucun bac à sable pendant cette opération                     |
| **Échec de la mise à jour**                   | Le téléchargement, la vérification ou l’installation a échoué. Le journal de l’agent en indique la cause            |
| **Version révoquée, en attente d’inactivité** | La version est révoquée. L’appareil ne reçoit aucun nouveau bac à sable tant que la mise à jour n’est pas installée |

Si un appareil est en attente d’inactivité depuis plus de 24 heures, OwnSand ne lui envoie plus de nouveaux bacs à sable tant que la mise à jour n’est pas installée. Les bacs à sable dont la durée de vie (TTL) maximale est définie se terminent au bout de 7 jours au plus. Un bac à sable [sans durée de vie maximale](/fr/guide/ownsand/sandboxes#no-maximum-ttl) peut retarder davantage la mise à jour. Supprimez-le pour permettre à l’agent d’installer la mise à jour.

### Installer une version vous-même

Sous Linux et macOS, vous pouvez remplacer l’exécutable. Commencez par [vider l’appareil](#drain). Téléchargez ensuite la version, vérifiez son empreinte de hachage comme lors de la première installation, puis exécutez :

```sh
sudo install -m 0755 <downloaded-file> /usr/local/bin/ownsand-agent
```

Redémarrez le service à l’aide de la commande pour [Linux](/fr/guide/ownsand/linux-devices#service) ou [macOS](/fr/guide/ownsand/macos-devices#service). L’appareil reste inscrit et conserve ses images et ses instantanés.

Sous Windows, le service exécute sa propre copie de l’agent. Réinstallez le service avec le nouveau fichier. Dans PowerShell, en tant qu’administrateur :

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
.\ownsand-agent.exe service install
sc.exe start ownsand-agent
```

Si vous utilisez les [variables d’environnement](/fr/guide/ownsand/agent#environment-variables) de l’agent, définissez-les à nouveau avant d’exécuter `service install`.

## Supprimer un appareil {#remove}

1. Dans la console, ouvrez **Appareils** et sélectionnez l’appareil.
2. Dans **Retirer l’appareil**, sélectionnez **Retirer l’appareil**, puis confirmez.

La suppression d’un appareil :

- révoque ses identifiants ;
- met fin à ses bacs à sable avec le motif **Appareil retiré** ;
- supprime ses instantanés et les modèles qui les utilisent. Les instantanés exportés et ceux copiés sur un autre appareil sont conservés ;
- demande à l’agent de supprimer toutes ses données locales, y compris les images de base. Si l’appareil est hors ligne, l’agent supprime ces données lorsqu’il se reconnecte dans un délai d’un an.

Désinstallez ensuite l’agent sur l’appareil. Sous Linux :

```sh
sudo systemctl disable --now ownsand-agent
sudo rm /etc/systemd/system/ownsand-agent.service /usr/local/bin/ownsand-agent
sudo systemctl daemon-reload
```

Sous macOS :

```sh
sudo launchctl bootout system/io.delino.ownsand-agent
sudo rm /Library/LaunchDaemons/io.delino.ownsand-agent.plist /usr/local/bin/ownsand-agent
```

Sous Windows, dans PowerShell en tant qu’administrateur :

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
Remove-Item -Recurse "$env:ProgramFiles\OwnSand Agent"
```

## Réinitialiser un appareil {#reset}

La commande `ownsand-agent reset --yes` supprime tous les bacs à sable, les instantanés, les images de base et la clé de l’appareil sur la machine. Elle n’en informe pas OwnSand. Utilisez-la dans les cas suivants :

- L’appareil a été supprimé de l’organisation il y a plus d’un an ou ne peut plus se connecter.
- Vous souhaitez inscrire la machine dans une autre organisation. Supprimez-la d’abord de son organisation actuelle.

Arrêtez le service avant la réinitialisation :

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

Pour réutiliser la machine, [inscrivez-la](/fr/guide/ownsand/quickstart#enroll-the-device), installez les images de base et démarrez le service. OwnSand la considère comme un nouvel appareil. Ses limites sont donc fixées à 0.

## Étapes suivantes

- [Agent de l’appareil](/fr/guide/ownsand/agent) : commandes, variables et fichiers.
- [Dépannage](/fr/guide/ownsand/troubleshooting) : appareils hors ligne et échecs des vérifications.
