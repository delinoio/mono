# Agents pris en charge

BYOA exécute cinq agents de programmation. Cette page présente les prérequis de chaque agent, la procédure de connexion de l’utilisateur, les cas où l’agent demande une autorisation et les conditions des fournisseurs que vous devez connaître.

## Vue d’ensemble

| Agent           | Nom dans `byoa` | Programme  | Version minimale | Connexion lancée par BYOA     | Déconnexion via BYOA |
| --------------- | --------------- | ---------- | ---------------- | ----------------------------- | -------------------- |
| Codex           | `codex`         | `codex`    | 0.160.0          | Navigateur ou code d’appareil | Oui                  |
| Claude Code     | `claude-code`   | `claude`   | 2.1.300          | Aucune                        | Non                  |
| Grok Build      | `grok`          | `grok`     | 1.0.116          | Code d’appareil               | Oui                  |
| Antigravity CLI | `antigravity`   | `agy`      | 1.6.4            | Navigateur                    | Oui                  |
| OpenCode        | `opencode`      | `opencode` | 1.19.0           | Aucune                        | Non                  |

Les cinq agents prennent en charge les demandes d’autorisation et la reprise de sessions. Lorsque BYOA ne parvient pas à lire la version d’un programme, il ne bloque pas l’agent.

BYOA utilise la connexion existante de l’agent et ne crée pas de profil distinct. Une connexion dans BYOA vaut donc également pour le terminal, et inversement.

## Installation {#install}

BYOA n’installe et ne met jamais à jour les agents. Voici les commandes que les composants React affichent à l’utilisateur :

| Agent           | macOS et Linux                                                 | Windows (PowerShell)                                    | Mise à jour        |
| --------------- | -------------------------------------------------------------- | ------------------------------------------------------- | ------------------ |
| Codex           | `curl -fsSL https://chatgpt.com/codex/install.sh \| sh`        | `irm https://chatgpt.com/codex/install.ps1 \| iex`      | `codex update`     |
| Claude Code     | `curl -fsSL https://claude.ai/install.sh \| bash`              | `irm https://claude.ai/install.ps1 \| iex`              | `claude update`    |
| Grok Build      | `curl -fsSL https://x.ai/cli/install.sh \| bash`               | `irm https://x.ai/cli/install.ps1 \| iex`               | `grok update`      |
| Antigravity CLI | `curl -fsSL https://antigravity.google/cli/install.sh \| bash` | `irm https://antigravity.google/cli/install.ps1 \| iex` | `agy update`       |
| OpenCode        | `curl -fsSL https://opencode.ai/install \| bash`               | `npm install -g opencode-ai`                            | `opencode upgrade` |

## Comment BYOA trouve un agent {#search}

`byoa` utilise le premier programme qu’il trouve, dans l’ordre suivant :

1. Le chemin que vous sélectionnez avec `--agent-path` ou, dans une application Tauri, avec `agent_path`. Le chemin sélectionné doit être absolu. S’il ne fonctionne pas, l’agent est considéré comme non installé et `byoa` ne cherche pas ailleurs.
2. Les répertoires figurant dans `PATH`. `byoa` ignore tout programme situé dans le répertoire courant.
3. Les répertoires d’installation habituels. Sous macOS, une application de bureau n’hérite pas de la variable `PATH` de votre shell. Cette étape est donc importante sur ce système.

Les répertoires habituels sont les suivants :

- Dans le répertoire personnel : `.local/bin`, `.grok/bin`, `.opencode/bin`, `.bun/bin`, `.volta/bin`, `.npm-global/bin`, `.local/share/mise/shims`, `.asdf/shims`, la version par défaut de fnm et les versions installées de nvm, en commençant par la plus récente.
- Sous macOS et Linux : `/opt/homebrew/bin`, `/usr/local/bin` et `/home/linuxbrew/.linuxbrew/bin`.
- Sous Windows : `%APPDATA%\npm`, `%LOCALAPPDATA%\Microsoft\WinGet\Links`, `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin` et `%LOCALAPPDATA%\agy\bin`.

## Quand un agent demande une autorisation {#permissions}

L’agent détermine les actions qui nécessitent une demande d’autorisation. BYOA démarre chaque agent dans un mode qui demande des autorisations, même si vos propres paramètres de l’agent prévoient un mode automatique. Chaque agent effectue néanmoins certaines actions sans demander d’autorisation, par exemple la lecture d’un fichier.

| Agent           | Exécution avec demandes d’autorisation                                                                                                                                                                                                          | Exécution avec approbation automatique                                                                       |
| --------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| Codex           | Demande une autorisation avant chaque commande qui n’est pas reconnue comme une opération de lecture. Les commandes s’exécutent dans le bac à sable de Codex, qui autorise l’écriture dans le répertoire de travail et n’a pas accès au réseau. | Ne demande jamais d’autorisation et dispose d’un accès complet, sans bac à sable.                            |
| Claude Code     | Utilise le mode d’autorisation `default`. Les règles d’autorisation et de refus de vos paramètres restent actives.                                                                                                                              | Conserve le même mode. BYOA répond à chaque demande par **Allow once**. Vos règles de refus restent actives. |
| Grok Build      | Utilise le mode d’autorisation `default`. Grok exécute sans demander d’autorisation une liste fixe de commandes, par exemple `ls`, `git status`, `mkdir` et `touch`.                                                                            | Conserve le même mode et BYOA répond à chaque demande.                                                       |
| Antigravity CLI | Utilise le mode de session `default`.                                                                                                                                                                                                           | Conserve le même mode et BYOA répond à chaque demande.                                                       |
| OpenCode        | Demande une autorisation avant chaque action, à l’exception des lectures, des recherches et de certains outils internes. La lecture d’un fichier `.env` nécessite également une autorisation.                                                   | Utilise vos propres règles OpenCode et BYOA répond aux demandes restantes.                                   |

La page [Exécutions et autorisations](/fr/guide/byoa/runs) explique comment une application affiche les demandes et y répond.

## Différences entre les agents

### Codex

- Pour un compte qui utilise une clé API, la mention `API key` s’affiche. Un fournisseur de modèles qui ne nécessite pas de connexion à OpenAI apparaît comme prêt.
- Lorsque le quota d’utilisation du forfait est épuisé, le message d’erreur peut indiquer l’heure de réinitialisation du quota.

### Claude Code

- Une session est liée au répertoire dans lequel elle a démarré. Une exécution dans un autre répertoire ne peut pas la reprendre.
- Une réponse « toujours » à une demande d’autorisation n’est valable que pour l’exécution en cours. BYOA ne modifie jamais vos fichiers de paramètres Claude Code.
- Claude Code ne peut pas poser de question à choix multiples à l’utilisateur, car BYOA désactive son outil `AskUserQuestion`.
- Lorsqu’une limite d’utilisation est atteinte, le message d’erreur peut indiquer l’heure de réinitialisation de cette limite.

### Grok Build

- Après le refus d’une action, Grok met fin à son tour. L’exécution obtient alors le résultat « Rejetée ».
- BYOA ne peut pas distinguer une limite d’utilisation d’un autre type d’échec. L’exécution échoue avec le message d’erreur générique de l’agent.

### Antigravity CLI

- L’agent ouvre lui-même le navigateur pour la connexion.
- BYOA ne peut pas distinguer une limite d’utilisation d’un autre type d’échec.

### OpenCode {#opencode}

- OpenCode apparaît toujours comme prêt, car il propose des modèles qui ne nécessitent pas de connexion. Ajoutez d’autres fournisseurs avec `opencode auth login`.
- Lors d’une exécution avec demandes d’autorisation, BYOA définit les règles générales d’autorisation d’OpenCode. Une action que vous avez interdite dans les règles générales fait alors l’objet d’une demande d’autorisation. Les règles propres à un agent OpenCode restent actives.
- BYOA peut configurer OpenCode 1 et OpenCode 2 pour qu’ils demandent des autorisations. Avec toute autre version majeure, une exécution avec demandes d’autorisation échoue pour cause d’incompatibilité.
- Avec OpenCode 2, BYOA ajoute ses règles à la variable d’environnement `OPENCODE_CONFIG_CONTENT`. Si la valeur existante n’est pas au format JSON valide, l’exécution échoue. Avec OpenCode 1, `byoa` 0.2.5 et les versions antérieures remplacent la variable `OPENCODE_PERMISSION`. Les versions suivantes ajoutent les règles de BYOA à votre valeur, y remplacent `allow` par `ask` et font échouer l’exécution si la valeur n’est pas valide.
- BYOA ne peut pas distinguer une limite d’utilisation d’un autre type d’échec.

## Conditions des fournisseurs {#vendor-terms}

C’est l’utilisateur qui conclut le contrat avec le fournisseur de l’agent, et toute application qui exécute un agent doit respecter les conditions de ce fournisseur. Consultez les conditions en vigueur avant de distribuer votre application. Cette section est un résumé et ne constitue pas un avis juridique.

### Claude Code

Anthropic publie ses règles sur la page [Mentions légales et conformité](https://code.claude.com/docs/en/legal-and-compliance). À la sortie de BYOA 0.1.0, elles comprenaient notamment les points suivants :

- Anthropic n’autorise pas les développeurs tiers à proposer la connexion à Claude.ai dans leurs applications, à acheminer des requêtes au moyen des identifiants d’abonnement de leurs utilisateurs ni à manipuler ces identifiants. C’est pourquoi BYOA ne lance, n’affiche et ne finalise aucune procédure de connexion à Claude. Il affiche la commande `claude auth login`, que l’utilisateur exécute dans un terminal.
- Les utilisateurs peuvent se connecter au programme Claude Code non modifié avec leur propre abonnement.
- Tout produit qui préinstalle ou exécute Claude Code doit accepter les conditions commerciales d’Anthropic, ne doit modifier ni le programme ni ses méthodes de connexion et ne doit ni prendre en charge le coût de l’utilisation du service par ses utilisateurs ni revendre cette utilisation. Toute exception nécessite un accord avec Anthropic.
- Vous pouvez indiquer en texte brut que votre produit exécute Claude Code. N’intégrez pas le nom ou le logo dans le nom de votre produit, de votre fonctionnalité ou de votre entreprise.

Ne créez pas votre propre bouton de connexion à Claude Code à l’aide de BYOA.

### Antigravity CLI

La section 6 des [conditions d’utilisation d’Antigravity](https://antigravity.google/terms) interdit l’utilisation des identifiants Antigravity dans des logiciels tiers en dehors du programme officiel. Elle autorise une interface utilisateur tierce qui exécute le programme non modifié au moyen de ses interfaces prises en charge, par exemple le protocole Agent Client Protocol. BYOA utilise ce protocole et le programme non modifié.

### Autres agents

Consultez les conditions d’OpenAI, de xAI, du projet OpenCode et du fournisseur de modèles configuré par l’utilisateur. BYOA exécute toujours le programme non modifié et affiche les noms des agents en texte brut, sans logo.

## Étapes suivantes

- La page [Ligne de commande](/fr/guide/byoa/command-line) explique comment se connecter à un agent et l’exécuter.
- La page [Sécurité et données](/fr/guide/byoa/security) décrit les ressources auxquelles un agent peut accéder.
