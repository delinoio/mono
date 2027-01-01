# Ausführungen und Berechtigungen

Eine Ausführung umfasst eine Gesprächsrunde eines Agenten: einen Prompt, die Ereignisse des Agenten und ein Ergebnis. Diese Seite beschreibt, wie Ausführungen in einer Anwendung, im Terminal und im Protokoll ablaufen.

## Eine Ausführung starten

Für eine Ausführung benötigen Sie einen Agenten, einen Prompt und ein Arbeitsverzeichnis. Verwenden Sie in React [`useRun`](/de/guide/byoa/react-hooks#use-run) und im Terminal [`byoa run`](/de/guide/byoa/command-line#run-a-prompt).

- Der Agent muss installiert und ausreichend aktuell sein und Sie müssen bei ihm angemeldet sein.
- In einer Anwendung muss das Arbeitsverzeichnis als absoluter Pfad innerhalb eines Verzeichnisses angegeben werden, das die [Richtlinie](/de/guide/byoa/tauri#set-the-policy) zulässt. `byoa` löst symbolische Links auf, bevor es die Pfade vergleicht. Ein Link in einem zulässigen Verzeichnis macht sein Ziel nicht automatisch zulässig. Unter Windows löst `byoa` ab Version 0.3.0 auch Junctions auf.
- Der Prompt darf nicht leer sein.
- Die Angabe des Modells ist optional. Ohne diese Angabe verwendet der Agent sein Standardmodell. Die Modellnamen gibt der Agent vor. Bei einem unbekannten Namen schlägt die Ausführung mit `INVALID_REQUEST` fehl.

Ein Agent kann mehrere Ausführungen gleichzeitig bearbeiten, beispielsweise in zwei Fenstern oder für zwei Sitzungen.

## Berechtigungsanfragen

Für eine Ausführung gibt es zwei Modi:

- **Nachfragen** ist die Standardeinstellung. Der Agent fragt vor einer Aktion, die eine Berechtigung erfordert, und wartet auf die Antwort.
- **Automatische Genehmigung** lässt den Agenten ohne Rückfragen handeln.

Eine Berechtigungsanfrage besteht aus folgenden Teilen:

| Teil           | Bedeutung                                                                                                                                |
| -------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| Werkzeugaufruf | Die Art der Aktion, ihr Titel, der Befehl, die Pfade und die Änderungen. Bei einem Befehl kann er auch das Arbeitsverzeichnis enthalten. |
| Grund          | Der vom Agenten angegebene Grund. Er kann leer sein.                                                                                     |
| Optionen       | Die möglichen Antworten. Jede Option hat eine ID, eine Bezeichnung und eine Art.                                                         |

Der Agent entscheidet, welche Optionen eine Anfrage bietet. Es gibt folgende Arten:

| Art             | Wirkung                                                                                                                                                                                                                                  |
| --------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ALLOW_ONCE`    | Erlaubt nur diese Aktion.                                                                                                                                                                                                                |
| `ALLOW_ALWAYS`  | Erlaubt diese Aktion und künftig auch ähnliche Aktionen. Die Bezeichnung beschreibt den Geltungsbereich. Der Agent bestimmt die Gültigkeitsdauer und kann die Regel speichern. Bei Claude Code gilt sie nur für die aktuelle Ausführung. |
| `REJECT_ONCE`   | Lehnt diese Aktion ab. Der Agent kann auf andere Weise fortfahren oder seine Gesprächsrunde beenden.                                                                                                                                     |
| `REJECT_ALWAYS` | Lehnt diese Aktion und künftig auch ähnliche Aktionen ab.                                                                                                                                                                                |

Wenn Sie eine eigene Benutzeroberfläche erstellen:

- Zeigen Sie den Befehl oder den Titel, alle Pfade, die Änderungen und den Grund an. Auf Grundlage dieser Informationen trifft der Benutzer seine Entscheidung.
- Zeigen Sie bei Ausführungsaufrufen das gemeldete Arbeitsverzeichnis an und warnen Sie, wenn es außerhalb des Ausführungsverzeichnisses liegt. Entfernen Sie Steuerzeichen und Zeichen zur Änderung der Textrichtung, bevor Sie den Pfad anzeigen.
- Wenn `truncated` den Wert true hat, weisen Sie den Benutzer darauf hin, dass die Aktion umfangreicher ist als der angezeigte Ausschnitt.
- Zeigen Sie Text als Text und niemals als HTML an.
- Wählen Sie keine Option für den Benutzer aus und setzen Sie den Fokus nicht auf **Erlauben**, wenn eine Anfrage erscheint.
- Entfernen Sie eine Anfrage, sobald sie geschlossen ist. Der Agent kann sie zurückziehen, und bei einem Abbruch wird sie geschlossen. `RunView` und `useRun` übernehmen das für Sie.

Für die Antwort gibt es kein Zeitlimit. Eine unbeantwortete Anfrage bleibt bis zum Ende der Ausführung offen.

Berechtigungsanfragen bieten keinen vollständigen Schutz. [Jeder Agent führt bestimmte Aktionen ohne Rückfrage aus](/de/guide/byoa/agents#permissions).

BYOA bietet Optionen zur dauerhaften Genehmigung von Codex-Befehlspräfixen nur an, wenn die Hostanwendung sie aktiviert. Eine dauerhafte Regel gilt für alle Codex-Sitzungen und -Projekte, auch für Befehle mit zusätzlichen Argumenten. Codex speichert die Regel, wenn der Benutzer die Option auswählt. Die Beschriftung zeigt das vollständige Befehlspräfix an. BYOA blendet die Option aus, wenn die Beschriftung länger als 1024 Byte ist. Genehmigungen für die aktuelle Sitzung können weiterhin angezeigt werden. Bestehende Codex-Regeln gelten weiterhin.

## Automatische Genehmigung {#automatic-approval}

In einer Anwendung müssen beide Seiten die automatische Genehmigung zulassen:

1. Der Rust-Code ruft `allow_auto_approve()` für die Richtlinie auf.
2. Der Webinhalt setzt `autoApprove: true` für die Ausführung.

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

Ohne den ersten Teil schlägt die Ausführung mit `AUTO_APPROVE_NOT_ALLOWED` fehl. Verwenden Sie im Terminal `byoa run --auto-approve`.

Der Modus gilt für eine einzelne Ausführung. Bei einer späteren Ausführung in derselben Sitzung fragt der Agent wieder nach, sofern Sie den Modus nicht erneut festlegen.

**Warnung:** Mit automatischer Genehmigung kann ein Agent mit den Berechtigungen des Benutzers beliebige Befehle ausführen, beliebige Dateien ändern und das Netzwerk nutzen. Codex arbeitet dann auch ohne seine Sandbox. Bieten Sie diesen Modus nur an, wenn der Benutzer sich dessen bewusst ist.

## Eine Ausführung abbrechen

Rufen Sie `cancel()` von `useRun` auf, wählen Sie in `RunView` die Option **Stop** oder drücken Sie im Terminal Strg+C.

- `byoa` fordert den Agenten auf, seine Gesprächsrunde zu beenden. Wenn der Agent nicht innerhalb von 10 Sekunden anhält, beendet `byoa` den Agentenprozess. Andere aktive Ausführungen desselben Agenten in dieser Verbindung schlagen dann mit `AGENT_FAILED` fehl, weil sie denselben Prozess nutzen. Claude Code verwendet für jede Ausführung einen eigenen Prozess, sodass die anderen Ausführungen fortgesetzt werden.
- Alle offenen Berechtigungsanfragen der Ausführung werden geschlossen.
- Änderungen, die der Agent bereits vorgenommen hat, bleiben in den Dateien erhalten.
- Sie können die Sitzung mit einer neuen Ausführung fortsetzen.

Eine Ausführung wird auch abgebrochen, wenn die Komponente mit `useRun` ausgehängt wird, wenn das Fenster geschlossen wird oder eine andere Seite lädt und wenn die Anwendung beendet wird.

## Eine Sitzung fortsetzen

Bei jeder Ausführung wird beim Start des Agenten eine Sitzungs-ID gemeldet. Um das Gespräch fortzusetzen, starten Sie eine neue Ausführung mit dieser ID.

- Verwenden Sie denselben Agenten. Eine Sitzung gehört zu genau einem Agenten.
- Verwenden Sie dasselbe Arbeitsverzeichnis. Claude Code findet eine Sitzung nur in dem Verzeichnis, in dem sie gestartet wurde.
- Geben Sie das Modell erneut an, wenn Sie nicht das Standardmodell verwenden möchten. Eine Ausführung übernimmt weder das Modell noch den Berechtigungsmodus der vorherigen Ausführung.
- In einer Sitzung kann immer nur eine Ausführung aktiv sein. Eine zweite schlägt mit `INVALID_REQUEST` fehl.

Der Agent speichert die Sitzung. BYOA speichert nichts, daher muss Ihre Anwendung die Sitzungs-IDs aufbewahren. Sie können eine Sitzung auch nach einem Neustart der Anwendung fortsetzen. Wenn der Agent die Sitzung nicht finden kann, schlägt die Ausführung mit `NOT_FOUND` fehl. Starten Sie dann eine neue Sitzung.

## Ergebnisse

| Ergebnis       | Bedeutung                                                                                                                        | Exitcode von `byoa run` |
| -------------- | -------------------------------------------------------------------------------------------------------------------------------- | ----------------------- |
| Abgeschlossen  | Der Agent hat seine Gesprächsrunde beendet. Das bedeutet nicht, dass die Aufgabe erfolgreich erledigt wurde.                     | 0                       |
| Verweigert     | Das Modell hat die Anfrage verweigert.                                                                                           | 1                       |
| Limit erreicht | Der Agent hat sein eigenes Token- oder Schrittlimit erreicht und angehalten. Senden Sie eine weitere Nachricht, um fortzufahren. | 1                       |
| Abgelehnt      | Der Agent hat seine Gesprächsrunde beendet, weil der Benutzer eine Aktion abgelehnt hat.                                         | 1                       |
| Abgebrochen    | Der Benutzer hat die Ausführung gestoppt.                                                                                        | 130                     |
| Fehlgeschlagen | Bei der Ausführung ist ein [Fehlercode](/de/guide/byoa/troubleshooting#error-codes) aufgetreten.                                 | 1                       |

Das Nutzungslimit eines Tarifs fällt nicht unter „Limit erreicht“. Dafür gibt es den Fehler `USAGE_LIMIT_REACHED`, den nur Codex und Claude Code melden.

BYOA wiederholt eine fehlgeschlagene Ausführung niemals, da der Agent bereits Dateien geändert haben könnte. Überlassen Sie die Entscheidung dem Benutzer.

## Größenbeschränkungen

- `byoa` kürzt die Ausgabe und die Änderungen eines Werkzeugaufrufs, wenn dieser größer als 3 MiB ist. Das Feld `truncated` hat dann den Wert true.
- Ein Prompt und die zugehörige Anfrage müssen in eine einzelne Nachricht von 4 MiB passen.
- Eine Sitzungs-ID darf höchstens 1024 Zeichen lang sein, ein Modellname höchstens 256. Beide dürfen nur Buchstaben, Ziffern und `. _ : / @ + [ ] -` enthalten und müssen mit einem Buchstaben oder einer Ziffer beginnen.

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/byoa/security) beschreibt, worauf ein Agent zugreifen kann.
- [Protokoll und Transporte](/de/guide/byoa/protocol) beschreibt die Nachrichten einer Ausführung.
