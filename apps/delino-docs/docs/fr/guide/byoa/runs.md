# Exécutions et autorisations

Une exécution correspond à un tour d’un agent : une invite, les événements de l’agent et un résultat. Cette page décrit le déroulement des exécutions dans une application, dans le terminal et dans le protocole.

## Démarrer une exécution

Une exécution nécessite un agent, une invite et un répertoire de travail. Dans React, utilisez [`useRun`](/fr/guide/byoa/react-hooks#use-run). Dans un terminal, utilisez [`byoa run`](/fr/guide/byoa/command-line#run-a-prompt).

- L’agent doit être installé, dans une version suffisamment récente, et connecté à son compte.
- Dans une application, le répertoire de travail doit être indiqué par un chemin absolu situé dans un répertoire autorisé par la [politique](/fr/guide/byoa/tauri#set-the-policy). `byoa` résout les liens symboliques avant de comparer les chemins. Un lien situé dans un répertoire autorisé ne rend pas sa cible accessible pour autant. Sous Windows, `byoa` 0.3.0 et les versions ultérieures résolvent aussi les jonctions.
- L’invite ne peut pas être vide.
- Le modèle est facultatif. Si vous n’en indiquez pas, l’agent utilise son modèle par défaut. Les noms des modèles sont fournis par l’agent. Un nom inconnu entraîne l’erreur `INVALID_REQUEST`.

Un agent peut gérer plusieurs exécutions en même temps, par exemple dans deux fenêtres ou pour deux sessions.

## Demandes d’autorisation

Une exécution utilise l’un des deux modes suivants :

- **Demander** est le mode par défaut. L’agent demande une autorisation avant toute action qui en nécessite une et attend la réponse.
- **Approbation automatique** permet à l’agent d’agir sans poser de questions.

Une demande d’autorisation comporte les éléments suivants :

| Élément       | Signification                                                                                                                                   |
| ------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| Appel d’outil | Le type d’action, son titre, la commande, les chemins et les modifications. Pour une commande, il peut aussi contenir le répertoire de travail. |
| Motif         | La raison donnée par l’agent. Ce champ peut être vide.                                                                                          |
| Options       | Les réponses possibles. Chaque option possède un ID, un libellé et un type.                                                                     |

L’agent détermine les options proposées pour chaque demande. Les types d’options sont les suivants :

| Type            | Effet                                                                                                                                                                                                                                                    |
| --------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ALLOW_ONCE`    | Autorise uniquement cette action.                                                                                                                                                                                                                        |
| `ALLOW_ALWAYS`  | Autorise cette action ainsi que les actions similaires à venir. Le libellé précise la portée de l’autorisation. L’agent détermine sa durée de validité et peut enregistrer la règle. Pour Claude Code, elle n’est valable que pour l’exécution en cours. |
| `REJECT_ONCE`   | Refuse cette action. L’agent peut procéder autrement ou terminer son tour.                                                                                                                                                                               |
| `REJECT_ALWAYS` | Refuse cette action ainsi que les actions similaires à venir.                                                                                                                                                                                            |

Si vous créez votre propre interface :

- Affichez la commande ou le titre, tous les chemins, les modifications et le motif. L’utilisateur prend sa décision à partir de ces informations.
- Pour les appels d’exécution, affichez le répertoire de travail indiqué et signalez s’il se trouve en dehors du répertoire d’exécution. Supprimez les caractères de contrôle et ceux qui modifient le sens du texte avant d’afficher le chemin.
- Lorsque `truncated` vaut true, indiquez à l’utilisateur que seule une partie de l’action est affichée.
- Affichez le texte en tant que texte brut, jamais en HTML.
- Ne sélectionnez pas d’option à la place de l’utilisateur et ne placez pas le focus sur **Autoriser** lorsqu’une demande apparaît.
- Retirez toute demande dès sa fermeture. L’agent peut la retirer et une annulation la ferme. `RunView` et `useRun` s’en chargent pour vous.

Il n’y a pas de délai de réponse. Une demande sans réponse reste en attente jusqu’à la fin de l’exécution.

Les demandes d’autorisation n’offrent pas une protection complète. [Chaque agent effectue certaines actions sans demander d’autorisation](/fr/guide/byoa/agents#permissions).

BYOA propose des options d’approbation permanente des préfixes de commandes Codex uniquement si l’application hôte les active. Une règle permanente s’applique à toutes les sessions et à tous les projets Codex, y compris aux commandes qui comportent des arguments supplémentaires. Codex enregistre la règle lorsqu’un utilisateur sélectionne l’option. Le libellé affiche le préfixe complet de la commande. BYOA omet l’option si le libellé dépasse 1024 octets. Les approbations limitées à la session peuvent toujours apparaître et les règles Codex existantes continuent de s’appliquer.

## Approbation automatique {#automatic-approval}

Dans une application, les deux parties doivent l’autoriser :

1. Le code Rust appelle `allow_auto_approve()` sur la politique.
2. Le contenu web définit `autoApprove: true` pour l’exécution.

```tsx
import { type AgentId, useRun } from "@delino/byoa-react";

export function AutomaticRun({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  const start = () =>
    run.start({
      agent,
      prompt: "Update the dependencies and run the tests",
      workingDirectory: directory,
      autoApprove: true,
    });
  return (
    <button type="button" onClick={start}>
      Run without questions
    </button>
  );
}
```

Si la première condition n’est pas remplie, l’exécution échoue avec l’erreur `AUTO_APPROVE_NOT_ALLOWED`. Dans un terminal, utilisez `byoa run --auto-approve`.

Ce mode n’est valable que pour une seule exécution. Lors d’une exécution ultérieure dans la même session, l’agent demande à nouveau des autorisations, sauf si vous réactivez ce mode.

**Avertissement :** Un agent en mode d’approbation automatique peut exécuter n’importe quelle commande, modifier n’importe quel fichier et utiliser le réseau avec les droits de l’utilisateur. Codex fonctionne alors également sans son bac à sable. Ne proposez ce mode que si l’utilisateur en comprend les implications.

## Annuler une exécution

Appelez la méthode `cancel()` de `useRun`, sélectionnez **Stop** dans `RunView` ou appuyez sur Ctrl+C dans le terminal.

- `byoa` demande à l’agent d’interrompre son tour. Si l’agent ne s’arrête pas dans les 10 secondes, `byoa` met fin à son processus. Les autres exécutions actives du même agent sur cette connexion échouent alors avec l’erreur `AGENT_FAILED`, car elles partagent le même processus. Claude Code utilise un processus par exécution. Ses autres exécutions se poursuivent donc.
- Toutes les demandes d’autorisation en attente pour cette exécution sont fermées.
- Les modifications que l’agent a déjà apportées aux fichiers sont conservées.
- Vous pouvez poursuivre la session en démarrant une nouvelle exécution.

Une exécution est également annulée lorsque le composant qui utilise `useRun` est démonté, lorsque la fenêtre se ferme ou charge une autre page, ou lorsque l’application se ferme.

## Poursuivre une session

Chaque exécution fournit un ID de session au démarrage de l’agent. Pour poursuivre la conversation, démarrez une nouvelle exécution avec cet ID.

- Utilisez le même agent. Une session appartient à un seul agent.
- Utilisez le même répertoire de travail. Claude Code ne retrouve une session que dans le répertoire où elle a démarré.
- Indiquez à nouveau le modèle si vous ne souhaitez pas utiliser le modèle par défaut. Une exécution ne reprend ni le modèle ni le mode d’autorisation de l’exécution précédente.
- Une session ne peut avoir qu’une seule exécution active. Toute deuxième exécution échoue avec l’erreur `INVALID_REQUEST`.

L’agent enregistre la session. BYOA ne stocke rien. Votre application doit donc conserver les ID de session. Vous pouvez également poursuivre une session après le redémarrage de l’application. Si l’agent ne retrouve pas la session, l’exécution échoue avec l’erreur `NOT_FOUND`. Démarrez alors une nouvelle session.

## Résultats

| Résultat        | Signification                                                                                                             | Code de sortie de `byoa run` |
| --------------- | ------------------------------------------------------------------------------------------------------------------------- | ---------------------------- |
| Terminée        | L’agent a terminé son tour. Cela ne signifie pas que la tâche a réussi.                                                   | 0                            |
| Refusée         | Le modèle a refusé la demande.                                                                                            | 1                            |
| Limite atteinte | L’agent s’est arrêté après avoir atteint sa propre limite de jetons ou d’étapes. Envoyez un autre message pour continuer. | 1                            |
| Rejetée         | L’agent a terminé son tour parce que l’utilisateur a refusé une action.                                                   | 1                            |
| Annulée         | L’utilisateur a arrêté l’exécution.                                                                                       | 130                          |
| Échec           | L’exécution a renvoyé un [code d’erreur](/fr/guide/byoa/troubleshooting#error-codes).                                     | 1                            |

La limite d’utilisation d’un forfait ne correspond pas au résultat « Limite atteinte ». Elle donne lieu à l’erreur `USAGE_LIMIT_REACHED`, que seuls Codex et Claude Code signalent.

BYOA ne relance jamais une exécution qui a échoué, car l’agent peut avoir déjà modifié des fichiers. Laissez l’utilisateur décider.

## Limites de taille

- `byoa` tronque la sortie et les modifications d’un appel d’outil lorsque la taille de cet appel dépasse 3 Mio. Le champ `truncated` vaut alors true.
- Une invite et la requête qui la contient doivent tenir dans un seul message de 4 Mio.
- Un ID de session comporte au maximum 1024 caractères et un nom de modèle au maximum 256. Ils ne contiennent que des lettres, des chiffres et les caractères `. _ : / @ + [ ] -`, et commencent par une lettre ou un chiffre.

## Étapes suivantes

- [Sécurité et données](/fr/guide/byoa/security) décrit les ressources auxquelles un agent peut accéder.
- [Protocole et transports](/fr/guide/byoa/protocol) décrit les messages d’une exécution.
