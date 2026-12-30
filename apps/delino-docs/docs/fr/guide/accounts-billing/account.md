# Compte Delino

Un seul compte Delino vous identifie dans [Delino Console](https://console.delino.io) et [Delino Accounts](https://accounts.delino.io).

## Créer un compte

1. Ouvrez [Delino Console](https://console.delino.io) et sélectionnez **Se connecter avec Delino**.
2. Sur la page de connexion, créez un compte. Vous pouvez utiliser un compte Google ou saisir un nom d’utilisateur, un mot de passe et une adresse e-mail.
3. Si vous avez saisi une adresse e-mail, confirmez-la à l’aide du code que vous recevez.

Une fois votre compte prêt, vous revenez à la console.

Votre adresse e-mail est importante pour la facturation. Les invitations à rejoindre un compte de facturation ne fonctionnent qu’avec l’adresse e-mail principale de votre compte, et les e-mails de facturation sont envoyés à cette adresse.

## Se connecter

Connectez-vous à [Delino Console](https://console.delino.io). Votre organisation personnelle est créée automatiquement.

Utilisez l’une des méthodes suivantes :

- Votre nom d’utilisateur ou votre adresse e-mail, avec votre mot de passe.
- Votre adresse e-mail, avec un code envoyé depuis la page de connexion.
- Google.
- Une clé d’accès que vous avez ajoutée à votre compte.

La page de connexion peut également vous demander de configurer un second facteur d’authentification : une application d’authentification, une clé d’accès ou des codes de secours.

Si vous avez oublié votre mot de passe, connectez-vous avec votre adresse e-mail et un code. La page de connexion ne permet pas de réinitialiser le mot de passe. Après vous être connecté, vous pouvez définir un nouveau mot de passe sur la page **Sécurité** de [Delino Accounts](https://accounts.delino.io).

## Se déconnecter

Sélectionnez **Se déconnecter** en haut de la page. Dans Delino Console, sur un téléphone ou une fenêtre étroite, ouvrez d’abord le menu **Compte et langue**. Si la page indique que la déconnexion partagée n’a pas démarré, sélectionnez **Réessayer de se déconnecter**. Tant que la déconnexion n’a pas abouti, votre session Delino peut rester active dans le navigateur.

## Changer de langue

Delino Console et Delino Accounts disposent chacun d’un menu **Langue** en haut de la page. Dans Delino Console, sur un téléphone ou une fenêtre étroite, ce menu se trouve dans **Compte et langue** après la connexion. Les langues disponibles sont l’anglais, le coréen, le japonais, le chinois simplifié, l’espagnol, le français, l’allemand et le portugais du Brésil.

- Par défaut, Delino Console et Delino Accounts utilisent la langue de votre navigateur si elle est disponible, et l’anglais dans le cas contraire.
- Le navigateur enregistre votre choix séparément pour Delino Console et pour Delino Accounts. Ce choix n’est pas transmis aux autres navigateurs ou appareils.
- Dans Delino Accounts, vous pouvez aussi enregistrer une langue dans votre compte depuis la page **Préférences**.
- La page de paiement Polar s’ouvre dans la langue que vous utilisez dans Delino Accounts. Polar ne prend pas en charge le chinois simplifié : dans cette langue, la page de paiement s’affiche en anglais.
- Les e-mails d’invitation et de facturation sont toujours en anglais. Certains messages d’erreur du serveur sont également en anglais.

Le format des montants et des dates dépend de la langue sélectionnée. Saisissez les crédits par multiples de 10, par exemple `25000` ou `25,000`.

## Gérer votre compte {#manage-account}

Sélectionnez **Gérer le compte** sur la page d’accueil de [Delino Accounts](https://accounts.delino.io). Le groupe **Compte** de la barre latérale contient les pages suivantes :

| Page                 | Ce que vous pouvez faire                                                                                                                    |
| -------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| **Profil**           | Modifier votre nom d’affichage, votre nom d’utilisateur et votre photo. Pour changer d’adresse, sélectionnez **Modifier l’adresse e-mail**. |
| **Sécurité**         | Gérer les clés d’accès, le mot de passe, une application d’authentification et les codes de récupération.                                   |
| **Sessions**         | Déconnecter les autres appareils et révoquer l’accès d’applications autorisées.                                                             |
| **Comptes associés** | Associer ou dissocier les fournisseurs qui vous permettent de vous connecter.                                                               |
| **Préférences**      | Définir la langue, le fuseau horaire, le thème de couleur et les notifications par e-mail.                                                  |
| **Zone de danger**   | Exporter les données de votre compte ou supprimer le compte.                                                                                |

Certaines de ces tâches ouvrent les paramètres de connexion Delino, qui peuvent vous demander de vérifier à nouveau votre identité.

## Exporter vos données ou supprimer votre compte {#delete-account}

Pour exporter vos données, ouvrez **Zone de danger** et sélectionnez **Demander l’export des données**. Delino envoie à votre adresse e-mail principale votre profil, vos préférences et vos appartenances à des comptes de facturation au format JSON. Vous pouvez demander jusqu’à trois exports en 24 heures.

Avant de supprimer votre compte, effectuez les opérations suivantes :

- Transférez ou supprimez chaque compte de facturation dont vous êtes propriétaire. Consultez [Membres et rôles](/fr/guide/accounts-billing/members#transfer).
- Transférez ou supprimez chaque organisation d’équipe dont vous êtes propriétaire dans [Delino Console](https://console.delino.io), sous **Paramètres** → **Membres**.
- Si SandRun, SandFlow et Gateway Cloud sont associés à votre organisation personnelle, dissociez-les. Dans le compte de facturation, ouvrez **Organisations**, saisissez le slug de votre organisation personnelle et sélectionnez **Dissocier les services**. Si vous ne pouvez pas gérer ce compte de facturation, demandez à son propriétaire ou à un administrateur de le faire.

Ensuite, dans **Zone de danger**, sélectionnez **Supprimer le compte**, saisissez `DELETE` et confirmez.

**Avertissement :** la suppression est irréversible. Elle efface votre profil, vos préférences, vos clés d’accès, vos sessions et votre organisation personnelle, et met fin à votre appartenance aux équipes et aux comptes de facturation partagés.

## Quitter un compte de facturation ou gérer une équipe

- **Quitter un compte de facturation :** consultez [Membres et rôles](/fr/guide/accounts-billing/members#leave).
- **Supprimer un compte de facturation :** consultez [Membres et rôles](/fr/guide/accounts-billing/members#delete).
- **Gérer les membres de l’équipe :** dans [Delino Console](https://console.delino.io), ouvrez **Paramètres** → **Membres**. Seul le propriétaire peut nommer des administrateurs ou transférer la propriété. Un administrateur peut retirer des membres ordinaires.

## Données dans Delino Accounts

- Les membres d’un compte de facturation voient votre nom d’affichage, votre rôle et la date à laquelle vous avez rejoint le compte. Si votre compte n’a pas de nom d’affichage, ils voient votre identifiant utilisateur.
- Vous saisissez vos informations de paiement uniquement sur la page de paiement Polar. Delino ne reçoit pas les numéros de carte bancaire.
- Delino conserve les données d’utilisation, le registre, les enregistrements de crédit et les événements d’audit de facturation pendant 7 ans, même après la suppression d’un compte de facturation ou d’une organisation.

## Étapes suivantes

- [Configurer la facturation](/fr/guide/accounts-billing#set-up-billing).
- La page [Membres et rôles](/fr/guide/accounts-billing/members) explique comment accepter une invitation.
