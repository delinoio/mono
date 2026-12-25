# SandRun

SandRun exécute des tâches GitHub Actions, des sessions d’agents de programmation et des sessions de développement sur les appareils d’une organisation OwnSand. Chaque tâche ou session reçoit une nouvelle sandbox. SandRun supprime la sandbox lorsque le travail est terminé.

## Types de travail

| Travail                   | Démarrage                                                                                             |
| ------------------------- | ----------------------------------------------------------------------------------------------------- |
| Tâches GitHub Actions     | Une tâche de workflow utilise le label d’un profil d’exécuteur.                                       |
| Sessions d’agent          | Claude Code, Cursor ou Devin demande un exécuteur pour une session.                                   |
| Sessions de développement | Un membre ou un agent de programmation crée une sandbox pour compiler et tester sur un autre système. |

Tout le travail attend dans une seule file. Lorsqu’un appareil a de la capacité libre, SandRun démarre d’abord la demande ayant la priorité la plus élevée.

SandRun présente les limites suivantes dans cette version :

- Les exécuteurs utilisent Linux ou macOS. Les exécuteurs Windows ne sont pas disponibles.
- Les tâches GitHub Actions nécessitent une organisation GitHub sur github.com. Les dépôts de comptes personnels ne sont pas pris en charge.
- Les sessions d’agent nécessitent une offre du fournisseur qui inclut les exécuteurs auto-hébergés. Les sessions OpenAI Codex ne sont pas disponibles.

## Préparer une image de sandbox

L’image de base Linux que vous compilez pour OwnSand est trop réduite pour le travail de SandRun. Vos exécuteurs ont besoin d’une image contenant davantage de logiciels :

- **Tâches GitHub Actions et sessions d’agent :** Utilisez une distribution Linux avec un gestionnaire de paquets, `curl` ou `wget`, `tar` et `sha256sum`. SandRun installe le programme de l’exécuteur au démarrage de celui-ci.
- **Sessions de développement :** Installez les outils nécessaires à la compilation et aux tests de votre projet.

Commencez par [fournir une image Linux plus complète](/fr/guide/ownsand). Créez ensuite une sandbox, installez-y les outils, enregistrez un snapshot et créez un modèle à partir de ce snapshot. Lorsque vous créez un profil d’exécuteur, sélectionnez **Modèle OwnSand** comme source et saisissez l’identifiant du modèle.

## Configurer SandRun

1. [Ajoutez un appareil à OwnSand](/fr/guide/ownsand). Dans la console OwnSand, créez une clé dans **Clés API**.
2. Connectez-vous à la [console SandRun](https://sandrun.delino.io) et créez une organisation.
3. Ouvrez **Intégrations** et sélectionnez **Associer OwnSand**. Saisissez l’ID de l’organisation OwnSand et la clé API.
4. Sur la même page, sélectionnez **Connecter GitHub** pour les tâches GitHub Actions ou **Créer une intégration d’agent** pour les sessions d’agent. Les sessions de développement n’ont besoin ni de l’un ni de l’autre.
5. Ouvrez **Profils d’exécuteur** et créez un profil. Il définit le type de travail, le système d’exploitation, les ressources et la priorité.

## Exécuter une tâche GitHub Actions

Le label d’un profil est `sandrun-` suivi du nom du profil. Pour un profil nommé `linux-build`, utilisez ce label dans le workflow :

```yaml
jobs:
  build:
    runs-on: sandrun-linux-build
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

Utilisez un seul label SandRun par tâche. Vous pouvez ajouter `self-hosted`, mais SandRun ignore une tâche qui a d’autres labels.

## Utiliser une session de développement

1. Créez un profil d’exécuteur pour les sessions de développement.
2. Dans la console SandRun, créez une clé personnelle dans **Clés API**. La clé ne fonctionne que pour les sessions de développement.
3. Installez la [CLI SandRun](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true) et fournissez-lui la clé :

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   export SANDRUN_ORG=<organization-id>
   ```

4. Créez une session, copiez-y le répertoire actuel et exécutez une commande :

   ```sh
   sandrun session profiles
   sandrun session create --wait 10m <profile-name>
   sandrun session sync <session-id>
   sandrun session exec <session-id> -- make test
   ```

5. Téléchargez les résultats dont vous avez besoin et supprimez la session :

   ```sh
   sandrun session download <session-id> <guest-path> <local-path>
   sandrun session delete <session-id>
   ```

## Connecter un agent de programmation

La CLI SandRun comprend un serveur MCP. Grâce à lui, un agent de programmation sur votre ordinateur peut créer des sessions de développement, copier des fichiers et exécuter des commandes sur un autre système d’exploitation. Démarrez l’agent depuis un shell où `SANDRUN_API_KEY` est défini, et ajoutez ce serveur à la configuration MCP de l’agent :

```json
{
  "mcpServers": {
    "sandrun": {
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"]
    }
  }
}
```

Le nom et le format du fichier de configuration dépendent de l’agent.

## Coûts

SandRun ne vous facture rien dans cette version. OwnSand facture ses [tarifs d’utilisation](/fr/guide/accounts-billing) habituels pour les sandboxes créées par SandRun.
