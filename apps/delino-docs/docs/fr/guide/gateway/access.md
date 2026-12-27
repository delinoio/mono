# Utilisateurs et accès

Les utilisateurs et les programmes gèrent la passerelle à l’aide de comptes locaux à votre installation. Ce ne sont pas des comptes Delino.

## Périmètres

- Le **propriétaire de l’installation** est le compte créé par `bootstrap`. Seul ce compte peut créer des organisations, créer des jetons de récupération, consulter le journal d’audit de l’ensemble de l’installation et consulter l’état de Hybrid. Vous ne pouvez pas transférer ce rôle.
- Une **organisation** contient des équipes, et une **équipe** contient des espaces de travail.
- Vous attribuez un rôle au niveau d’une organisation ou d’une équipe. Un rôle attribué au niveau d’une organisation s’applique à toutes ses équipes. Si une personne dispose également d’un rôle au niveau d’une équipe, c’est ce rôle qui s’applique dans cette équipe.

Un espace de travail n’a pas de rôles propres. Pour séparer les accès, utilisez une autre équipe.

## Rôles {#roles}

| Autorisation   | `viewer` | `member` | `admin` | `owner` | Permet de                                                                                                                                 |
| -------------- | -------- | -------- | ------- | ------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| `view`         | Oui      | Oui      | Oui     | Oui     | Consulter la configuration, les requêtes, l’utilisation et l’état de santé.                                                               |
| `use`          | Non      | Oui      | Oui     | Oui     | Détenir une clé virtuelle qui fonctionne, effectuer des simulations, utiliser le Playground et lancer des exécutions.                     |
| `manage`       | Non      | Non      | Oui     | Oui     | Modifier les alias, les politiques, les clés virtuelles, les modèles et les alertes. Consulter le journal d’audit.                        |
| `manage_keys`  | Non      | Non      | Oui     | Oui     | Modifier les fournisseurs et leurs clés, connecter ses propres comptes et modifier ses propres pools, créer et restaurer des sauvegardes. |
| `manage_roles` | Non      | Non      | Oui     | Oui     | Inviter des utilisateurs et attribuer des rôles.                                                                                          |

Un administrateur peut uniquement attribuer les rôles `viewer` et `member`. Un propriétaire peut attribuer tous les rôles. Vous ne pouvez pas modifier votre propre rôle, et une organisation doit conserver au moins un propriétaire.

Dans les versions ultérieures à la 0.6.4, seule une personne ayant le rôle `owner` dans une équipe peut modifier les appartenances aux équipes d’un propriétaire de l’organisation.

Dans la console, ouvrez **Accès** pour consulter les membres, les périmètres, les comptes de service et vos sessions. Dans la CLI, `identity.list` affiche les organisations, les équipes, les espaces de travail, les utilisateurs et les rôles que vous pouvez voir, ainsi que leurs identifiants.

## Créer une équipe ou un espace de travail

Dans **Accès**, ouvrez l’onglet **Organisation et espaces de travail**, puis sélectionnez **+ Créer une organisation**, **+ Créer une équipe** ou **+ Créer un espace de travail**. Avec la CLI :

```bash
printf '%s\n' '{"Name":"Research","Organization":"<organization-id>"}' |
  delino-gateway rpc team.create --input -
printf '%s\n' '{"Name":"Staging","Team":"<team-id>"}' |
  delino-gateway rpc workspace.create --input -
```

Une nouvelle équipe contient un espace de travail nommé `Default`. Dans cette version, vous ne pouvez ni renommer ni supprimer une organisation, une équipe ou un espace de travail.

Pour travailler dans un autre espace de travail, sélectionnez-le dans la liste **Espace de travail** de la console, ou définissez `DELINO_GATEWAY_WORKSPACE` ou `--workspace`.

## Inviter une personne

1. Dans **Accès**, sélectionnez **+ Inviter un utilisateur**. Saisissez l’adresse e-mail, l’identifiant de l’équipe ou de l’organisation et le rôle. Avec la CLI :

   ```bash
   printf '%s\n' '{"Email":"dev@example.org","Scope":"<team-id>","Role":"member"}' |
     delino-gateway rpc invite --input - --json
   ```

2. Le résultat contient un jeton d’invitation qui commence par `dgi_`. La passerelle n’envoie aucun e-mail. Transmettez le jeton à la personne par un canal privé.
3. Dans les 24 heures, la personne doit ouvrir la console, sélectionner **Accepter un jeton d’invitation**, puis saisir le jeton et un mot de passe comportant entre 12 et 1024 octets.

Une invitation ne fonctionne que pour une adresse e-mail qui n’est associée à aucun compte. Si la personne possède déjà un compte, attribuez-lui plutôt un rôle.

## Modifier ou retirer un rôle

Dans l’onglet **Membres et rôles**, utilisez **Attribuer un rôle**, **Transférer** ou **Retirer le rôle** sur la ligne de la personne concernée. Avec la CLI :

```bash
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>","Role":"admin"}' |
  delino-gateway rpc role.bind --input -
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>"}' |
  delino-gateway rpc role.remove --input -
```

`team.transfer` transfère une personne vers une autre équipe en une seule opération. Cette action nécessite `User`, l’équipe actuelle dans `Scope`, la nouvelle équipe dans `Team` et `Role`. Elle échoue si la personne dispose également d’un rôle au niveau de l’organisation ou a déjà accès à la nouvelle équipe.

Lorsqu’une personne perd l’autorisation `use`, les clés virtuelles dont elle est propriétaire cessent de fonctionner. Émettez de nouvelles clés avec un autre propriétaire avant de retirer le rôle.

## Comptes de service {#service-accounts}

Utilisez un compte de service pour l’intégration continue, l’automatisation, les [agents d’IA](/fr/guide/gateway/ai-agents) et les applications.

1. Dans l’onglet **Comptes de service**, sélectionnez **+ Créer un compte de service**. Avec la CLI :

   ```bash
   printf '%s\n' '{
     "Name": "deploy",
     "Scope": "<team-id>",
     "Role": "admin",
     "Permissions": ["view", "use", "manage"]
   }' | delino-gateway rpc service.create --input - --json
   ```

2. Copiez le jeton, qui commence par `dgsa_`. La passerelle ne l’affichera plus.
3. Fournissez-le au programme dans `DELINO_GATEWAY_TOKEN`, avec `DELINO_GATEWAY_WORKSPACE`.

- `Permissions` peut contenir `view`, `use`, `manage` et `manage_keys`, à condition que le rôle et vous-même disposiez de ces autorisations. N’indiquez que celles dont le programme a besoin. Un compte de service ne peut pas gérer les utilisateurs, les rôles, les équipes, les espaces de travail, les sessions ni les autres comptes de service.
- Le compte de service vous appartient. Si vous perdez une autorisation, il la perd également.
- `Scope` est l’identifiant d’une organisation, d’une équipe ou d’un seul espace de travail.
- `ExpiresAt` est facultatif : indiquez une date et une heure telles que `2027-01-31T00:00:00Z`, dans un délai maximal de 365 jours. Sans ce paramètre, le jeton n’a pas de date d’expiration. `identity.list` affiche la date d’expiration.
- Vous ne pouvez pas renouveler le jeton. Pour le remplacer, créez un nouveau compte de service, modifiez le programme et révoquez l’ancien compte avec `service.revoke` et son `ID`. Les clés virtuelles dont l’ancien compte est propriétaire cessent de fonctionner au même moment.

## Sessions et mots de passe

- Une session personnelle dure 12 heures. Recharger la page de la console ne la prolonge pas. Si vous vous êtes connecté par mot de passe, la console conserve la session lorsque vous rechargez la page. Après une invitation, une réinitialisation du mot de passe ou une connexion OIDC, recharger la page ouvre à nouveau la page de connexion.
- L’onglet **Mes sessions** répertorie vos sessions. Sélectionnez **Révoquer** pour mettre fin à une session. Les actions de la CLI sont `session.list` et `session.revoke`.
- Vous ne pouvez pas modifier directement un mot de passe. Le propriétaire de l’installation crée un jeton de récupération avec **Récupérer** ou `recover`. Ce jeton commence par `dgr_`. Dans les 15 minutes, la personne doit sélectionner **Réinitialiser avec un jeton de récupération** sur la page de connexion. La réinitialisation met fin à toutes les sessions de la personne et supprime l’association OIDC. La personne doit ensuite [confirmer de nouveau ses propres comptes](/fr/guide/gateway/account-pools#manage).
- Le propriétaire de l’installation peut également créer un jeton de récupération pour son propre compte tant qu’il est connecté. Sans session ni mot de passe, aucune récupération n’est possible. Conservez ce mot de passe dans un gestionnaire de mots de passe.

## Se connecter avec OpenID Connect {#oidc}

L’opérateur peut autoriser la connexion à l’aide d’un jeton d’identité de votre fournisseur d’identité :

1. Sur chaque processus de la passerelle, définissez `OIDC_ISSUER` sur l’émetteur HTTPS et `OIDC_CLIENT_ID` sur l’identifiant du client, puis redémarrez la passerelle.
2. Chaque personne se connecte une fois avec son mot de passe et associe son compte : dans **Mes sessions**, sélectionnez **Associer OIDC** et collez un jeton d’identité. L’action de la CLI est `oidc.link`.
3. Ensuite, la personne peut sélectionner **OIDC** sur la page de connexion et coller un nouveau jeton d’identité. L’action de la CLI est `oidc.login`.

Le jeton doit être destiné uniquement à cet identifiant de client et contenir une adresse e-mail vérifiée identique à celle du compte. La passerelle ne redirige pas vers le fournisseur d’identité, vous devez donc obtenir vous-même le jeton d’identité. OIDC ne crée pas de comptes.

## Journal d’audit {#audit}

La passerelle enregistre chaque opération de gestion, y compris les opérations de lecture et celles qui sont refusées, avec l’horodatage, l’auteur, l’action, la cible, le résultat et l’identifiant de la requête. Elle n’enregistre pas les données d’entrée.

- Dans la console, ouvrez **Santé**, puis **Journal d’audit**. Avec la CLI, utilisez `audit.list`. Vous devez disposer de l’autorisation `manage`.
- Pour consulter le journal de l’ensemble de l’installation, le propriétaire de l’installation utilise `audit.list` sans spécifier d’espace de travail :

  ```bash
  env -u DELINO_GATEWAY_WORKSPACE delino-gateway rpc audit.list --json
  ```

La passerelle conserve les entrées pendant 365 jours. Le [paramètre `AUDIT_TTL`](/fr/guide/gateway/settings) permet de modifier cette durée.

La passerelle conserve au maximum 1 000 entrées pour les appels sans auteur connecté, comme les échecs de connexion, et au maximum 1 000 entrées pour les appels refusés d’auteurs connectés. Lorsqu’une limite est atteinte, elle supprime l’entrée la plus ancienne de ce type. Sans espace de travail, `audit.list` renvoie également le nombre total d’appels refusés pour chaque action et chaque résultat, dans des entrées comportant `Count`.

## Étapes suivantes

- [Clés virtuelles](/fr/guide/gateway/virtual-keys) explique comment donner aux applications accès aux modèles.
- [Sécurité et données](/fr/guide/gateway/security) répertorie tous les identifiants d’authentification et explique comment les renouveler.
