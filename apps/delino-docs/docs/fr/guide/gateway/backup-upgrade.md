# Sauvegarde et mise à niveau

Il existe deux types de sauvegarde. Une sauvegarde de la base de données enregistre l’intégralité de l’installation. Une archive d’espace de travail enregistre la configuration et les données d’utilisation d’un espace de travail pour vous permettre de le restaurer ou de le déplacer.

|                   | Sauvegarde de la base de données | Archive d’espace de travail                                                                  |
| ----------------- | -------------------------------- | -------------------------------------------------------------------------------------------- |
| Outil de création | Outils PostgreSQL                | La console ou `backup.create`                                                                |
| Contenu           | L’intégralité de l’état          | Configuration, relevés d’utilisation, budgets et rôles                                       |
| Éléments exclus   | La clé d’installation            | Clés de fournisseur utilisables, clés virtuelles, sessions et requêtes                       |
| Chiffrement       | La clé d’installation            | Un mot de passe de votre choix                                                               |
| Utilisation       | Récupération du serveur          | Correction d’une erreur dans un espace de travail, migration vers un autre espace de travail |

## Sauvegarder l’installation {#database}

1. Sauvegardez chaque jour la base de données PostgreSQL, par exemple avec `pg_dump`. L’état est stocké dans la table `delino_gateway_state`, dont le contenu est chiffré.
2. Conservez `MASTER_KEY` dans un emplacement distinct. La sauvegarde est inutilisable sans la clé, et la clé donne accès au contenu de la sauvegarde.

### Récupérer l’installation {#disaster}

Une sauvegarde de la base de données reflète un état passé. Elle ne tient pas compte des clés que vous avez révoquées, des requêtes exécutées ni des coûts engagés après la sauvegarde.

1. Restaurez la base de données et maintenez la passerelle inaccessible aux applications.
2. Démarrez un seul processus de la passerelle avec la même valeur de `MASTER_KEY`. Vérifiez `GET /readyz`.
3. Révoquez à nouveau les clés, les rôles et les comptes de service que vous aviez révoqués après la sauvegarde.
4. Comparez les données d’utilisation aux relevés des fournisseurs et ajustez les budgets pour tenir compte des coûts manquants.
5. Envoyez une requête via un alias simulé. Rendez ensuite la passerelle de nouveau accessible.

## Archiver un espace de travail {#archive}

Vous devez disposer des deux autorisations `view` et `manage_keys`. Le mot de passe doit comporter entre 12 et 1 024 octets. Sans ce mot de passe, il est impossible d’ouvrir l’archive.

Si une tâche de sauvegarde utilise un compte de service qui ne dispose pas de l’autorisation `view`, utilisez `service.create` pour créer un compte de remplacement avec `view` et `manage_keys`. Mettez à jour `DELINO_GATEWAY_TOKEN` dans la tâche et vérifiez qu’elle peut créer une archive. Avant de révoquer l’ancien compte, migrez les autres programmes qui utilisent son jeton et remplacez les clés virtuelles qu’il possède.

Dans la console, ouvrez **Configuration**, sélectionnez **Créer une sauvegarde** et saisissez un mot de passe. Copiez la valeur de `Archive`.

Avec la CLI :

```bash
read -rs -p 'Backup password: ' backup_password
printf '%s' "$backup_password" | jq -Rs '{Password: .}' |
  delino-gateway rpc backup.create --input - --json > workspace-backup.json
```

Le fichier contient l’archive sous forme de texte encodé en Base64. Il ne contient pas le mot de passe. Les clés de fournisseur présentes dans l’archive sont également chiffrées avec la clé d’installation et ne sont jamais utilisées lors d’une restauration.

Une archive peut contenir jusqu’à 63 Mio de texte Base64. Pour un espace de travail contenant davantage de données, `backup.create` échoue avec le code `resource_exhausted` et le message `archive_too_large`. Faites plutôt une [sauvegarde de la base de données](#database).

## Restaurer un espace de travail {#restore}

Une restauration nécessite les autorisations `manage` et `manage_keys`. Elle se déroule en deux étapes : un aperçu et une confirmation.

Une requête `backup.restore` peut atteindre 64 Mio, ce qui permet de transmettre toute archive renvoyée par `backup.create`. La passerelle refuse une requête plus grande avec le code `resource_exhausted` et ne modifie rien.

Dans la console, ouvrez l’onglet **Import et sauvegardes** et sélectionnez **Prévisualiser la restauration**. Saisissez le mot de passe et l’archive, examinez les modifications, puis sélectionnez **Restaurer la sauvegarde**.

Avec la CLI :

```bash
preview="$(printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json '{Password: ., Archive: $backup[0].Archive}' |
  delino-gateway rpc backup.restore --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'

confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json --arg confirm "$confirmation" \
    '{Password: ., Archive: $backup[0].Archive, Confirmation: $confirm}' |
  delino-gateway rpc backup.restore --input -
unset backup_password
```

Dans le même espace de travail, une restauration a les effets suivants :

- La configuration de l’archive remplace la configuration actuelle.
- Les relevés d’utilisation de l’archive s’ajoutent aux relevés actuels.
- Les rôles, les clés virtuelles, les compteurs budgétaires et les réservations actives restent inchangés.
- Les routes qui utilisent une clé de fournisseur remplacée ou révoquée après la sauvegarde sont supprimées. Associez-les de nouveau.
- Les [pools](/fr/guide/gateway/account-pools#pool) des autres personnes restent dans leur état actuel. Si le pool d’une autre personne a été supprimé après la sauvegarde, ni ce pool ni les routes qui y mènent ne sont rétablis.
- La restauration échoue si une clé de fournisseur actuelle appartient à un fournisseur absent de l’archive ou dont l’URL de base est différente dans l’archive. Révoquez d’abord cette clé.

Si une autre personne modifie l’espace de travail entre les deux étapes, la passerelle refuse la confirmation. Générez un nouvel aperçu. Un mot de passe incorrect renvoie le code `invalid_argument`.

### Déplacer un espace de travail {#move}

Vous pouvez restaurer une archive dans un autre espace de travail, y compris dans une autre installation.

1. Arrêtez le trafic vers l’ancien espace de travail et [régularisez](/fr/guide/gateway/usage#settle) toutes les requêtes dont l’issue est incertaine. Une archive contenant des réservations en cours ou des requêtes sans prix ne peut pas être déplacée.
2. Créez l’archive.
3. Créez un espace de travail. Il ne doit contenir aucun fournisseur, alias, clé de fournisseur ni donnée d’utilisation.
4. Restaurez l’archive dans le nouvel espace de travail. Ajoutez `SourceWorkspace` aux deux étapes en lui attribuant l’ID de l’ancien espace de travail. La console propose le champ **ID de l’espace de travail source (destination vide)**.
5. Ajoutez les clés de fournisseur, associez les routes et émettez de nouvelles clés virtuelles. L’archive ne contient pas ces éléments.

La restauration transfère également les coûts régularisés des budgets. Par défaut, elle ne transfère aucun rôle. Pour copier les rôles, utilisez une nouvelle équipe qui ne possède que son espace de travail par défaut et ajoutez `GrantMappings` aux deux étapes :

```json
[
  {
    "SourceUser": "<old-user-id>",
    "SourceScope": "<old-team-or-organization-id>",
    "Role": "member",
    "User": "<new-user-id>"
  }
]
```

La personne doit déjà disposer d’un compte dans la nouvelle installation et ne doit avoir aucun accès à la nouvelle équipe.

## Mise à niveau {#upgrade}

La compatibilité entre les préversions n’est pas garantie. Consultez d’abord les notes de [version](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true).

La version 0.9.0 et les versions ultérieures vérifient au démarrage les enregistrements de routage, de comptes et de surveillance stockés, et ne démarrent pas si un enregistrement est incomplet ou non valide. Avant de passer d’une version antérieure à l’une d’elles, [régularisez toutes les requêtes dont l’issue est incertaine](/fr/guide/gateway/usage#settle).

1. Relevez la version actuelle avec `delino-gateway version` et conservez l’ancien exécutable ou l’ancienne image.
2. Sauvegardez la base de données.
3. Testez la nouvelle version avec une copie de la base de données sur un hôte distinct.
4. Arrêtez **tous** les processus de la passerelle. N’exécutez jamais deux versions en même temps sur la même base de données.
5. Installez la nouvelle version et démarrez-la avec les mêmes paramètres.
6. Vérifiez `GET /readyz`, connectez-vous à la console et envoyez une requête via un alias simulé. Envoyez ensuite une requête à un fournisseur réel.

Si la nouvelle version ne fonctionne pas, arrêtez-la et démarrez l’ancienne version. Si la nouvelle version a modifié l’état stocké au point d’empêcher le démarrage de l’ancienne version, restaurez la sauvegarde de la base de données et suivez les instructions de la section [Récupérer l’installation](#disaster).

## Étapes suivantes

- [Sécurité et données](/fr/guide/gateway/security) décrit le contenu de l’état.
