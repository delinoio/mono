# Sicherheit und Daten

Diese Seite beschreibt, was ein Agent tun kann, wer die Richtlinie ändern kann, was BYOA speichert und welche Daten den Rechner des Benutzers verlassen.

## Ein Agent arbeitet mit den Berechtigungen des Benutzers

- Das Arbeitsverzeichnis ist keine Sandbox. Ein Agent kann alle Dateien lesen und ändern, die der Benutzer lesen und ändern kann, auch außerhalb des Verzeichnisses.
- Berechtigungsanfragen hängen vom Agenten ab. [Jeder Agent führt bestimmte Aktionen ohne Rückfrage aus](/de/guide/byoa/agents#permissions), und Regeln in den Benutzereinstellungen können weitere Aktionen erlauben.
- Ein Agent lädt die Projektkonfiguration im Arbeitsverzeichnis, beispielsweise Hooks, Anweisungen und Tool-Server. Ein Projekt einer anderen Person kann daher das Verhalten des Agenten beeinflussen. Öffnen Sie nur Projekte, denen Sie vertrauen.
- Bei automatischer Genehmigung entfallen die Rückfragen. Bei Codex wird außerdem die Sandbox von Codex deaktiviert.

Wenn Sie einen Agenten mit Inhalten ausführen müssen, denen Sie nicht vertrauen, verwenden Sie eine virtuelle Maschine, beispielsweise eine [OwnSand](/de/guide/ownsand)-Sandbox.

## Die Sicherheitsgrenze in einer Anwendung

| Komponente      | Kann                                                                                                                                                                                                  | Kann nicht                                                                                        |
| --------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| Rust-Code       | Die ausführbare Datei von `byoa`, die ausführbaren Dateien der Agenten und die zulässigen Verzeichnisse festlegen. Die automatische Genehmigung oder Optionen für dauerhafte Codex-Regeln aktivieren. | Gilt als vertrauenswürdig. BYOA schränkt ihn nicht ein.                                           |
| Webinhalte      | Agenten auflisten, Benutzer an- und abmelden, Ausführungen in zulässigen Verzeichnissen starten, Berechtigungsanfragen beantworten und Ausführungen abbrechen.                                        | Eine ausführbare Datei, deren Argumente oder deren Umgebung auswählen oder die Richtlinie ändern. |
| Anderes Fenster | Eine eigene Verbindung verwenden, wenn es die Berechtigung `byoa:default` hat.                                                                                                                        | Die Verbindung des ersten Fensters verwenden.                                                     |

`byoa` prüft die Richtlinie bei jeder Ausführung erneut. Die Verbindung verwendet ausschließlich stdin und stdout. BYOA öffnet keinen Netzwerkport.

Die Webinhalte beantworten die Berechtigungsanfragen. In die Webinhalte eingeschleuster Code kann jede von BYOA angebotene Option auswählen. BYOA bietet Optionen für dauerhafte Codex-Regeln nur an, wenn die Rust-Hostanwendung `allow_codex_persistent_rules()` aufruft. Ein eingeschleustes Skript kann dann ein Befehlspräfix dauerhaft genehmigen. Die gespeicherte Regel gilt für alle Codex-Sitzungen und -Projekte, auch für Befehle mit zusätzlichen Argumenten. Die Regel bleibt nach der Ausführung und nach dem Schließen der Anwendung gültig. Schützen Sie Ihre Webinhalte genauso wie Ihren Rust-Code.

- Laden Sie in einem Fenster mit `byoa:default` keine externen Inhalte.
- Legen Sie eine Content Security Policy fest.
- Geben Sie den Text eines Agenten als Text aus. Wenn Sie Markdown rendern, lassen Sie kein rohes HTML zu.
- Lassen Sie nicht zu, dass die Webinhalte einen Pfad übermitteln, den Ihr Rust-Code anschließend freigibt.

## Anmeldungen und Zugangsdaten

- Die Anmeldung erfolgt im Programm des Anbieters. Der Agent speichert seine Zugangsdaten an seinem eigenen Speicherort.
- BYOA liest, speichert, übermittelt oder protokolliert niemals Token oder API-Schlüssel. Keine Nachricht enthält ein Feld für Zugangsdaten.
- Eine Anmeldeseite und ein Gerätecode werden an die Benutzeroberfläche übermittelt, da der Benutzer sie benötigt. Protokollieren Sie diese Daten nicht.
- BYOA verwendet die bestehende Anmeldung des Agenten. Eine Abmeldung in Ihrer Anwendung gilt für alle Programme.

Um Zugangsdaten zu ersetzen, melden Sie sich über BYOA oder den Agenten ab und wieder an. Um einen API-Schlüssel zu ersetzen, ändern Sie ihn in der Konfiguration des Agenten. Wenn Sie vermuten, dass Zugangsdaten offengelegt wurden, widerrufen Sie diese in Ihrem Konto beim Anbieter.

## Was gespeichert wird

| Daten                                                | Speicherort                                |
| ---------------------------------------------------- | ------------------------------------------ |
| Zugangsdaten, Einstellungen und Regeln eines Agenten | Verzeichnisse des Agenten                  |
| Sitzungen mit Prompts und Antworten                  | Verzeichnisse des Agenten                  |
| Ausgewählter Agent und Sitzungs-IDs                  | Ihre Anwendung, sofern sie diese speichert |
| Daten von BYOA                                       | Keine                                      |

Verwenden Sie den Agenten, um eine Sitzung zu löschen.

## Welche Daten den Rechner verlassen

- Der Agent sendet Prompts, Dateiinhalte und Befehlsausgaben an seinen Modellanbieter. Es gelten die Bedingungen des Anbieters und die Datenschutzeinstellungen des Benutzers bei diesem Anbieter.
- `byoa` selbst stellt keine Netzwerkverbindung her. Delino erhält weder Prompts noch Nutzungsdaten oder Fehlerberichte.
- Der Agent kann das Netzwerk für eigene Zwecke nutzen, beispielsweise für Updates, Websuchen und Tool-Server.

## Protokolle

`byoa` schreibt sein Protokoll ausschließlich nach stderr. In einer Tauri-Anwendung gibt das Plugin die Zeilen an Ihren `tracing`-Subscriber weiter.

Das Protokoll enthält die Anfrage-IDs, die Namen der Anfragen und der Agenten, Fehlercodes, Laufzeiten, Prozess-IDs, Exitcodes, Agentenversionen sowie den Namen und die Version Ihrer Anwendung. Es enthält keine Prompts, Antworten, Befehle, Pfade, Kontonamen, Anmeldeseiten oder Zugangsdaten.

`byoa` verwirft die stderr-Ausgabe eines Agenten, da sie Prompts und Pfade enthalten kann.

## Einen Download überprüfen

Zu jeder Veröffentlichung gehört eine Datei namens `SHA256SUMS`. Die ausführbaren Dateien für macOS sind signiert und notarisiert. Die ausführbaren Dateien für Windows sind nicht signiert. Vergleichen Sie daher die Prüfsumme:

```powershell
(Get-FileHash .\byoa-windows-amd64.exe -Algorithm SHA256).Hash
```

Die npm-Pakete enthalten Herkunftsnachweise, die Sie mit `npm audit signatures` überprüfen können.

## Checkliste für eine Veröffentlichung

- `command_path` verweist auf die ausführbare Datei `byoa`, die Sie ausliefern.
- Die Richtlinie erlaubt nur Verzeichnisse, die der Benutzer ausgewählt hat.
- Die automatische Genehmigung ist deaktiviert oder muss vom Benutzer aktiviert werden, wobei er einen Warnhinweis erhält.
- Wenn die Rust-Richtlinie Optionen für dauerhafte Codex-Regeln aktiviert, zeigen Sie vor der Genehmigung den vollständigen Geltungsbereich jeder Regel an.
- `byoa:default` ist nur in der Capability von Fenstern mit Ihren eigenen Inhalten enthalten.
- Die Anwendung erklärt, dass der Agent den Tarif des Benutzers nutzt.
- Das Bundle enthält die [Lizenzdateien](/de/guide/byoa/distribution#configure-the-bundle).
- Sie haben die [Anbieterbedingungen](/de/guide/byoa/agents#vendor-terms) für jeden Agenten gelesen.

## Ein Sicherheitsproblem melden

Melden Sie ein Sicherheitsproblem nicht öffentlich. [Senden Sie eine private Meldung über GitHub](https://github.com/delinoio/mono/security/advisories/new).
