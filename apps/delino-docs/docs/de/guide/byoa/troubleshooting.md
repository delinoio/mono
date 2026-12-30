# Fehlerbehebung

Suchen Sie nach dem angezeigten Text oder Fehlercode. Dort finden Sie die Ursache und die Lösung.

## Erste Schritte zur Fehlersuche

1. Führen Sie `byoa status` in einem Terminal aus. Der Befehl zeigt für jeden Agenten an, ob `byoa` ihn findet, welche Version er hat und ob Sie angemeldet sind.
2. Starten Sie den Agenten selbst, zum Beispiel mit `claude` oder `codex`, und senden Sie einen kurzen Prompt. Wenn das fehlschlägt, liegt das Problem beim Agenten.
3. Wenn Sie eine Anwendung verwenden, lesen Sie das [Protokoll des Plugins](/de/guide/byoa/tauri#logs).

Wenn der Agent im Terminal funktioniert, aber nicht in Ihrer Anwendung, verwendet die Anwendung wahrscheinlich einen anderen `PATH`. Siehe [Der Agent hat den Status „Not installed“](#not-found-in-application).

## Meldungen in der Anwendung

### BYOA is not installed (BYOA ist nicht installiert)

Das Plugin hat die ausführbare Datei `byoa` nicht gefunden. Das Protokoll enthält das Ereignis `byoa_command_not_found`.

- Wenn Sie `command_path` festgelegt haben, prüfen Sie, ob der Pfad absolut ist, die Datei existiert und ausführbar ist. Das Plugin sucht nicht an anderer Stelle.
- Prüfen Sie, ob `externalBin` in `tauri.conf.json` den Namen Ihres Sidecars enthält und Ihr Rust-Code denselben Namen verwendet, unter Windows mit `.exe`.
- Wenn Sie `command_path` nicht festgelegt haben, installieren Sie `byoa` in einem [Verzeichnis, das das Plugin durchsucht](/de/guide/byoa/tauri#search).

### BYOA needs an update (BYOA muss aktualisiert werden)

`byoa` und `@delino/byoa-react` verwenden unterschiedliche Hauptversionen des Protokolls. Aktualisieren Sie `byoa`, das Plugin und die npm-Pakete auf die aktuelle Version. Wenn Sie `byoa` mit Ihrer Anwendung ausliefern, prüfen Sie, ob `command_path` auf diese Datei und nicht auf eine alte Installation verweist.

### BYOA stopped (BYOA wurde beendet)

`byoa` konnte nicht gestartet werden oder wurde beendet. Wählen Sie **Check again**, um es neu zu starten. Wenn die Meldung wieder erscheint, prüfen Sie, ob eine der folgenden Ursachen vorliegt:

- **Ein zugelassenes Verzeichnis existiert nicht.** `byoa serve` wird dann sofort mit der Meldung `permitted directory: the directory does not exist` beendet. Erstellen Sie das Verzeichnis oder lassen Sie nur Verzeichnisse zu, die existieren.
- **Der Pfad eines zugelassenen Verzeichnisses ist nicht absolut.** Die Meldung lautet `permitted directory: the path is not absolute`.
- **Windows verweigert den Zugriff auf den Pfad eines zugelassenen Verzeichnisses.** Versionen von `byoa` nach 0.2.6 prüfen den endgültigen Pfad, den Windows meldet. Bei einer Netzwerkfreigabe kann das Windows-Konto Rechte zum Auflisten und Lesen der übergeordneten Ordner des UNC-Pfads benötigen. Die Meldung lautet `permitted directory: Windows denied access while resolving the final directory path`. Wenn Sie diese Rechte nicht bekommen, geben Sie das Verzeichnis selbst frei und verwenden Sie diese Freigabe.
- **Die Berechtigung fehlt.** Fügen Sie der Capability des Fensters `byoa:default` hinzu. Prüfen Sie die Fensterbezeichnung in der Capability.
- **Das Plugin ist nicht registriert.** Fügen Sie dem Builder `tauri_plugin_byoa::init` hinzu.
- **Die ausführbare Datei ist für eine andere Plattform bestimmt.** Prüfen Sie die [Datei für Ihre Zielplattform](/de/guide/byoa/distribution#files).

Das Protokoll enthält die Meldung von `byoa`. Sie können denselben Befehl auch in einem Terminal ausführen: `byoa serve --stdio --allow-dir <directory>`.

### Der Agent hat den Status „Not installed“ {#not-found-in-application}

Das Programm befindet sich an keinem der [Orte, an denen `byoa` sucht](/de/guide/byoa/agents#search). Unter macOS übernimmt eine Desktopanwendung den `PATH` Ihrer Shell nicht.

- Führen Sie `command -v codex` in einem Terminal aus und verwenden Sie dabei den Programmnamen Ihres Agenten. Wenn das Verzeichnis nicht in der Liste steht, installieren Sie den Agenten mit seinem offiziellen Installationsprogramm oder legen Sie den Pfad mit `agent_path` fest.
- Ein mit `agent_path` oder `--agent-path` festgelegter Pfad muss absolut sein. Wenn er falsch ist, meldet `byoa` „not installed“ und sucht nicht an anderer Stelle.

### Version ... is too old (Version ist zu alt)

Führen Sie den [Aktualisierungsbefehl des Agenten](/de/guide/byoa/agents#install) aus und wählen Sie **Check again**. Wenn Sie zwei Installationen haben, verwendet `byoa` die erste in `PATH`. Aktualisieren Sie diese Installation oder wählen Sie mit `agent_path` die andere aus.

### „Not logged in“ wird angezeigt, obwohl Sie sich angemeldet haben

- Wählen Sie **Check again**. Die Liste wird nicht automatisch aktualisiert.
- Prüfen Sie, ob Sie sich bei derselben Installation und mit demselben Benutzerkonto des Betriebssystems angemeldet haben.
- Eine Umgebungsvariable Ihrer Shell, zum Beispiel ein API-Schlüssel oder ein anderes Konfigurationsverzeichnis, steht einer Anwendung, die Sie vom Desktop aus starten, nicht zur Verfügung.

### The login state is unknown (Der Anmeldestatus ist unbekannt)

Der Agent hat die Abfrage des Anmeldestatus nicht rechtzeitig beantwortet oder eine Antwort gegeben, die `byoa` nicht lesen kann. Starten Sie den Agenten selbst und schließen Sie die Ersteinrichtung ab. Wählen Sie dann **Check again**.

### „Open login page“ hat keine Wirkung

In einem Tauri-Fenster hat `window.open` keine Wirkung. Übergeben Sie `openUrl` an `ByoaProvider`, zum Beispiel die Funktion aus `@tauri-apps/plugin-opener`, und fügen Sie die Berechtigung `opener:default` hinzu. BYOA öffnet nur `https`-Seiten.

### Die Komponenten sind nicht formatiert

Importieren Sie `@delino/byoa-react/styles.css`. Die unformatierten Komponenten in `Agent`, `Login`, `Setup` und `Run` enthalten keine Stile.

## Fehlercodes {#error-codes}

In TypeScript sind die Codes Werte der Enumeration `ErrorCode`. Im Protokoll haben sie das Präfix `ERROR_CODE_`.

| Code                       | Ursache                                                                                                                                                                                                                                                                              | Lösung                                                                                                                                                                                                   |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `INTERNAL`                 | Ein Fehler in BYOA.                                                                                                                                                                                                                                                                  | [Melden Sie den Fehler](https://github.com/delinoio/mono/issues/new) und fügen Sie das Protokoll bei.                                                                                                    |
| `INVALID_REQUEST`          | Ein Feld enthält einen ungültigen Wert: einen leeren Prompt, ein nicht vorhandenes Verzeichnis, einen relativen Pfad, ein unbekanntes Modell oder eine Sitzung, in der bereits eine Ausführung aktiv ist. Im Protokoll kann auch eine fehlerhaft formatierte Zeile die Ursache sein. | Prüfen Sie den Prompt, das Verzeichnis und das Modell. Warten Sie, bis die aktive Ausführung abgeschlossen ist.                                                                                          |
| `UNSUPPORTED_REQUEST`      | Diese Version von `byoa` kennt die Anfrage nicht.                                                                                                                                                                                                                                    | Aktualisieren Sie `byoa`.                                                                                                                                                                                |
| `UNSUPPORTED_PROTOCOL`     | Diese Version von `byoa` unterstützt die Hauptversion des Protokolls nicht.                                                                                                                                                                                                          | Verwenden Sie kompatible Versionen von `byoa` und dem Client.                                                                                                                                            |
| `UNSUPPORTED_FEATURE`      | Der Agent unterstützt diese Anmeldemethode oder die Abmeldung nicht, oder diese Version von `byoa` kennt den Agenten nicht.                                                                                                                                                          | Verwenden Sie eine Methode aus `loginMethods`. Melden Sie sich bei Claude Code und OpenCode mit deren eigenen Befehlen an.                                                                               |
| `NOT_FOUND`                | Die Sitzung, die Ausführung, die Berechtigungsanfrage oder die Option existiert nicht.                                                                                                                                                                                               | Verwenden Sie für eine Sitzung den Agenten und das Verzeichnis der ersten Ausführung oder starten Sie eine neue Sitzung. Ignorieren Sie den Fehler bei einer bereits geschlossenen Berechtigungsanfrage. |
| `LOGIN_IN_PROGRESS`        | In dieser Verbindung läuft bereits eine An- oder Abmeldung für denselben Agenten.                                                                                                                                                                                                    | Schließen Sie den Vorgang ab oder brechen Sie ihn ab.                                                                                                                                                    |
| `CANCELLED`                | Der Benutzer oder die Anwendung hat die Anfrage abgebrochen.                                                                                                                                                                                                                         | Keine Maßnahme erforderlich.                                                                                                                                                                             |
| `AGENT_NOT_INSTALLED`      | `byoa` hat das Programm nicht gefunden.                                                                                                                                                                                                                                              | [Installieren Sie den Agenten](/de/guide/byoa/agents#install).                                                                                                                                           |
| `AGENT_INCOMPATIBLE`       | Das Programm ist älter als die erforderliche Mindestversion, oder es handelt sich um eine Version von OpenCode, bei der `byoa` keine Berechtigungsabfragen erzwingen kann.                                                                                                           | Aktualisieren Sie den Agenten. Aktualisieren Sie bei einer neuen Hauptversion von OpenCode auch `byoa`.                                                                                                  |
| `LOGIN_REQUIRED`           | Der Agent ist nicht angemeldet oder die Anmeldung ist abgelaufen.                                                                                                                                                                                                                    | Melden Sie sich erneut an.                                                                                                                                                                               |
| `LOGIN_FAILED`             | Der Anbieter hat die Anmeldung abgelehnt oder der Benutzer hat sie nicht rechtzeitig abgeschlossen.                                                                                                                                                                                  | Versuchen Sie es erneut. Wenn die Anmeldung wieder fehlschlägt, melden Sie sich direkt beim Agenten an, um dessen Meldung zu sehen.                                                                      |
| `USAGE_LIMIT_REACHED`      | Das Nutzungskontingent des Tarifs oder des API-Kontos ist aufgebraucht.                                                                                                                                                                                                              | Warten Sie bis zum unter `retryTime` angegebenen Zeitpunkt, sofern dieser festgelegt ist, oder verwenden Sie einen anderen Agenten.                                                                      |
| `DIRECTORY_NOT_ALLOWED`    | Die Richtlinie lässt das Arbeitsverzeichnis nicht zu. Ein symbolischer Link kann auf ein anderes Verzeichnis verweisen. In Versionen von `byoa` nach 0.2.6 führen auch ein fehlendes Verzeichnis oder eine Datei außerhalb der zugelassenen Verzeichnisse zu diesem Code.            | Lassen Sie das Verzeichnis mit `allow_directory` zu und öffnen Sie eine neue Verbindung.                                                                                                                 |
| `AUTO_APPROVE_NOT_ALLOWED` | Die Richtlinie lässt keine automatische Genehmigung zu.                                                                                                                                                                                                                              | Starten Sie die Ausführung ohne automatische Genehmigung oder rufen Sie `allow_auto_approve()` auf.                                                                                                      |
| `AGENT_FAILED`             | Der Agentenprozess ist fehlgeschlagen, wurde beendet oder hat Daten gesendet, die `byoa` nicht lesen kann.                                                                                                                                                                           | Siehe [Der Agent ist fehlgeschlagen](#agent-failed).                                                                                                                                                     |

Ein `ByoaError` ohne Code bedeutet, dass die Verbindung zu `byoa` vor der Antwort beendet wurde.

## Der Agent ist fehlgeschlagen {#agent-failed}

`byoa` verwirft die Fehlerausgabe des Agenten, da sie Prompts und Pfade enthalten kann. Die Meldung von `byoa` nennt nur den fehlgeschlagenen Schritt:

| Meldung                                                                                                              | Ursache                                                                                                                                                    |
| -------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `<program> did not start`                                                                                            | Das Betriebssystem konnte das Programm nicht starten. Prüfen Sie die Berechtigungen des Programms und bei einer npm-Installation, ob `node` verfügbar ist. |
| `the agent did not answer <step> in time`                                                                            | Das Programm wurde gestartet, hat aber nicht geantwortet, zum Beispiel weil es auf die Ersteinrichtung wartet.                                             |
| `the agent rejected <step> with error <number>`                                                                      | Der Agent hat einen Fehler zurückgegeben. Grok, Antigravity und OpenCode melden auf diese Weise auch ein erreichtes Nutzungslimit.                         |
| `the agent process ended during <step>`                                                                              | Das Programm wurde beendet, zum Beispiel nach einem Absturz oder einer Aktualisierung.                                                                     |
| `claude ended without a result`                                                                                      | Claude Code wurde vor dem Ende der Gesprächsrunde beendet. Eine fehlerhafte Einstellungsdatei ist eine mögliche Ursache.                                   |
| `codex could not complete the turn`, `claude could not complete the turn`                                            | Die Anfrage an das Modell ist fehlgeschlagen, zum Beispiel wegen eines Netzwerkproblems.                                                                   |
| `the agent ended the turn before it was complete`                                                                    | Der Agent hat seine Gesprächsrunde ohne Ergebnis beendet.                                                                                                  |
| `OPENCODE_CONFIG_CONTENT is not a valid JSON configuration`, `OPENCODE_PERMISSION is not a valid JSON configuration` | Korrigieren oder entfernen Sie diese Umgebungsvariable.                                                                                                    |

Um die Ursache zu ermitteln, führen Sie den Agenten selbst im selben Verzeichnis mit demselben Prompt aus.

BYOA wiederholt die Ausführung nicht. Prüfen Sie Ihre Dateien, bevor Sie die Ausführung erneut starten, da der Agent einige davon geändert haben könnte.

## Meldungen des Befehls

| Meldung                                                                                   | Lösung                                                                                                                                                                      |
| ----------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Claude Code has its own login; run: claude auth login`                                   | Führen Sie den in der Meldung angezeigten Befehl aus. OpenCode zeigt eine ähnliche Meldung an.                                                                              |
| `unknown agent "<name>"`                                                                  | Verwenden Sie `codex`, `claude-code`, `grok`, `antigravity` oder `opencode`.                                                                                                |
| `must be <agent>=<path> with a known agent`                                               | Korrigieren Sie den Wert von `--agent-path`, zum Beispiel `claude-code=/usr/local/bin/claude`.                                                                              |
| `agy does not support this login method`                                                  | Führen Sie `byoa login antigravity` ohne `--device-code` aus.                                                                                                               |
| `log out with the claude command`                                                         | Führen Sie `claude auth logout` aus.                                                                                                                                        |
| `opencode does not support a logout`                                                      | Führen Sie `opencode auth logout` aus.                                                                                                                                      |
| `Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.`        | Führen Sie `byoa` in einem Terminal mit dem Prompt als Argument aus oder lesen Sie den Warnhinweis zur [automatischen Genehmigung](/de/guide/byoa/runs#automatic-approval). |
| `the agent asks for permission and gives no option to reject it, so byoa stopped the run` | Führen Sie `byoa` in einem Terminal aus, damit Sie antworten können.                                                                                                        |
| `serve needs --stdio and takes no argument`                                               | Starten Sie `byoa serve --stdio`.                                                                                                                                           |

## Der Build schlägt fehl

- **Cargo kann keine Version für `tauri` auswählen.** Das Plugin benötigt exakt `tauri` `3.0.0-alpha.7`. Legen Sie diese Version in `Cargo.toml` fest. Tauri 2 funktioniert nicht.
- **npm meldet einen Konflikt für `@tauri-apps/api`.** Installieren Sie `@tauri-apps/api@3.0.0-alpha.4`. Die Version `latest` ist für Tauri 2 bestimmt.
- **Beim Build wird gemeldet, dass ein Ressourcenpfad in `binaries/` nicht existiert.** Besorgen Sie sich die `byoa`-Datei für die Zielplattform, für die Sie den Build erstellen. Der Dateiname muss mit der Zielplattformkennung enden.
- **Rust meldet eine nicht unterstützte Edition oder Version.** Aktualisieren Sie Rust auf Version 1.95 oder höher.
- **TypeScript findet `@delino/byoa-react` nicht.** Setzen Sie `moduleResolution` auf `bundler` oder `nodenext`.

## Hilfe erhalten

[Erstellen Sie ein GitHub-Issue](https://github.com/delinoio/mono/issues/new). Geben Sie die Ausgabe von `byoa version`, den Agenten und seine Version, das Betriebssystem, den Fehlercode und das Protokoll an. Entfernen Sie Kontonamen und private Daten.
