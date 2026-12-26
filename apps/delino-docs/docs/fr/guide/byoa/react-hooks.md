# Hooks React

Les hooks exposent l’état et les actions de BYOA sous forme de valeurs simples, sans balisage. Utilisez-les lorsque les [composants complets](/fr/guide/byoa/react-components) ne conviennent pas à votre interface. Tous les hooks nécessitent la présence de `ByoaProvider` plus haut dans l’arborescence.

## useAgents

`useAgents()` renvoie les agents présents sur la machine de l’utilisateur.

```tsx
import { AgentState, ConnectionStatus, useAgents } from "@delino/byoa-react";

export function AgentSummary() {
  const { connection, agents, refreshing, refresh } = useAgents();
  if (connection === ConnectionStatus.CommandNotFound) {
    return <p>BYOA is missing. Install this application again.</p>;
  }
  if (!agents) return <p>Loading</p>;
  const ready = agents.filter(({ state }) => state === AgentState.Ready);
  return (
    <>
      <p>
        {ready.length > 0
          ? `Ready: ${ready.map(({ name }) => name).join(", ")}`
          : "No agent is ready."}
      </p>
      <button type="button" disabled={refreshing} onClick={refresh}>
        Check again
      </button>
    </>
  );
}
```

| Champ        | Type                                | Signification                                                                             |
| ------------ | ----------------------------------- | ----------------------------------------------------------------------------------------- |
| `connection` | `ConnectionStatus`                  | L’état de la connexion à `byoa`.                                                          |
| `agents`     | `readonly AgentView[] \| undefined` | Tous les agents pris en charge. Vaut `undefined` jusqu’à la première réponse.             |
| `refreshing` | `boolean`                           | Une vérification est en cours.                                                            |
| `error`      | `ByoaError \| undefined`            | L’erreur de la dernière vérification.                                                     |
| `refresh`    | `() => void`                        | Récupère à nouveau les agents. Rétablit également la connexion si elle a été interrompue. |

BYOA ne signale pas les changements de lui-même. Appelez `refresh` après que l’utilisateur a installé un agent ou s’y est connecté dans un terminal.

`ConnectionStatus` peut prendre les valeurs suivantes :

| Valeur            | Signification                                                                 |
| ----------------- | ----------------------------------------------------------------------------- |
| `Connecting`      | La connexion est en cours d’établissement.                                    |
| `Connected`       | `byoa` répond.                                                                |
| `CommandNotFound` | L’exécutable `byoa` est introuvable.                                          |
| `Incompatible`    | `byoa` ne prend pas en charge la version du protocole utilisée par le paquet. |
| `Failed`          | `byoa` n’a pas démarré ou s’est arrêté de manière inattendue.                 |
| `Closed`          | Le fournisseur a fermé la connexion.                                          |

Un objet `AgentView` possède les champs suivants :

| Champ            | Type                     | Signification                                                                                      |
| ---------------- | ------------------------ | -------------------------------------------------------------------------------------------------- |
| `agent`          | `AgentId`                | L’agent, par exemple `AgentId.CODEX`.                                                              |
| `name`           | `string`                 | Le nom affiché à l’utilisateur, par exemple `Codex`.                                               |
| `state`          | `AgentState`             | `NotInstalled`, `Incompatible`, `LoggedOut`, `LoggingIn`, `Ready` ou `Unknown`.                    |
| `version`        | `string`                 | La version installée. Chaîne vide si elle est inconnue.                                            |
| `minimumVersion` | `string`                 | La version la plus ancienne prise en charge par BYOA.                                              |
| `account`        | `Account \| undefined`   | `kind`, `displayName` et `planName`. Uniquement pour un agent prêt. Les textes peuvent être vides. |
| `loginMethods`   | `readonly LoginMethod[]` | `BROWSER` ou `DEVICE_CODE`. Liste vide lorsque l’utilisateur se connecte directement via l’agent.  |
| `canLogOut`      | `boolean`                | BYOA peut déconnecter l’agent.                                                                     |

## useLogin

`useLogin(agent)` gère la connexion à un agent.

```tsx
import {
  type AgentView,
  ErrorCode,
  LoginMethod,
  useLogin,
} from "@delino/byoa-react";

export function LoginButton({
  agent,
  openPage,
}: {
  agent: AgentView;
  openPage: (url: string) => void;
}) {
  const { attempt, error, logIn, cancel } = useLogin(agent.agent);

  if (attempt) {
    const step = attempt.progress;
    return (
      <div>
        {step?.case === "browser" && (
          <button type="button" onClick={() => openPage(step.value.url)}>
            Open login page
          </button>
        )}
        {step?.case === "deviceCode" && (
          <>
            <output>{step.value.userCode}</output>
            <button
              type="button"
              onClick={() => openPage(step.value.verificationUrl)}
            >
              Open login page
            </button>
          </>
        )}
        <button type="button" onClick={cancel}>
          Cancel
        </button>
      </div>
    );
  }
  if (!agent.loginMethods.includes(LoginMethod.BROWSER)) return null;
  return (
    <>
      <button type="button" onClick={() => logIn(LoginMethod.BROWSER)}>
        Log in to {agent.name}
      </button>
      {error?.code === ErrorCode.LOGIN_FAILED && <p>The login failed.</p>}
    </>
  );
}
```

| Champ        | Type                            | Signification                                                                                                                                                |
| ------------ | ------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `attempt`    | `LoginAttempt \| undefined`     | La tentative de connexion en cours. `attempt.progress` contient l’étape à suivre par l’utilisateur ou vaut `undefined` pendant le démarrage de la connexion. |
| `error`      | `ByoaError \| undefined`        | L’erreur de la dernière connexion ou déconnexion. Une connexion annulée ne génère pas d’erreur.                                                              |
| `loggingOut` | `boolean`                       | Une déconnexion est en cours.                                                                                                                                |
| `logIn`      | `(method: LoginMethod) => void` | Lance une connexion. Utilisez une méthode figurant dans `loginMethods`.                                                                                      |
| `cancel`     | `() => void`                    | Annule la tentative de connexion en cours.                                                                                                                   |
| `logOut`     | `() => void`                    | Déconnecte l’agent pour tous les programmes. Prévenez l’utilisateur avant d’appeler cette fonction.                                                          |

- Après une connexion ou une déconnexion, `useAgents` fournit le nouvel état de l’agent.
- Lors d’une connexion via le navigateur, `step.value.openedByAgent` vaut true si l’agent a lui-même ouvert la page. Dans ce cas, ne proposez le lien que comme solution de remplacement.
- Une URL de connexion peut contenir des données de connexion à usage unique. Ne la consignez pas dans les journaux. N’ouvrez que des URL `https`, car l’URL provient d’un autre programme.

## useRun {#use-run}

`useRun()` gère une seule exécution à la fois.

```tsx
import {
  type AgentId,
  RunItemType,
  RunStatus,
  useRun,
} from "@delino/byoa-react";
import { useState } from "react";

export function Chat({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  const [prompt, setPrompt] = useState("");
  const active =
    run.status === RunStatus.Starting ||
    run.status === RunStatus.Running ||
    run.status === RunStatus.WaitingForPermission;

  return (
    <>
      {run.items.map((item) =>
        item.type === RunItemType.ToolCall ? (
          <code key={item.id}>{item.call.title}</code>
        ) : (
          <p key={item.id}>{item.text}</p>
        ),
      )}
      {run.permissions.map(({ id, call, reason, options }) => (
        <fieldset key={id}>
          <legend>{call.command || call.title}</legend>
          {call.paths.map((path) => (
            <code key={path}>{path}</code>
          ))}
          {call.diffs.map(({ path, unifiedDiff }) => (
            <pre key={path}>{unifiedDiff}</pre>
          ))}
          <p>{reason}</p>
          {options.map((option) => (
            <button
              key={option.id}
              type="button"
              onClick={() => run.answer(id, option.id)}
            >
              {option.label}
            </button>
          ))}
        </fieldset>
      ))}
      <input
        aria-label="Message"
        value={prompt}
        onChange={(event) => setPrompt(event.target.value)}
      />
      {active ? (
        <button type="button" onClick={run.cancel}>
          Stop
        </button>
      ) : (
        <button
          type="button"
          onClick={() =>
            run.start({
              agent,
              prompt,
              workingDirectory: directory,
              sessionId: run.sessionId || undefined,
            })
          }
        >
          Send
        </button>
      )}
      <p role="status">{run.status}</p>
    </>
  );
}
```

Cet exemple poursuit la session de la dernière exécution. Chaque appel à `start` efface la sortie de l’exécution précédente. Conservez donc `items` si vous affichez une conversation complète. Lorsque l’utilisateur change d’agent ou de répertoire, démarrez sans identifiant de session.

`start` reçoit un objet `RunRequest` :

| Champ              | Type      | Signification                                                                                               |
| ------------------ | --------- | ----------------------------------------------------------------------------------------------------------- |
| `agent`            | `AgentId` | Obligatoire. L’agent doit être prêt.                                                                        |
| `prompt`           | `string`  | Obligatoire. Ne peut pas être vide.                                                                         |
| `workingDirectory` | `string`  | Obligatoire. Un chemin absolu dans un répertoire autorisé.                                                  |
| `sessionId`        | `string`  | Poursuit cette session. Par défaut, une nouvelle session démarre.                                           |
| `model`            | `string`  | Le nom du modèle de l’agent. Par défaut, le modèle par défaut de l’agent est utilisé.                       |
| `autoApprove`      | `boolean` | L’agent agit sans poser de questions. La [politique](/fr/guide/byoa/tauri#set-the-policy) doit l’autoriser. |

Le résultat comporte les champs suivants :

| Champ         | Type                                               | Signification                                                                |
| ------------- | -------------------------------------------------- | ---------------------------------------------------------------------------- |
| `status`      | `RunStatus`                                        | Voir le tableau suivant.                                                     |
| `sessionId`   | `string`                                           | Chaîne vide jusqu’au démarrage de l’agent.                                   |
| `model`       | `string`                                           | Le modèle indiqué par l’agent. Peut être vide.                               |
| `items`       | `readonly RunItem[]`                               | Messages, raisonnements et appels d’outils, dans l’ordre fourni par l’agent. |
| `permissions` | `readonly PermissionView[]`                        | Les demandes d’autorisation en attente.                                      |
| `error`       | `ByoaError \| undefined`                           | Défini uniquement lorsque `status` vaut `Failed`.                            |
| `request`     | `RunRequest \| undefined`                          | La requête de l’exécution en cours ou de la dernière exécution.              |
| `start`       | `(request: RunRequest) => void`                    | Démarre une exécution. Sans effet si une exécution est en cours.             |
| `cancel`      | `() => void`                                       | Arrête l’exécution en cours.                                                 |
| `answer`      | `(permissionId: string, optionId: string) => void` | Répond à une demande d’autorisation.                                         |

| `RunStatus`            | Signification                                                                    |
| ---------------------- | -------------------------------------------------------------------------------- |
| `Idle`                 | Aucune exécution n’a encore démarré.                                             |
| `Starting`             | L’agent n’a pas encore démarré.                                                  |
| `Running`              | L’agent est en train de travailler.                                              |
| `WaitingForPermission` | Au moins une demande d’autorisation est en attente.                              |
| `Completed`            | L’agent a terminé son tour.                                                      |
| `Refused`              | Le modèle a refusé la requête.                                                   |
| `LimitReached`         | L’agent s’est arrêté après avoir atteint sa propre limite de jetons ou d’étapes. |
| `Rejected`             | L’agent s’est arrêté après que l’utilisateur a refusé une action.                |
| `Cancelled`            | L’utilisateur a arrêté l’exécution.                                              |
| `Failed`               | L’exécution a échoué. `error` en indique la raison.                              |

**Avertissement :** Lorsque le composant qui utilise `useRun` est démonté, le hook annule l’exécution en cours. Placez le hook dans un composant qui reste monté lorsque l’utilisateur ouvre d’autres vues.

Pour lancer deux exécutions simultanées, utilisez le hook deux fois. Une session ne peut avoir qu’une seule exécution active à la fois.

## Erreurs

Un objet `ByoaError` possède les champs suivants :

- `code` est un `ErrorCode` ou vaut `undefined` si la connexion a pris fin avant la réponse.
- `retryTime` est une `Date` lorsque l’agent indique à quel moment la limite d’utilisation sera réinitialisée.
- `message` est un texte en anglais destiné aux développeurs. Ne l’affichez pas à l’utilisateur. Choisissez votre propre texte en fonction de `code`.

La page [Dépannage](/fr/guide/byoa/troubleshooting#error-codes) répertorie tous les codes.

## Étapes suivantes

- [Exécutions et autorisations](/fr/guide/byoa/runs) décrit le fonctionnement des exécutions.
- [Styles et textes](/fr/guide/byoa/customization) décrit les composants sans style prédéfini, qui associent déjà ces hooks à un balisage accessible.
