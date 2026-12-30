# Befehle und Dateien

Sie verwenden eine laufende Sandbox über Befehle und Dateioperationen. Diese Seite zeigt, wie das mit der CLI geht. Mit dem [Go SDK](/de/guide/ownsand/go-sdk) können Sie dasselbe tun. Die Konsole zeigt weder Befehlsausgaben noch Dateien an.

Für die Befehle benötigen Sie einen [API-Schlüssel](/de/guide/ownsand/organizations#api-keys) in `OWNSAND_API_KEY` und die Organisations-ID in `OWNSAND_ORG`.

## Einen Befehl ausführen {#run-a-command}

```sh
delino ownsand sandbox exec <sandbox-id> -- uname -a
```

Alles nach `--` ist das Programm mit seinen Argumenten. Die CLI schreibt die Ausgabe des Befehls in ihre eigene Standardausgabe und Standardfehlerausgabe und beendet sich mit dem Exit-Code des Befehls.

Ist die Sandbox pausiert, schlägt `sandbox exec` nicht fehl. Der Befehl meldet dies in der Standardfehlerausgabe und wartet, bis Sie die Sandbox fortsetzen. Drücken Sie Strg+C, um nicht länger zu warten. Ein Befehl, der beim Pausieren bereits läuft, wird nach dem Fortsetzen weiter ausgeführt. Während der Pause zeigt die CLI möglicherweise keine Meldung an.

OwnSand startet keine Shell. Um Pipes, Variablen oder mehrere Befehle zu verwenden, starten Sie selbst eine Shell:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'cd /root && ls -l | wc -l'
```

In einer Windows-Sandbox:

```sh
delino ownsand sandbox exec <sandbox-id> -- cmd /c "dir C:\ & whoami"
```

### Optionen

| Flag                   | Standardwert                                 | Bedeutung                                                              |
| ---------------------- | -------------------------------------------- | ---------------------------------------------------------------------- |
| `--env <name>=<value>` | keiner                                       | Umgebungsvariable für den Befehl. Sie können das Flag mehrmals angeben |
| `--cwd <directory>`    | Verzeichnis des Hilfsprogramms im Gastsystem | Arbeitsverzeichnis. In einer Linux-Sandbox ist der Standardwert `/`    |
| `--timeout <duration>` | kein Zeitlimit                               | Befehl nach dieser Zeit beenden, zum Beispiel `10m`                    |
| `--output json`        | `text`                                       | Für jedes Ereignis ein JSON-Objekt ausgeben                            |
| `--binary`             | aus                                          | Mit `--output json` die Ausgabe als Base64 schreiben                   |

Geben Sie die Flags vor der Sandbox-ID oder direkt danach an, aber vor `--`.

Andere Benutzer Ihres Computers, die Prozesse auflisten können, sehen die Werte von `--env`. Schreiben Sie ein Secret in eine Datei mit dem Modus `0600` in der Sandbox und lesen Sie die Datei im Befehl ein.

### Was einem Befehl zur Verfügung steht

- **Benutzer:** `root` in Linux- und macOS-Sandboxes und `LocalSystem` in Windows-Sandboxes.
- **Umgebung:** In einer Linux-Sandbox enthält `PATH` die üblichen Systemverzeichnisse und `HOME` hat den Wert `/root`. In einem Image, dessen Gasthilfsprogramm aus der Agent-Version 0.4.3 oder einer früheren stammt, hat `HOME` den Wert `/`. Verwenden Sie dort `--env HOME=/root` für Programme, die Dateien im Home-Verzeichnis speichern.
- **Eingabe:** Ein Befehl erhält weder eine Standardeingabe noch ein Terminal. Programme, die Rückfragen stellen, funktionieren nicht. Verwenden Sie deren Optionen für automatische Antworten, etwa `apt-get install -y`.
- **Größe:** Der Befehl, seine Umgebungsvariablen und sein Arbeitsverzeichnis dürfen zusammen höchstens 256 KiB groß sein. Schreiben Sie ein längeres Skript zuerst in eine Datei.

### Befehle mit langer Laufzeit

Der Befehl läuft unabhängig von der Verbindung auf dem Gerät. Wenn die Verbindung abbricht, stellt die CLI sie wieder her und setzt die Ausgabe fort.

- Strg+C beendet nur die CLI. Der Befehl läuft in der Sandbox weiter. Um einen Befehl zu beenden, verwenden Sie `--timeout` oder beenden Sie seinen Prozess mit einem zweiten Befehl.
- Die CLI kann die Verbindung zu einem früher gestarteten Befehl nicht wieder aufnehmen. Mit dem SDK geht das.
- Wenn das Zeitlimit abläuft, fordert OwnSand die Prozesse in einer Linux- oder macOS-Sandbox auf, sich zu beenden, und beendet sie 10 Sekunden später zwangsweise. In einer Windows-Sandbox beendet OwnSand sie sofort.
- Für den Fall eines Verbindungsabbruchs speichert das Gerät jeweils die letzten 8 MiB der Standardausgabe und der Standardfehlerausgabe. Hat die CLI mehr Ausgabe als diese verpasst, gibt sie `warning: output was lost` aus. Schreiben Sie große Ausgaben in eine Datei in der Sandbox und lesen Sie die Datei aus.

Um einen Prozess zu starten, der nach dem Ende des Befehls weiterläuft, führen Sie ihn im Hintergrund aus und leiten Sie seine Ausgabe in eine Datei um:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'nohup my-server > /var/log/my-server.log 2>&1 &'
```

### Exit-Status {#exit-status}

| Status        | Bedeutung                                                                                                              |
| ------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `0` bis `255` | Exit-Code des Befehls                                                                                                  |
| `124`         | Das Zeitlimit hat den Befehl beendet                                                                                   |
| `125`         | Die Sandbox wurde vor dem Befehl beendet                                                                               |
| `127`         | Der Befehl konnte nicht gestartet werden, zum Beispiel weil das Programm nicht existiert                               |
| `128` + n     | Signal n hat den Befehl beendet                                                                                        |
| `130`         | Sie haben Strg+C gedrückt                                                                                              |
| `255`         | Die Verbindung ist fehlgeschlagen oder Ausgabedaten sind verloren gegangen. Der Befehl wurde möglicherweise ausgeführt |

Ein Befehl kann selbst dieselben Zahlen verwenden. Verwenden Sie für ein eindeutiges Ergebnis in einem Skript die JSON-Ausgabe.

### JSON-Ausgabe

```sh
delino ownsand sandbox exec --output json <sandbox-id> -- /bin/sh -c 'echo hello; exit 3'
```

```json
{"event":"started","exec_id":"<exec-id>"}
{"event":"stdout","exec_id":"<exec-id>","offset":0,"data":"hello\n"}
{"event":"exited","exec_id":"<exec-id>","exit_code":3,"timed_out":false,"transport":"peer-to-peer"}
```

Die letzte Zeile enthält das Ergebnis: `exited`, `failed`, `sandbox_ended` oder `data_path_error`. Mit `--output json` ist der Exit-Status bei jedem vollständigen Ergebnis 0, auch wenn der Befehl fehlgeschlagen ist. Lesen Sie `exit_code` aus der letzten Zeile aus. Der Status ist 255, wenn die Verbindung fehlgeschlagen ist oder Ausgabedaten verloren gegangen sind.

## Dateien kopieren {#copy-files}

Eine Datei in die Sandbox kopieren:

```sh
delino ownsand file write <sandbox-id> /root/project.tar.gz --from project.tar.gz
```

Eine Datei aus der Sandbox kopieren:

```sh
delino ownsand file read <sandbox-id> /root/result.json --to result.json
```

Ohne `--from` und `--to` verwendet die CLI die Standardeingabe und die Standardausgabe:

```sh
tar -cz src | delino ownsand file write <sandbox-id> /root/src.tar.gz
delino ownsand sandbox exec <sandbox-id> -- tar -xzf /root/src.tar.gz -C /root
```

Es gibt keinen Befehl zum Kopieren eines Verzeichnisses. Packen Sie es wie in diesem Beispiel mit `tar`.

Regeln:

- Der Pfad in der Sandbox muss absolut sein, etwa `/root/file` oder `C:\work\file`.
- Das übergeordnete Verzeichnis muss vorhanden sein. Erstellen Sie es zuerst mit einem Befehl.
- `file write` ersetzt eine vorhandene Datei. Der neue Inhalt wird am Ende in einem Schritt sichtbar, sodass ein Programm nie eine unvollständige Datei liest. Wenn die Übertragung abbricht, bleibt die alte Datei erhalten.
- `--mode` legt die Berechtigungen als Oktalzahl fest. Der Standardwert ist `0644`. Verwenden Sie für ein Secret `--mode 0600`. Windows-Sandboxes ignorieren den Modus.
- `file read` liest nur reguläre Dateien. Die Sandbox erstellt zuerst eine private Kopie der Datei. So erhalten Sie immer eine konsistente Version, aber die Sandbox benötigt genauso viel freien Speicherplatz, wie die Datei belegt.
- `file read --to` ersetzt die lokale Datei erst nach vollständiger Übertragung.

## Direkte Verbindung und Relay {#transport}

Die CLI versucht zunächst, eine direkte, verschlüsselte Verbindung zum Gerät herzustellen. Wenn die Netzwerke dies nicht innerhalb von etwa 10 Sekunden zulassen, verwendet die CLI das Relay von Delino. Das Relay leitet die Daten weiter, ohne sie zu speichern, seine Nutzung ist jedoch [kostenpflichtig](/de/guide/accounts-billing/prices).

Mit `--transport` oder der Variablen `OWNSAND_TRANSPORT` ändern Sie dieses Verhalten:

| Wert           | Wirkung                                                                                     |
| -------------- | ------------------------------------------------------------------------------------------- |
| `auto`         | Zuerst direkte Verbindung, dann Relay. Dies ist die Standardeinstellung                     |
| `peer-to-peer` | Nur direkte Verbindung. Der Vorgang schlägt fehl, wenn keine direkte Verbindung möglich ist |
| `relay`        | Nur Relay                                                                                   |

Um zu sehen, welche Verbindung ein Befehl verwendet hat, fügen Sie `--verbose` hinzu oder lesen Sie `transport` im JSON-Ergebnis aus. Unter [Netzwerk](/de/guide/ownsand/networking) finden Sie die Firewall-Regeln für direkte Verbindungen.

## Nächste Schritte

- [Befehlszeilentool](/de/guide/ownsand/cli): alle Befehle und Variablen.
- [Go SDK](/de/guide/ownsand/go-sdk): dieselben Operationen in einem Programm.
