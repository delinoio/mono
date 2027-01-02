# Sécurité et données

Cette page explique comment OwnSand isole les bacs à sable, où il stocke les données et comment remplacer les identifiants.

## Isolation {#isolation}

- Chaque bac à sable est une machine virtuelle distincte qui dispose de son propre noyau, de son propre disque et de sa propre mémoire. L’agent n’exécute jamais de commande d’un bac à sable directement sur l’appareil.
- Les commandes ont tous les droits dans le bac à sable, mais aucun sur l’appareil.
- Un bac à sable ne peut accéder ni à l’appareil, ni aux autres bacs à sable, ni à vos réseaux privés. Consultez la page [Réseau](/fr/guide/ownsand/networking#blocked).
- Un bac à sable ne reçoit aucun identifiant de l’appareil ou d’OwnSand.
- Sous Linux, le processus Firecracker de chaque bac à sable s’exécute sous un utilisateur distinct sans droits root, dans une [jail](/fr/guide/ownsand/linux-devices#jail). Cela nécessite la version 0.4.0 de l’agent ou une version ultérieure. Les versions antérieures exécutent Firecracker en tant que root.

Les limites suivantes s’appliquent :

- L’agent s’exécute avec les droits d’administrateur, car il démarre des machines virtuelles et définit des règles réseau. Si vous exécutez du code non fiable, utilisez des appareils qui ne servent à rien d’autre et ne contiennent aucune donnée importante.
- Un bac à sable disposant d’un accès réseau sortant peut envoyer toutes les données qu’il contient sur Internet. Ne lui fournissez que les données dont il a besoin ou utilisez le mode réseau `none`.
- Toute personne ayant accès à OwnSand, ainsi que toute clé API, peut exécuter des commandes dans tous les bacs à sable de l’organisation, à l’exception de ceux que SandRun crée. Utilisez des organisations distinctes pour les équipes qui ne doivent pas avoir accès au travail des autres.

## Où sont stockées les données {#data}

| Données                                                                         | Emplacement                                                                          |
| ------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| Disques et mémoire des bacs à sable                                             | Sur l’appareil, jusqu’à la fin du bac à sable                                        |
| Instantanés locaux et images de base                                            | Sur l’appareil, jusqu’à ce que vous les supprimiez ou que vous retiriez l’appareil   |
| Instantanés exportés                                                            | Dans le stockage cloud de Delino (Cloudflare R2), jusqu’à ce que vous les supprimiez |
| Sortie des commandes                                                            | En mémoire sur l’appareil, jusqu’à 10 minutes après la fin de la commande            |
| Clé privée de l’appareil                                                        | Sur l’appareil uniquement                                                            |
| Organisation, membres, rôles et noms des appareils et des clés                  | Delino Accounts, OwnSand                                                             |
| État, ressources, étiquettes et horodatages des bacs à sable et des instantanés | Plan de contrôle d’OwnSand. Les bacs à sable terminés y restent pendant 30 jours     |
| Événements d’audit                                                              | Plan de contrôle d’OwnSand, pendant 90 jours                                         |
| Clés API et jetons d’inscription                                                | Plan de contrôle d’OwnSand, uniquement sous forme de hachages et de préfixes courts  |

OwnSand ne chiffre pas les disques, les instantanés et les images sur l’appareil. Activez le chiffrement de disque du système d’exploitation, par exemple LUKS, FileVault ou BitLocker.

## Ce qui quitte vos appareils {#transfer}

- **Données de contrôle :** L’agent envoie au plan de contrôle l’état de l’appareil et de ses bacs à sable : le nom d’hôte, le système d’exploitation, la capacité, la charge actuelle du processeur et la mémoire disponible, les résultats des vérifications et l’état des bacs à sable. Il n’envoie ni commandes, ni sorties, ni fichiers.
- **Commandes, sorties et fichiers :** Ils sont transmis à l’ordinateur qui utilise le bac à sable. En cas de connexion directe, ils sont chiffrés entre cet ordinateur et l’appareil, et Delino ne les reçoit pas.
- **Relais :** Si une connexion directe est impossible, le relais transmet les données. Les connexions au relais utilisent TLS, mais le relais peut lire les données qu’il transmet. Il ne les stocke pas et ne les consigne pas dans les journaux. Pour ne jamais utiliser le relais, définissez `OWNSAND_TRANSPORT=peer-to-peer` pour la CLI, ou `ownsand.TransportPeerToPeer` dans le SDK Go.
- **Instantanés exportés :** L’appareil téléverse l’intégralité de l’instantané. OwnSand n’exporte jamais d’instantané si personne ne le demande.
- **Adresses réseau :** Pour établir une connexion directe, votre ordinateur et l’appareil échangent leurs adresses IP via le plan de contrôle.

Les journaux de l’agent et de la CLI ne contiennent ni commandes, ni sorties, ni contenu de fichiers, ni identifiants.

## Identifiants {#credentials}

| Identifiant         | Format                 | Durée de validité                                                                               | Autorisation                                                                        |
| ------------------- | ---------------------- | ----------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------- |
| Clé API             | Commence par `osk_`    | Jusqu’à sa révocation. Une clé personnelle exige en outre que son titulaire ait accès à OwnSand | Utiliser les bacs à sable, les instantanés et les modèles ; consulter les appareils |
| Jeton d’inscription | Commence par `ose_`    | Usage unique, 24 heures maximum                                                                 | Ajouter un appareil                                                                 |
| Clé de l’appareil   | Fichier sur l’appareil | Jusqu’au retrait ou à la réinitialisation de l’appareil                                         | Se connecter en tant que cet appareil                                               |

Pour inviter une personne dans une équipe, le propriétaire ou un administrateur de l’équipe saisit son adresse e-mail dans **Paramètres** → **Membres** et partage le lien d’invitation. Le destinataire doit se connecter avec cette adresse principale vérifiée et accepter sous 7 jours.

Copiez la clé API ou le jeton d’inscription dès son affichage. Il ne s’affiche qu’une fois.

### Remplacer un identifiant {#rotate}

- **Clé API :** Créez une nouvelle clé, mettez à jour les programmes et révoquez l’ancienne clé. Les [étapes](/fr/guide/ownsand/organizations#api-keys) sont décrites sur la page Organisations et accès.
- **Jeton d’inscription ou invitation :** Sélectionnez **Révoquer** dans la console. Vous ne pouvez pas révoquer un jeton déjà utilisé par un appareil. Retirez plutôt l’appareil.
- **Clé de l’appareil :** Vous ne pouvez pas remplacer uniquement la clé. [Retirez l’appareil](/fr/guide/ownsand/manage-devices#remove), réinitialisez-le si nécessaire, puis inscrivez-le à nouveau. Il perd ses bacs à sable, ses instantanés locaux et ses images de base.

### En cas de vol d’un identifiant

1. Révoquez la clé API ou retirez l’appareil dans la console. OwnSand met fin aux connexions ouvertes associées. Seul son titulaire peut révoquer une clé personnelle. Pour bloquer la clé personnelle d’une autre personne, retirez-lui l’accès à OwnSand ou retirez-la de l’organisation.
2. Dans la liste des bacs à sable, activez **Afficher les bacs à sable arrêtés**, repérez les bacs à sable que vous ne reconnaissez pas et supprimez-les.
3. Remplacez tous les secrets qui se trouvaient dans les bacs à sable et les instantanés. Toute personne disposant de la clé pouvait les lire.
4. Si un membre a quitté l’organisation, révoquez les clés API de l’organisation dont il avait connaissance.

## Secrets dans les bacs à sable {#secrets}

- Ne placez pas de secrets dans les étiquettes ni dans les noms des modèles et des clés API.
- Ne placez pas de secret dans les arguments d’une commande ni dans `--env`. Les autres utilisateurs du même ordinateur peuvent voir les arguments de vos processus.
- Envoyez un secret sous forme de fichier : `delino ownsand file write <sandbox-id> /root/token --mode 0600 < token.txt`.
- Supprimez les secrets du disque avant de créer un instantané. Un instantané contient aussi les fichiers écrits avant sa création.

## Mises à jour de l’agent et licences {#updates}

L’agent n’installe que les versions dont la signature est valide et le hachage correct. La clé publique est intégrée à l’agent. Les exécutables pour macOS sont signés et notariés par Apple. Chaque version comprend un fichier `SHA256SUMS`.

La CLI et le SDK utilisent la licence Apache 2.0. L’agent de l’appareil et l’utilitaire invité intégré aux images utilisent la Functional Source License (`FSL-1.1-ALv2`). Votre organisation est responsable des licences des systèmes d’exploitation et des programmes contenus dans ses images.

## Signaler un problème de sécurité

Ne signalez pas un problème de sécurité en public. [Envoyez un signalement privé sur GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Étapes suivantes

- [Organisations et accès](/fr/guide/ownsand/organizations) : rôles et clés API.
- [Réseau](/fr/guide/ownsand/networking) : destinations bloquées et règles de pare-feu.
