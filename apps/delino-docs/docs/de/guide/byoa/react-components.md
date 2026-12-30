# React-Komponenten

Das Paket `@delino/byoa-react` enthält zwei vollständige Komponenten: `AgentSetup` listet die Agenten auf und führt den Benutzer durch die Einrichtung eines einsatzbereiten Agenten. `RunView` zeigt eine Ausführung an. Beide benötigen `ByoaProvider`.

## Installation

```sh
npm install @delino/byoa-react
```

Das Paket benötigt React 19 und ist nicht von Tauri abhängig. Sie übergeben ihm eine Verbindung, zum Beispiel `createTauriTransport()` aus `@delino/byoa-tauri`.

Importieren Sie die Stile einmalig:

```ts
import "@delino/byoa-react/styles.css";
```

## ByoaProvider

`ByoaProvider` öffnet eine Verbindung zu `byoa` und stellt sie allen untergeordneten Komponenten und Hooks zur Verfügung.

```tsx
import { ByoaProvider } from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";
import { openUrl } from "@tauri-apps/plugin-opener";
import type { ReactNode } from "react";

const transport = createTauriTransport();
const client = { name: "my-app", version: "1.4.0" };
const openPage = (url: string) => void openUrl(url);

export function Agents({ children }: { children: ReactNode }) {
  return (
    <ByoaProvider transport={transport} client={client} openUrl={openPage}>
      {children}
    </ByoaProvider>
  );
}
```

| Eigenschaft      | Typ                     | Standardwert       | Zweck                                                                                                                                         |
| ---------------- | ----------------------- | ------------------ | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `transport`      | `Transport`             | Erforderlich       | Die Verbindung zu `byoa`. Ein neues Objekt schließt die Verbindung und öffnet eine neue. Erstellen Sie es daher außerhalb der Komponente.     |
| `client`         | `{ name?, version? }`   | Leer               | Name und Version Ihrer Anwendung für das Protokoll von `byoa`. Ein neuer Wert öffnet eine neue Verbindung.                                    |
| `openUrl`        | `(url: string) => void` | `window.open`      | Öffnet eine Anmeldeseite. `window.open` hat in einem Tauri-Fenster keine Wirkung. Legen Sie diese Eigenschaft dort daher fest.                |
| `messages`       | `Partial<Messages>`     | Englisch           | Ersetzt die [Texte](/de/guide/byoa/customization#text).                                                                                       |
| `platform`       | `Platform`              | Aktuelle Plattform | Wählt die Installationsbefehle aus: `Platform.MacOS`, `Platform.Linux` oder `Platform.Windows`.                                               |
| `installCommand` | `string`                | Keiner             | Ein Befehl zur Installation von `byoa`. Die Einrichtung zeigt ihn an, wenn `byoa` fehlt. Sie benötigen ihn nicht, wenn Sie `byoa` mitliefern. |

`openUrl` erhält ausschließlich `https`-URLs und nur, nachdem der Benutzer eine Schaltfläche betätigt hat.

## AgentSetup

`AgentSetup` listet alle Agenten als Optionsfelder auf. Der Benutzer kann nur einen einsatzbereiten Agenten auswählen. Bei allen anderen Agenten wird der nächste Schritt direkt in der jeweiligen Zeile angezeigt, ohne Dialogfeld.

```tsx
import { AgentId, AgentSetup } from "@delino/byoa-react";
import { useState } from "react";

function storedAgent(): AgentId | undefined {
  const value = Number(localStorage.getItem("agent"));
  return value in AgentId && value !== AgentId.UNSPECIFIED ? value : undefined;
}

export function AgentSettings() {
  const [agent, setAgent] = useState(storedAgent);
  return (
    <AgentSetup
      value={agent}
      onValueChange={(next) => {
        setAgent(next);
        localStorage.setItem("agent", String(next));
      }}
    />
  );
}
```

| Eigenschaft     | Typ                        | Zweck                                                                                      |
| --------------- | -------------------------- | ------------------------------------------------------------------------------------------ |
| `value`         | `AgentId`                  | Der ausgewählte Agent. Ohne diese Eigenschaft verwaltet die Komponente die Auswahl selbst. |
| `defaultValue`  | `AgentId`                  | Die anfängliche Auswahl, wenn Sie `value` nicht festlegen.                                 |
| `onValueChange` | `(agent: AgentId) => void` | Wird aufgerufen, wenn der Benutzer einen Agenten auswählt.                                 |
| `className`     | `string`                   | Eine zusätzliche Klasse für das Stammelement.                                              |

`AgentId` ist ein Enum mit den Werten `CODEX`, `CLAUDE_CODE`, `GROK`, `ANTIGRAVITY` und `OPENCODE`. BYOA speichert die Auswahl nicht. Wenn ein ausgewählter Agent nicht mehr einsatzbereit ist, bleibt `value` unverändert, aber die Komponente zeigt kein ausgewähltes Optionsfeld mehr an.

### Was der Benutzer sieht

| Status des Agenten | Text                                                    | Bedienelemente                                                                                   |
| ------------------ | ------------------------------------------------------- | ------------------------------------------------------------------------------------------------ |
| Einsatzbereit      | Tarif und Konto, `Subscription`, `API key` oder `Ready` | Das Optionsfeld. **Log out** für Codex, Grok und Antigravity.                                    |
| Nicht installiert  | Not installed                                           | **Set up** zeigt den Installationsbefehl sowie **Copy** und **Check again** an.                  |
| Veraltet           | Version 0.150.0 is too old. Update to 0.160.0 or later. | **Update** zeigt den Aktualisierungsbefehl an.                                                   |
| Abgemeldet         | Not logged in                                           | **Log in** startet die Anmeldung. Bei Claude Code wird der Befehl `claude auth login` angezeigt. |
| Anmeldung läuft    | Waiting for your login                                  | **Open login page**, **Cancel** und bei einer Anmeldung mit Code der Code sowie **Copy code**.   |
| Unbekannt          | The login state is unknown                              | Keine. **Check again** oben in der Liste fragt den Status erneut ab.                             |

- **Log out** weist zunächst darauf hin, dass die Abmeldung auch für das Terminal und andere Anwendungen gilt. Der Benutzer muss die Abmeldung bestätigen oder **Keep me logged in** auswählen.
- Die Komponente aktualisiert sich nicht automatisch, wenn der Benutzer einen Agenten installiert oder sich über ein Terminal bei ihm anmeldet. Der Benutzer muss dazu **Check again** auswählen.
- Wenn bei `byoa` selbst ein Problem auftritt, zeigt die Komponente anstelle der Liste das Problem an: **BYOA is not installed**, **BYOA needs an update** oder **BYOA stopped**.

## RunView

`RunView` zeigt eine einzelne Ausführung an. Vor der ersten Ausführung wird nichts angezeigt. Ihre Anwendung stellt das Eingabefeld für den Prompt bereit und startet die Ausführung mit dem Hook `useRun`.

```tsx
import { type AgentId, RunView, useRun } from "@delino/byoa-react";

export function Explain({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  return (
    <>
      <button
        type="button"
        onClick={() =>
          run.start({
            agent,
            prompt: "Explain this project",
            workingDirectory: directory,
          })
        }
      >
        Explain
      </button>
      <RunView run={run} />
    </>
  );
}
```

| Eigenschaft     | Typ                           | Zweck                                                                                                              |
| --------------- | ----------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `run`           | `RunResult`                   | Das Ergebnis von `useRun`.                                                                                         |
| `renderMessage` | `(text: string) => ReactNode` | Rendert den Text des Agenten, zum Beispiel als Markdown. Standardmäßig wird der Text als einfacher Text angezeigt. |
| `className`     | `string`                      | Eine zusätzliche Klasse für das Stammelement.                                                                      |

Die Komponente zeigt folgende Elemente an:

- Den Text des Agenten und seine Überlegungen im eingeklappten Abschnitt **Reasoning**.
- Jeden Werkzeugaufruf mit Status, Änderungen und Ausgabe. Pfade innerhalb des Arbeitsverzeichnisses werden relativ angegeben.
- Jede offene Berechtigungsanfrage mit dem Befehl oder den Dateien, den Änderungen, der Begründung und den vom Agenten angebotenen Optionen. Nach der Beantwortung verschwindet die Anfrage.
- In Versionen des Pakets nach 0.1.5 das Arbeitsverzeichnis eines Befehls, wenn `byoa` es meldet, mit einer Warnung, wenn es außerhalb des Ausführungsverzeichnisses liegt.
- Den Status der Ausführung, eine Erklärung bei einer fehlgeschlagenen Ausführung und die Schaltfläche **Stop**, solange die Ausführung aktiv ist.

**Warnung:** Der Text eines Agenten ist nicht vertrauenswürdig. Er kann Inhalte aus Dateien und Webseiten enthalten. Wenn Sie `renderMessage` mit Markdown verwenden, lassen Sie kein unverarbeitetes HTML zu oder bereinigen Sie das Ergebnis.

## Barrierefreiheit

- Mit den Pfeiltasten wechseln Sie zwischen den Agenten, da native Optionsfelder verwendet werden.
- Ein Screenreader gibt jede Statusänderung bekannt.
- Eine neue Berechtigungsanfrage verschiebt den Fokus nicht. Wenn ein fokussiertes Bedienelement verschwindet, wechselt der Fokus zu seiner Zeile oder zur Ausführung.
- Die Standardstile bieten sowohl im hellen als auch im dunklen Modus einen Textkontrast von mindestens 4,5:1.

## Nächste Schritte

- [React-Hooks](/de/guide/byoa/react-hooks) stellen denselben Zustand ohne Markup bereit.
- [Stile und Texte](/de/guide/byoa/customization) beschreibt, wie Sie das Erscheinungsbild und die Sprache ändern.
