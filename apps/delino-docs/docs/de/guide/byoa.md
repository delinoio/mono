# BYOA

Mit BYOA von Delino ("Bring Your Own Agent") kann eine Desktopanwendung einen Coding-Agenten ausführen, den der Benutzer bereits hat, und dabei dessen Anmeldung und Tarif nutzen. BYOA unterstützt Codex, Claude Code, Grok Build, Antigravity CLI und OpenCode.

BYOA ist kein Agent. Es ruft keine Modelle auf, hat keine Werkzeuge und keine Agentenschleife. Es findet das installierte Programm des Agenten, startet es, übersetzt seine Nachrichten in ein einheitliches Protokoll und leitet seine Berechtigungsanfragen an den Benutzer weiter.

## Für wen ist BYOA gedacht?

- **Anwendungsentwickler:** Integrieren Sie einen Coding-Agenten in eine Tauri-Desktopanwendung, ohne einen eigenen Agenten, ein eigenes Modellkonto oder einen eigenen API-Schlüssel zu benötigen.
- **Personen, die im Terminal arbeiten:** Mit einem einzigen Befehl namens `byoa` können Sie die Agenten auf Ihrem Rechner anzeigen, sich bei ihnen anmelden und sie ausführen.
- **Go- und TypeScript-Entwickler:** Steuern Sie die Agenten aus Ihrem eigenen Programm über das Protokoll oder die Go-Pakete.

## Bestandteile

| Bestandteil             | Funktion                                                                                                                | Bezugsquelle                                         |
| ----------------------- | ----------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------- |
| `byoa`                  | Der Befehl, der Agenten findet, die Anmeldung ermöglicht und die Agenten ausführt. `byoa serve` bedient eine Anwendung. | GitHub Releases                                      |
| `tauri-plugin-byoa`     | Das Rust-Plugin, das `byoa` für eine Tauri-Anwendung startet und festlegt, was die Webinhalte tun dürfen.               | Eine Git-Abhängigkeit vom Repository `delinoio/mono` |
| `@delino/byoa-tauri`    | Die Verbindung zwischen den Webinhalten und dem Rust-Plugin.                                                            | npm                                                  |
| `@delino/byoa-react`    | React-Hooks und -Komponenten für die Einrichtung, die Anmeldung, die Ausführung und die Berechtigungsanfragen.          | npm                                                  |
| `@delino/byoa-protocol` | Die Nachrichtentypen und die Schnittstelle `Transport` für Ihren eigenen Client oder Ihre eigene Verbindung.            | npm                                                  |

In einer Tauri-Anwendung arbeiten die Bestandteile in dieser Reihenfolge zusammen:

```text
React components -> @delino/byoa-tauri -> tauri-plugin-byoa -> byoa serve -> agent
```

## Konzepte

- Ein **Agent** ist ein Coding-Agent eines anderen Anbieters, zum Beispiel `codex` oder `claude`. Der Agent verwaltet seine Anmeldung, Einstellungen und Sitzungen selbst.
- Eine **Ausführung** umfasst eine Gesprächsrunde: einen Prompt, die Ereignisse des Agenten und ein Ergebnis.
- Eine **Sitzung** ist eine Unterhaltung. Jede Ausführung gibt eine Sitzungs-ID zurück. Eine spätere Ausführung kann die Sitzung mit dieser ID fortsetzen.
- Eine **Berechtigungsanfrage** ist eine Frage, die der Agent stellt, bevor er eine Aktion durchführt, zum Beispiel einen Befehl ausführt. Der Benutzer beantwortet sie.
- Eine **Richtlinie** legt fest, was die Anwendung erlaubt: in welchen Verzeichnissen eine Ausführung starten darf und ob ein Agent ohne Rückfrage handeln darf. Nur der native Code der Anwendung legt die Richtlinie fest.
- Eine **Verbindung** ist ein einzelner `byoa serve`-Prozess, der ein Fenster bedient. Für die gesamte Dauer der Verbindung gilt dieselbe Richtlinie.

## Unterstützte Plattformen

- Der Befehl `byoa` läuft unter Linux, macOS 12 oder höher und Windows auf `amd64` und `arm64`.
- Das Rust-Plugin unterstützt ausschließlich Tauri `3.0.0-alpha.6` auf Desktopplattformen. Tauri 2 wird nicht unterstützt.
- Das React-Paket benötigt React 19. Seine Standardstile erfordern eine Browser-Engine, die die CSS-Funktion `light-dark()` unterstützt, zum Beispiel Chromium 123 oder Safari 17.5.

## Aktuelle Einschränkungen

- Die aktuelle Version von BYOA ist `0.1.0`.
- Mobile Anwendungen können das Plugin nicht verwenden, da sie `byoa` nicht starten können.
- BYOA installiert oder aktualisiert keine Agenten. Die React-Komponenten zeigen dem Benutzer den Installationsbefehl an.
- BYOA hat kein Eingabefeld für einen API-Schlüssel. Ein Agent, der bereits einen API-Schlüssel verwendet, funktioniert, und BYOA zeigt die Verwendung des Schlüssels an.
- BYOA kann die Anmeldung bei Claude Code oder OpenCode nicht starten. Der Benutzer meldet sich über das Programm des jeweiligen Agenten an.
- Ein Prompt besteht aus Text. Sie können keine Bilder oder Dateien anhängen.
- BYOA leitet nur Berechtigungsanfragen an den Benutzer weiter, keine sonstigen Fragen eines Agenten.
- BYOA führt keine Liste der Unterhaltungen. Ihre Anwendung speichert die Sitzungs-IDs, die sie benötigt.

BYOA benötigt kein Delino-Konto. Die Modellnutzung wird über den Tarif oder den API-Schlüssel des Benutzers abgerechnet. Alle Bestandteile stehen unter der Lizenz Apache-2.0.

BYOA steht in keiner Verbindung zu OpenAI, Anthropic, xAI, Google oder dem OpenCode-Projekt.

## Finden Sie Ihre Aufgabe

| Aufgabe                                                                    | Seite                                                         |
| -------------------------------------------------------------------------- | ------------------------------------------------------------- |
| Eine kleine Tauri-Anwendung erstellen, die einen Agenten ausführt          | [Schnellstart](/de/guide/byoa/quickstart)                     |
| `byoa` installieren und im Terminal verwenden                              | [Befehlszeile](/de/guide/byoa/command-line)                   |
| Nachsehen, was die einzelnen Agenten benötigen und erlauben                | [Unterstützte Agenten](/de/guide/byoa/agents)                 |
| Das Plugin hinzufügen und die Richtlinie festlegen                         | [Tauri-Integration](/de/guide/byoa/tauri)                     |
| `byoa` in Ihr Installationsprogramm integrieren                            | [Ihre Anwendung ausliefern](/de/guide/byoa/distribution)      |
| Die vollständigen Komponenten verwenden                                    | [React-Komponenten](/de/guide/byoa/react-components)          |
| Eine eigene Benutzeroberfläche erstellen                                   | [React-Hooks](/de/guide/byoa/react-hooks)                     |
| Farben, Text oder Markup ändern                                            | [Stile und Text](/de/guide/byoa/customization)                |
| Berechtigungen, Abbrüche und Sitzungen handhaben                           | [Ausführungen und Berechtigungen](/de/guide/byoa/runs)        |
| Einen Client oder eine Verbindung ohne Tauri entwickeln                    | [Protokoll und Transportmechanismen](/de/guide/byoa/protocol) |
| Einen Agenten aus einem Go-Programm ausführen                              | [Go-Pakete](/de/guide/byoa/go)                                |
| Einen Befehl oder eine Option nachschlagen                                 | [Befehlsreferenz](/de/guide/byoa/command-reference)           |
| Erfahren, welche Daten gespeichert werden und welche den Rechner verlassen | [Sicherheit und Daten](/de/guide/byoa/security)               |
| Die Ursache eines Fehlers finden                                           | [Fehlerbehebung](/de/guide/byoa/troubleshooting)              |
