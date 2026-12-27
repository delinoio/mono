# Stile und Texte

Sie können die Farben und Texte der fertigen Komponenten ändern oder mit ungestylten Komponenten Ihr eigenes Markup erstellen.

## Farben und Schriftarten

`AgentSetup` und `RunView` folgen dem hellen oder dunklen Modus des Systems. Legen Sie CSS-Variablen für ein umschließendes Element fest, um das Erscheinungsbild zu ändern:

```css
:root {
  --byoa-color-scheme: light;
  --byoa-color-accent: #0b6e4f;
  --byoa-color-accent-hover: #095c42;
  --byoa-color-accent-graphic: #0b6e4f;
  --byoa-radius: 6px;
  --byoa-font: "Inter", sans-serif;
}
```

| Variable                                                                       | Verwendung                                                                        |
| ------------------------------------------------------------------------------ | --------------------------------------------------------------------------------- |
| `--byoa-color-scheme`                                                          | `light` oder `dark`. Der Standardwert `light dark` folgt der Systemeinstellung.   |
| `--byoa-color-text`, `--byoa-color-text-muted`                                 | Text und sekundärer Text                                                          |
| `--byoa-color-surface`                                                         | Hintergrund                                                                       |
| `--byoa-color-line`, `--byoa-color-border`                                     | Trennlinien zwischen Bereichen und Rahmen von Steuerelementen                     |
| `--byoa-color-neutral`, `--byoa-color-neutral-hover`                           | Sekundäre Schaltflächen                                                           |
| `--byoa-color-accent`, `--byoa-color-accent-hover`, `--byoa-color-on-accent`   | Primäre Schaltflächen und deren Text                                              |
| `--byoa-color-accent-graphic`                                                  | Fokusring und ausgewähltes Optionsfeld                                            |
| `--byoa-color-selected`                                                        | Zeile des ausgewählten Agenten                                                    |
| `--byoa-color-success`                                                         | Hinzugefügte Zeilen einer Änderung                                                |
| `--byoa-color-warning`                                                         | Rahmen einer Berechtigungsanfrage                                                 |
| `--byoa-color-danger`, `--byoa-color-danger-hover`, `--byoa-color-danger-text` | Abmeldeschaltfläche, Fehler und entfernte Zeilen                                  |
| `--byoa-font`, `--byoa-font-mono`                                              | Schriftarten. Die Standardschriftart für Text ist die Schriftart Ihrer Anwendung. |
| `--byoa-radius`                                                                | Eckenradius des äußeren Containers. Der Standardwert ist `12px`.                  |

Um eine Farbe für den hellen und den dunklen Modus festzulegen, geben Sie beide Werte an: `--byoa-color-surface: light-dark(#fff, #111)`.

Alle Regeln des Pakets befinden sich in der Kaskadenebene `byoa`. Eine Regel Ihrer Anwendung, die keiner Ebene angehört, hat auch ohne `!important` Vorrang. Wenn Ihre Anwendung Ebenen verwendet, legen Sie die Reihenfolge fest:

```css
@layer byoa, app;
```

## Texte {#text}

Die Texte der Komponenten sind auf Englisch. Übergeben Sie `messages` an `ByoaProvider`, um alle Texte oder einen Teil davon zu ersetzen. Einige Einträge sind Funktionen:

```tsx
import {
  AgentSetup,
  AgentState,
  ByoaProvider,
  defaultMessages,
  type Messages,
} from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";

const transport = createTauriTransport();

const german: Partial<Messages> = {
  setupTitle: "Agent auswählen",
  checkAgain: "Erneut prüfen",
  logIn: "Anmelden",
  agentStatus: (agent) => {
    switch (agent.state) {
      case AgentState.NotInstalled:
        return "Nicht installiert";
      case AgentState.LoggedOut:
        return "Nicht angemeldet";
      default:
        return defaultMessages.agentStatus(agent);
    }
  },
};

export function GermanSetup() {
  return (
    <ByoaProvider transport={transport} messages={german}>
      <AgentSetup />
    </ByoaProvider>
  );
}
```

Der TypeScript-Typ `Messages` listet alle Einträge auf. Definieren Sie das Objekt `messages` außerhalb der Komponente.

Die Beschriftungen der Berechtigungsoptionen, zum Beispiel **Allow once**, sind nicht in `messages` enthalten. Sie stammen von `byoa` oder vom Agenten. Um sie zu übersetzen, rendern Sie die Optionen selbst und wählen Sie anhand von `option.kind` einen Text aus: `ALLOW_ONCE`, `ALLOW_ALWAYS`, `REJECT_ONCE` oder `REJECT_ALWAYS`. Behalten Sie für `ALLOW_ALWAYS` die ursprüngliche Beschriftung bei, da sie beschreiben kann, was erlaubt wird.

## Ungestylte Komponenten

Die Gruppen `Agent`, `Login`, `Setup` und `Run` enthalten kleine Komponenten mit dem zugehörigen Verhalten und den Attributen für Barrierefreiheit, aber ohne Stile. Jede Komponente rendert ein Element. Sie benötigen dafür keine `styles.css`.

```tsx
import { Agent, Login, Setup, useAgents } from "@delino/byoa-react";
import { useState } from "react";

export function AgentCards() {
  const { agents } = useAgents();
  const [selected, setSelected] = useState<number>();
  const problem = Setup.useCommandProblem();
  if (problem) {
    return (
      <p>
        {problem.title}. {problem.detail}
      </p>
    );
  }
  return (
    <Agent.List
      aria-label="Agents"
      className="cards"
      value={selected}
      onValueChange={setSelected}
    >
      {agents?.map((agent) => (
        <Agent.Root key={agent.agent} agent={agent} className="card">
          <label>
            <Agent.Radio /> <Agent.Name className="card-title" />
          </label>
          <Agent.Status />
          <Login.Trigger className="button" />
          <Login.Hint />
          <Login.DeviceCode />
          <Login.OpenPage className="button" />
          <Login.Cancel className="button" />
          <Login.LoginError />
          <Setup.InstallGuide>
            <Setup.Hint />
            <Setup.Command />
            <Setup.CopyCommand className="button" />
          </Setup.InstallGuide>
        </Agent.Root>
      ))}
      <Setup.Refresh className="button" />
    </Agent.List>
  );
}
```

Eine Komponente rendert nichts, wenn sie im aktuellen Zustand keine Funktion hat. Beispielsweise ist `Login.DeviceCode` nur bei einer Anmeldung mit einem Code sichtbar.

### Komponenten

| Komponente                                                      | Zweck                                                                                                                         |
| --------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `Agent.List`                                                    | Die Gruppe der Optionsfelder mit `value` und `onValueChange`. Geben Sie ihr einen Namen.                                      |
| `Agent.Root`                                                    | Ein einzelner Agent. Die darin enthaltenen Komponenten von `Agent`, `Login` und `Setup` verwenden diesen Agenten.             |
| `Agent.Radio`, `Agent.Name`, `Agent.Status`                     | Auswahl, Name und Zustand des Agenten.                                                                                        |
| `Login.Trigger`                                                 | Startet die Anmeldung. Mit der Eigenschaft `method` wählen Sie eine Methode aus.                                              |
| `Login.Hint`, `Login.DeviceCode`                                | Was der Benutzer jetzt tun muss, und der Code.                                                                                |
| `Login.OpenPage`, `Login.CopyCode`, `Login.Cancel`              | Die Steuerelemente einer laufenden Anmeldung.                                                                                 |
| `Login.LoginError`                                              | Der Fehler der letzten An- oder Abmeldung.                                                                                    |
| `Login.Logout`, `Login.LogoutHint`                              | Die Abmeldung. Zeigen Sie den Hinweis an, bevor der Benutzer die Schaltfläche betätigen kann.                                 |
| `Login.CopyButton`                                              | Kopiert den Wert der Eigenschaft `text`.                                                                                      |
| `Setup.InstallGuide`                                            | Enthält den nächsten Terminalbefehl zum Installieren, Aktualisieren oder Anmelden.                                            |
| `Setup.Hint`, `Setup.Command`, `Setup.CopyCommand`              | Die Bestandteile der Anleitung.                                                                                               |
| `Setup.Refresh`                                                 | Liest die Agenten erneut ein.                                                                                                 |
| `Setup.useCommandProblem()`                                     | Titel, Text und Befehl bei einem Problem mit `byoa` selbst.                                                                   |
| `Run.Root`                                                      | Enthält eine Ausführung. Benötigt die Eigenschaft `run`.                                                                      |
| `Run.Output`                                                    | Rendert jedes Element mit der Funktion, die Sie als Kindelement übergeben.                                                    |
| `Run.Diff`                                                      | Eine Änderung im Unified-Diff-Format. Jede Zeile hat das Attribut `data-line`: `added`, `removed`, `position` oder `context`. |
| `Run.Permission`, `Run.PermissionTitle`, `Run.PermissionOption` | Eine Berechtigungsanfrage, ihr Titel und eine ihrer Optionen.                                                                 |
| `Run.Status`, `Run.Detail`, `Run.Cancel`                        | Der Zustand, die Erläuterung zu einer beendeten Ausführung und das Steuerelement zum Stoppen.                                 |
| `Run.useCurrentRun()`, `Run.useToolTitle(call)`                 | Die Ausführung der nächstgelegenen Komponente `Run.Root` und der Titel eines Werkzeugaufrufs mit relativen Pfaden.            |

### Von Ihrer Anwendung verwaltete Ausführungen

`Run.PermissionOptions`, `Run.CancelButton` und `Run.Diff` funktionieren auch ohne `ByoaProvider` und `useRun`, zum Beispiel, um eine Ausführung einer entfernten Sitzung anzuzeigen. In diesem Fall verwaltet Ihre Anwendung die Verbindung und behandelt die Fehler.

- `Run.PermissionOptions` zeigt für jeden Eintrag in `options` eine Schaltfläche an und ruft `onAnswer` mit der ID der ausgewählten Option auf. Alle Schaltflächen bleiben deaktiviert, bis das von `onAnswer` zurückgegebene Promise abgeschlossen ist. Um eine eigene Schaltfläche zu verwenden, übergeben Sie `renderButton`.
- `Run.CancelButton` zeigt seine Kindelemente als Schaltfläche an, solange `status` den Wert `Starting`, `Running` oder `WaitingForPermission` hat, und ruft `onCancel` auf, wenn der Benutzer sie auswählt.

### Element ändern

Jede Komponente akzeptiert die üblichen Eigenschaften ihres Elements sowie die Eigenschaft `render`. Der Wert von `render` ist ein Element oder eine Funktion, die die Eigenschaften erhält:

```tsx
import { Login, Run } from "@delino/byoa-react";
import type { ButtonHTMLAttributes } from "react";

function Button(props: ButtonHTMLAttributes<HTMLButtonElement>) {
  return <button {...props} className="my-button" />;
}

export const LoginTrigger = () => <Login.Trigger render={<Button />} />;

export const StopButton = () => (
  <Run.Cancel
    onClick={(event) => {
      if (!window.confirm("Stop the agent?")) event.preventDefault();
    }}
  />
);
```

Ihre Eigenschaften haben Vorrang und Ihr Event-Handler wird zuerst ausgeführt. Wenn er `preventDefault()` aufruft, führt die Komponente ihre eigene Aktion nicht aus.

### Stile nach Zustand festlegen

Die Komponenten haben das Attribut `data-state`, sodass Sie CSS-Selektoren verwenden können:

| Komponenten                                                        | Werte von `data-state`                                                                                                              |
| ------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| `Agent.Root`, `Agent.Radio`, `Agent.Name`, `Agent.Status`          | `not-installed`, `incompatible`, `logged-out`, `logging-in`, `ready`, `unknown`                                                     |
| `Login.Hint`, `Login.DeviceCode`, `Login.OpenPage`, `Login.Cancel` | `starting`, `browser`, `device-code`                                                                                                |
| `Run.Root`, `Run.Status`                                           | `idle`, `starting`, `running`, `waiting-for-permission`, `completed`, `refused`, `limit-reached`, `rejected`, `cancelled`, `failed` |

`Agent.Root` hat im ausgewählten Zustand das Attribut `data-selected`. `Run.PermissionOption` hat das Attribut `data-kind`: `allow-once`, `allow-always`, `reject-once` oder `reject-always`.

## Nächste Schritte

- [React-Hooks](/de/guide/byoa/react-hooks) stellen denselben Zustand als einfache Werte bereit.
- [Ausführungen und Berechtigungen](/de/guide/byoa/runs) beschreibt, was eine Berechtigungsanfrage anzeigen muss.
