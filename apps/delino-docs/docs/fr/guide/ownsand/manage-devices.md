# Gérer les appareils

Le propriétaire et les [administrateurs](/fr/guide/ownsand/organizations#roles) OwnSand peuvent définir les limites d’un appareil, contrôler ses mises à jour et le retirer. Toute personne ayant accès à OwnSand peut voir les appareils.

## États des appareils

La liste des appareils dans la console et la commande `delino ownsand device list` affichent les états suivants :

| État       | Signification                                                                                                      |
| ---------- | ------------------------------------------------------------------------------------------------------------------ |
| En ligne   | L’agent est connecté. L’appareil peut recevoir des bacs à sable si ses limites le permettent                       |
| Hors ligne | L’agent n’est pas connecté. Ses bacs à sable apparaissent comme **Inaccessible** et il n’en reçoit pas de nouveaux |
| Retiré     | L’appareil a été retiré de l’organisation                                                                          |

OwnSand marque un appareil comme hors ligne à la fermeture de sa connexion ou 45 secondes après le dernier message de l’agent. La page de l’appareil indique également la capacité de l’hôte, les systèmes d’exploitation invités pris en charge et l’heure du dernier contact.

Lorsqu’un appareil est hors ligne, ses bacs à sable peuvent continuer à fonctionner. L’agent applique leurs limites de durée même sans connexion. Lorsque l’appareil se reconnecte, OwnSand affiche l’état réel de chaque bac à sable.

## Définir les limites {#limits}

Les limites correspondent au total des ressources que tous les bacs à sable de l’appareil peuvent utiliser ensemble. Les limites d’un nouvel appareil sont fixées à 0. Il n’exécute donc aucun bac à sable.

1. Dans la console, ouvrez **Appareils** et sélectionnez l’appareil.
2. Dans **Limites**, modifiez les valeurs.
3. Sélectionnez **Enregistrer les limites**.

| Limite                           | Signification                                                                                 |
| -------------------------------- | --------------------------------------------------------------------------------------------- |
| **Limite de vCPU**               | Nombre total de vCPU. Un bac à sable ne peut jamais disposer de plus de vCPU que cette valeur |
| **Limite de mémoire (Mio)**      | Quantité totale de mémoire                                                                    |
| **Limite d’espace disque (Gio)** | Taille totale des disques des bacs à sable                                                    |
| **Surallocation de vCPU**        | De 100 % à 400 % par pas de 25 %. OwnSand peut allouer ce pourcentage de la limite de vCPU    |

- Choisissez des limites qui laissent suffisamment de mémoire et d’espace disque au système d’exploitation de l’appareil. OwnSand ne compare pas vos limites à la capacité de l’hôte.
- Les instantanés et les images de base ne sont pas comptabilisés dans la limite de disque, mais ils occupent de l’espace disque. En plus de la limite, OwnSand vérifie l’espace disque libre signalé par l’appareil.
- Utilisez la surallocation lorsque les bacs à sable sont inactifs la plupart du temps, par exemple pour les agents de programmation qui attendent la réponse d’un modèle. La mémoire et le disque ne permettent pas la surallocation.
- Vous pouvez définir une limite inférieure à l’utilisation actuelle. Les bacs à sable existants continuent de fonctionner et l’appareil ne reçoit aucun nouveau bac à sable tant que les ressources disponibles ne sont pas suffisantes.
- Les bacs à sable en cours de création, en cours d’exécution, en pause ou en cours de suppression consomment des ressources. Un bac à sable en pause conserve ses vCPU et sa mémoire.

## Vider un appareil {#drain}

OwnSand ne propose pas d’option pour désactiver un appareil. Pour empêcher l’attribution de nouveaux bacs à sable, définissez les limites à 0 :

1. Notez les limites actuelles.
2. Définissez les limites de vCPU, de mémoire et de disque à `0`, puis enregistrez-les. Les nouveaux bacs à sable sont attribués à d’autres appareils.
3. Attendez que les bacs à sable se terminent ou supprimez-les. Filtrez la liste des bacs à sable par appareil pour les afficher. La liste n’affiche pas les bacs à sable créés par SandRun. Attendez qu’ils se terminent ou annulez leur travail dans SandRun.
4. Effectuez les opérations de maintenance.
5. Rétablissez les valeurs précédentes des limites.

**Avertissement :** L’arrêt ou le redémarrage de l’agent, ainsi que le redémarrage de l’ordinateur, mettent fin à tous les bacs à sable de l’appareil, y compris ceux en pause. Ils apparaissent à l’état **Échec** avec le motif **Perdu sur l’appareil**. Les instantanés sont conservés.

## Mettre à jour l’agent {#updates}

L’agent peut se mettre à jour automatiquement. Il télécharge une version signée, vérifie la signature et le hachage, puis installe la version lorsque l’appareil n’a plus aucun bac à sable et qu’aucun transfert d’instantané n’est en cours. Le service démarre ensuite la nouvelle version.

La politique de l’organisation détermine la version que les appareils reçoivent. Un propriétaire ou un administrateur peut la modifier dans **Paramètres**, **Général et politique**, **Politique de version de l’agent** :

| Mode de mise à jour              | Effet                                                                                                                                             |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Suivre la version par défaut** | Les appareils installent la version par défaut sélectionnée par OwnSand. Il s’agit du mode par défaut. Il n’installe jamais de version antérieure |
| **Épingler une version**         | Les appareils installent la version que vous indiquez, même si elle est antérieure                                                                |
| **Suspendre les mises à jour**   | Les appareils conservent leur version                                                                                                             |

La version par défaut peut être antérieure à la dernière version publiée sur GitHub. Si une version est révoquée pour des raisons de sécurité, les appareils qui l’utilisent reçoivent la version par défaut, quel que soit le mode sélectionné.

La liste des appareils affiche l’état de la mise à jour à côté de la version de l’agent :

| État                                          | Signification                                                                                                       |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| **À jour**                                    | Aucune mise à jour n’est nécessaire                                                                                 |
| **Téléchargement en cours**                   | L’agent est en train de télécharger et de vérifier la version                                                       |
| **En attente d’inactivité**                   | La mise à jour est prête. L’agent l’installe lorsqu’il ne reste aucun bac à sable                                   |
| **Installation en cours**                     | L’agent est en train d’installer la mise à jour. L’appareil ne reçoit aucun bac à sable pendant ce temps            |
| **Échec de la mise à jour**                   | Le téléchargement, la vérification ou l’installation a échoué. Le journal de l’agent indique la cause               |
| **Version révoquée, en attente d’inactivité** | La version est révoquée. L’appareil ne reçoit aucun nouveau bac à sable tant que la mise à jour n’est pas installée |

Si un appareil reste en attente d’inactivité pendant plus de 24 heures, OwnSand ne lui attribue plus de nouveaux bacs à sable tant que la mise à jour n’est pas installée. Les bacs à sable ayant une durée de vie (TTL) maximale se terminent au bout de 7 jours au plus. Un bac à sable [sans durée de vie maximale](/fr/guide/ownsand/sandboxes#no-maximum-ttl) peut retarder la mise à jour plus longtemps. Supprimez-le pour permettre à l’agent d’installer la mise à jour.

### Installer une version manuellement

Sous Linux et macOS, vous pouvez remplacer le fichier exécutable. Commencez par [vider l’appareil](#drain). Téléchargez ensuite la version et vérifiez son hachage comme lors de la première installation, puis exécutez la commande suivante :

```sh
sudo install -m 0755 <downloaded-file> /usr/local/bin/ownsand-agent
```

Redémarrez le service avec la commande pour [Linux](/fr/guide/ownsand/linux-devices#service) ou [macOS](/fr/guide/ownsand/macos-devices#service). L’appareil reste inscrit et conserve ses images et ses instantanés.

Sous Windows, le service exécute sa propre copie de l’agent. Réinstallez le service avec le nouveau fichier. Dans PowerShell en tant qu’administrateur :

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
.\ownsand-agent.exe service install
sc.exe start ownsand-agent
```

Si vous utilisez les [variables d’environnement](/fr/guide/ownsand/agent#environment-variables) de l’agent, définissez-les à nouveau avant d’exécuter `service install`.

## Retirer un appareil {#remove}

1. Dans la console, ouvrez **Appareils** et sélectionnez l’appareil.
2. Dans **Retirer l’appareil**, sélectionnez **Retirer l’appareil** et confirmez.

Le retrait d’un appareil :

- révoque les identifiants de l’appareil,
- met fin à ses bacs à sable avec le motif **Appareil retiré**,
- supprime ses instantanés et les modèles qui les utilisent. Les instantanés exportés sont conservés, de même que ceux dont un autre appareil possède une copie,
- demande à l’agent de supprimer toutes ses données locales, y compris les images de base. Si l’appareil est hors ligne, l’agent effectue cette opération s’il se reconnecte dans un délai de 1 an.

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

`ownsand-agent reset --yes` supprime tous les bacs à sable, les instantanés, les images de base et la clé de l’appareil sur la machine. Cette commande n’en informe pas OwnSand. Utilisez-la dans les cas suivants :

- L’appareil a été retiré de l’organisation il y a plus de 1 an ou ne peut plus se connecter.
- Vous souhaitez inscrire la machine dans une autre organisation. Retirez-la d’abord de son organisation actuelle.

Arrêtez le service avant la réinitialisation :

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

Pour réutiliser la machine, inscrivez-la avec un nouveau jeton, installez les images de base et démarrez le service. OwnSand la traite comme un nouvel appareil dont les limites sont fixées à 0.

## Étapes suivantes

- [Agent de l’appareil](/fr/guide/ownsand/agent) : commandes, variables et fichiers.
- [Dépannage](/fr/guide/ownsand/troubleshooting) : appareils hors ligne et échecs des vérifications.
