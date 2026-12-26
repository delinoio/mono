# React-Hooks

Die Hooks stellen den Zustand und die Aktionen von BYOA als reine Werte ohne Markup bereit. Verwenden Sie sie, wenn die [vollständigen Komponenten](/de/guide/byoa/react-components) nicht zu Ihrer Benutzeroberfläche passen. Alle Hooks benötigen `ByoaProvider` als übergeordnete Komponente.

## useAgents

`useAgents()` gibt die Agenten auf dem Rechner des Benutzers zurück.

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

| Feld         | Typ                                 | Bedeutung                                                                                    |
| ------------ | ----------------------------------- | -------------------------------------------------------------------------------------------- |
| `connection` | `ConnectionStatus`                  | Der Zustand der Verbindung zu `byoa`.                                                        |
| `agents`     | `readonly AgentView[] \| undefined` | Alle unterstützten Agenten. Bis zur ersten Antwort ist der Wert `undefined`.                 |
| `refreshing` | `boolean`                           | Eine Prüfung läuft.                                                                          |
| `error`      | `ByoaError \| undefined`            | Der Fehler der letzten Prüfung.                                                              |
| `refresh`    | `() => void`                        | Liest die Agenten erneut ein. Stellt auch die Verbindung wieder her, wenn sie beendet wurde. |

BYOA meldet Änderungen nicht selbstständig. Rufen Sie `refresh` auf, nachdem der Benutzer einen Agenten installiert oder sich in einem Terminal bei ihm angemeldet hat.

`ConnectionStatus` hat folgende Werte:

| Wert              | Bedeutung                                                           |
| ----------------- | ------------------------------------------------------------------- |
| `Connecting`      | Die Verbindung wird hergestellt.                                    |
| `Connected`       | `byoa` antwortet.                                                   |
| `CommandNotFound` | Die ausführbare Datei `byoa` fehlt.                                 |
| `Incompatible`    | `byoa` unterstützt die Protokollversion des Pakets nicht.           |
| `Failed`          | `byoa` konnte nicht gestartet werden oder wurde unerwartet beendet. |
| `Closed`          | Der Provider hat die Verbindung geschlossen.                        |

Ein `AgentView` hat folgende Felder:

| Feld             | Typ                      | Bedeutung                                                                                                |
| ---------------- | ------------------------ | -------------------------------------------------------------------------------------------------------- |
| `agent`          | `AgentId`                | Der Agent, zum Beispiel `AgentId.CODEX`.                                                                 |
| `name`           | `string`                 | Der für den Benutzer sichtbare Name, zum Beispiel `Codex`.                                               |
| `state`          | `AgentState`             | `NotInstalled`, `Incompatible`, `LoggedOut`, `LoggingIn`, `Ready` oder `Unknown`.                        |
| `version`        | `string`                 | Die installierte Version. Leer, wenn sie unbekannt ist.                                                  |
| `minimumVersion` | `string`                 | Die älteste von BYOA unterstützte Version.                                                               |
| `account`        | `Account \| undefined`   | `kind`, `displayName` und `planName`. Nur bei einem einsatzbereiten Agenten. Die Texte können leer sein. |
| `loginMethods`   | `readonly LoginMethod[]` | `BROWSER` oder `DEVICE_CODE`. Leer, wenn sich der Benutzer direkt über den Agenten anmeldet.             |
| `canLogOut`      | `boolean`                | BYOA kann den Agenten abmelden.                                                                          |

## useLogin

`useLogin(agent)` steuert die Anmeldung bei einem einzelnen Agenten.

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

| Feld         | Typ                             | Bedeutung                                                                                                                               |
| ------------ | ------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| `attempt`    | `LoginAttempt \| undefined`     | Die laufende Anmeldung. `attempt.progress` enthält den Schritt für den Benutzer oder `undefined`, während die Anmeldung gestartet wird. |
| `error`      | `ByoaError \| undefined`        | Der Fehler der letzten An- oder Abmeldung. Bei einer abgebrochenen Anmeldung liegt kein Fehler vor.                                     |
| `loggingOut` | `boolean`                       | Eine Abmeldung läuft.                                                                                                                   |
| `logIn`      | `(method: LoginMethod) => void` | Startet eine Anmeldung. Verwenden Sie eine Methode aus `loginMethods`.                                                                  |
| `cancel`     | `() => void`                    | Bricht die laufende Anmeldung ab.                                                                                                       |
| `logOut`     | `() => void`                    | Meldet den Agenten für alle Programme ab. Informieren Sie den Benutzer, bevor Sie diese Funktion aufrufen.                              |

- Nach einer An- oder Abmeldung enthält `useAgents` den neuen Zustand des Agenten.
- Bei einer Anmeldung im Browser ist `step.value.openedByAgent` true, wenn der Agent die Seite selbst geöffnet hat. Zeigen Sie den Link in diesem Fall nur als Alternative an.
- Eine Anmelde-URL kann einmalig verwendbare Anmeldedaten enthalten. Protokollieren Sie sie nicht. Öffnen Sie nur `https`-URLs, da die URL aus einem anderen Programm stammt.

## useRun {#use-run}

`useRun()` steuert jeweils eine Ausführung.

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

Dieses Beispiel setzt die Sitzung der letzten Ausführung fort. Jeder Aufruf von `start` löscht die Ausgabe der vorherigen Ausführung. Speichern Sie daher `items`, wenn Sie eine vollständige Unterhaltung anzeigen möchten. Wenn der Benutzer den Agenten oder das Verzeichnis wechselt, starten Sie die Ausführung ohne Sitzungs-ID.

`start` erhält eine `RunRequest`:

| Feld               | Typ       | Bedeutung                                                                                                    |
| ------------------ | --------- | ------------------------------------------------------------------------------------------------------------ |
| `agent`            | `AgentId` | Erforderlich. Der Agent muss einsatzbereit sein.                                                             |
| `prompt`           | `string`  | Erforderlich. Darf nicht leer sein.                                                                          |
| `workingDirectory` | `string`  | Erforderlich. Ein absoluter Pfad innerhalb eines zulässigen Verzeichnisses.                                  |
| `sessionId`        | `string`  | Setzt diese Sitzung fort. Standardmäßig wird eine neue Sitzung gestartet.                                    |
| `model`            | `string`  | Der Modellname des Agenten. Standardmäßig wird das Standardmodell des Agenten verwendet.                     |
| `autoApprove`      | `boolean` | Der Agent handelt ohne Rückfragen. Die [Richtlinie](/de/guide/byoa/tauri#set-the-policy) muss dies erlauben. |

Das Ergebnis hat folgende Felder:

| Feld          | Typ                                                | Bedeutung                                                                                  |
| ------------- | -------------------------------------------------- | ------------------------------------------------------------------------------------------ |
| `status`      | `RunStatus`                                        | Siehe nächste Tabelle.                                                                     |
| `sessionId`   | `string`                                           | Leer, bis der Agent startet.                                                               |
| `model`       | `string`                                           | Das vom Agenten gemeldete Modell. Kann leer sein.                                          |
| `items`       | `readonly RunItem[]`                               | Nachrichten, Überlegungen und Werkzeugaufrufe in der vom Agenten vorgegebenen Reihenfolge. |
| `permissions` | `readonly PermissionView[]`                        | Die offenen Berechtigungsanfragen.                                                         |
| `error`       | `ByoaError \| undefined`                           | Nur gesetzt, wenn `status` den Wert `Failed` hat.                                          |
| `request`     | `RunRequest \| undefined`                          | Die Anfrage der aktuellen oder letzten Ausführung.                                         |
| `start`       | `(request: RunRequest) => void`                    | Startet eine Ausführung. Hat keine Wirkung, solange eine Ausführung läuft.                 |
| `cancel`      | `() => void`                                       | Bricht die laufende Ausführung ab.                                                         |
| `answer`      | `(permissionId: string, optionId: string) => void` | Beantwortet eine Berechtigungsanfrage.                                                     |

| `RunStatus`            | Bedeutung                                                                                |
| ---------------------- | ---------------------------------------------------------------------------------------- |
| `Idle`                 | Es wurde noch keine Ausführung gestartet.                                                |
| `Starting`             | Der Agent ist noch nicht gestartet.                                                      |
| `Running`              | Der Agent arbeitet.                                                                      |
| `WaitingForPermission` | Mindestens eine Berechtigungsanfrage ist offen.                                          |
| `Completed`            | Der Agent hat seine Gesprächsrunde beendet.                                              |
| `Refused`              | Das Modell hat die Anfrage abgelehnt.                                                    |
| `LimitReached`         | Der Agent hat sein eigenes Token- oder Schrittlimit erreicht und die Ausführung beendet. |
| `Rejected`             | Der Agent hat die Ausführung beendet, nachdem der Benutzer eine Aktion abgelehnt hat.    |
| `Cancelled`            | Der Benutzer hat die Ausführung abgebrochen.                                             |
| `Failed`               | Die Ausführung ist fehlgeschlagen. `error` enthält den Grund.                            |

**Warnung:** Wenn die Komponente mit `useRun` aus dem Komponentenbaum entfernt wird, bricht der Hook seine Ausführung ab. Platzieren Sie den Hook in einer Komponente, die eingebunden bleibt, während der Benutzer andere Ansichten öffnet.

Verwenden Sie den Hook zweimal, um zwei Ausführungen gleichzeitig zu steuern. Pro Sitzung kann nur eine Ausführung aktiv sein.

## Fehler

Ein `ByoaError` hat folgende Felder:

- `code` ist ein `ErrorCode` oder `undefined`, wenn die Verbindung vor der Antwort beendet wurde.
- `retryTime` ist ein `Date`, wenn der Agent meldet, wann das Nutzungslimit zurückgesetzt wird.
- `message` ist ein englischer Text für Entwickler. Zeigen Sie ihn dem Benutzer nicht an. Wählen Sie anhand von `code` einen eigenen Text aus.

Unter [Fehlerbehebung](/de/guide/byoa/troubleshooting#error-codes) finden Sie alle Codes.

## Nächste Schritte

- [Ausführungen und Berechtigungen](/de/guide/byoa/runs) beschreibt, wie sich Ausführungen verhalten.
- [Stile und Texte](/de/guide/byoa/customization) beschreibt die Komponenten ohne vorgegebene Stile, die diese Hooks bereits mit barrierefreiem Markup verbinden.
