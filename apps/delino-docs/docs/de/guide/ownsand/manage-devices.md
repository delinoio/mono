# Geräte verwalten

Der Inhaber und die [Administratoren](/de/guide/ownsand/organizations#roles) von OwnSand können die Limits eines Geräts festlegen, seine Updates steuern und es entfernen. Alle Personen mit Zugriff auf OwnSand können die Geräte sehen.

## Gerätestatus

Die Geräteliste in der Konsole und `delino ownsand device list` zeigen folgende Status an:

| Status   | Bedeutung                                                                                                                           |
| -------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| Online   | Der Agent ist verbunden. Das Gerät kann Sandboxes erhalten, wenn seine Limits dies zulassen                                         |
| Offline  | Der Agent ist nicht verbunden. Seine Sandboxes werden als **Nicht erreichbar** angezeigt und das Gerät erhält keine neuen Sandboxes |
| Entfernt | Das Gerät wurde aus der Organisation entfernt                                                                                       |

OwnSand markiert ein Gerät als offline, sobald die Verbindung geschlossen wird oder 45 Sekunden seit der letzten Nachricht des Agenten vergangen sind. Auf der Geräteseite sehen Sie außerdem die Kapazität des Hosts, die unterstützten Gastbetriebssysteme und den Zeitpunkt des letzten Kontakts. `delino ownsand device list` und `delino ownsand device get` zeigen zudem die aktuelle Host-Auslastung (`CPU_BUSY`, `AVAILABLE_MEMORY`) sowie an, ob neue Aufträge lokal pausiert sind (`NEW_WORK_PAUSED`).

Wenn ein Gerät offline ist, können seine Sandboxes weiterlaufen. Der Agent setzt ihre Zeitlimits auch ohne Verbindung durch. Sobald das Gerät wieder verbunden ist, zeigt OwnSand den tatsächlichen Status jeder Sandbox an.

## Limits festlegen {#limits}

Die Limits legen fest, wie viele Ressourcen alle Sandboxes auf dem Gerät zusammen nutzen können. Bei einem neuen Gerät sind die Limits auf 0 gesetzt, sodass darauf keine Sandboxes laufen.

1. Öffnen Sie in der Konsole **Geräte** und wählen Sie das Gerät aus.
2. Ändern Sie unter **Limits** die Werte.
3. Wählen Sie **Limits speichern**.

| Limit                          | Bedeutung                                                                                       |
| ------------------------------ | ----------------------------------------------------------------------------------------------- |
| **vCPU-Limit**                 | Gesamtzahl der vCPUs. Eine einzelne Sandbox kann nie mehr vCPUs als diesen Wert erhalten        |
| **Arbeitsspeicherlimit (MiB)** | Gesamter Arbeitsspeicher                                                                        |
| **Speicherplatzlimit (GiB)**   | Gesamte Festplattengröße aller Sandboxes                                                        |
| **vCPU-Überbuchung**           | 100 % bis 400 % in Schritten von 25 %. OwnSand kann diesen Prozentsatz des vCPU-Limits zuweisen |

- Wählen Sie die Limits so, dass genügend Arbeitsspeicher und Festplattenspeicher für das Betriebssystem des Geräts verbleiben. OwnSand gleicht Ihre Limits nicht mit der Kapazität des Hosts ab.
- Snapshots und Basis-Images werden nicht auf das Festplattenlimit angerechnet, belegen aber Festplattenspeicher. Zusätzlich zum Limit prüft OwnSand den freien Festplattenspeicher, den das Gerät meldet.
- Nutzen Sie die Überbuchung, wenn Sandboxes die meiste Zeit im Leerlauf sind, etwa bei Programmieragenten, die auf ein Modell warten. Arbeitsspeicher und Festplattenspeicher können Sie nicht überbuchen.
- Sie können ein Limit unterhalb der aktuellen Nutzung festlegen. Bestehende Sandboxes laufen weiter und das Gerät erhält keine neuen Sandboxes, bis wieder genügend Kapazität frei ist.
- Sandboxes belegen Kapazität, während sie erstellt werden, laufen, pausiert sind oder gelöscht werden. Eine pausierte Sandbox behält ihre vCPUs und ihren Arbeitsspeicher, sofern der Agent nicht [ihren Arbeitsspeicher auf der Festplatte speichert](/de/guide/ownsand/sandboxes#pause). Nicht beanspruchte Warm-Pool-Sandboxes zählen ebenfalls zu den Gerätelimits und weichen regulären Workloads.

## Gerät leeren {#drain}

In der Konsole und der CLI gibt es keinen Fernschalter zum Deaktivieren eines Geräts (lokale Desktop-Apps wie Lino können neue Aufträge lokal auf dem Gerät pausieren). Damit das Gerät aus der Ferne keine neuen Sandboxes erhält, setzen Sie die Limits auf 0:

1. Notieren Sie sich die aktuellen Limits.
2. Setzen Sie die Limits für vCPUs, Arbeitsspeicher und Festplattenspeicher auf `0` und speichern Sie die Änderungen. Neue Sandboxes werden anderen Geräten zugewiesen.
3. Warten Sie, bis die Sandboxes beendet sind, oder löschen Sie sie. Filtern Sie die Sandbox-Liste nach Gerät, um die Sandboxes anzuzeigen. Die Liste enthält keine Sandboxes, die SandRun erstellt. Warten Sie, bis diese beendet sind, oder brechen Sie die zugehörigen Aufgaben in SandRun ab.
4. Führen Sie die Wartungsarbeiten durch.
5. Setzen Sie die Limits auf die vorherigen Werte zurück.

**Warnung:** Wenn Sie den Agenten stoppen oder neu starten oder den Computer neu starten, werden alle Sandboxes beendet. Ausgenommen sind pausierte Sandboxes mit einem [vollständig gespeicherten Arbeitsspeicherzustand](/de/guide/ownsand/sandboxes#pause). Verlorene Sandboxes werden als **Fehlgeschlagen** mit dem Grund **Auf dem Gerät verloren** angezeigt. Snapshots bleiben erhalten.

## Agenten aktualisieren {#updates}

Der Agent kann sich selbst aktualisieren. Er lädt eine signierte Version herunter, prüft die Signatur und den Hashwert und installiert die Version, sobald sich das Gerät im Leerlauf befindet. Eine Sandbox blockiert das Update, es sei denn, sie ist pausiert und ihr Arbeitsspeicherzustand wurde vollständig gespeichert. Auch die Übertragung und Wiederherstellung von Snapshots blockieren die Installation. Anschließend startet der Dienst die neue Version.

Die Richtlinie der Organisation legt fest, welche Version die Geräte erhalten. Der Inhaber oder ein Administrator kann sie unter **Einstellungen** → **Allgemein & Richtlinie** → **Richtlinie für die Agent-Version** ändern:

| Updatemodus                    | Auswirkung                                                                                                                                      |
| ------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| **Standardversion übernehmen** | Die Geräte installieren die von OwnSand ausgewählte Standardversion. Dies ist die Standardeinstellung. Eine ältere Version wird nie installiert |
| **Version fixieren**           | Die Geräte installieren die von Ihnen eingegebene Version, auch wenn sie älter ist                                                              |
| **Updates aussetzen**          | Die Geräte behalten ihre Version                                                                                                                |

Die Standardversion kann älter sein als die neueste auf GitHub veröffentlichte Version. Wird eine Version aus Sicherheitsgründen widerrufen, erhalten Geräte mit dieser Version in jedem Modus die Standardversion.

Die Geräteliste zeigt neben der Agentenversion den Updatestatus an:

| Status                                         | Bedeutung                                                                                                 |
| ---------------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| **Auf dem neuesten Stand**                     | Es ist kein Update erforderlich                                                                           |
| **Wird heruntergeladen**                       | Der Agent lädt die Version herunter und prüft sie                                                         |
| **Wartet auf Leerlauf**                        | Das Update ist bereit. Der Agent installiert es, sobald sich das Gerät im Leerlauf befindet               |
| **Wird installiert**                           | Der Agent installiert das Update. Währenddessen erhält das Gerät keine Sandboxes                          |
| **Update fehlgeschlagen**                      | Der Download, die Prüfung oder die Installation ist fehlgeschlagen. Die Ursache steht im Agentenprotokoll |
| **Version zurückgezogen, wartet auf Leerlauf** | Die Version wurde widerrufen. Das Gerät erhält keine neuen Sandboxes, bis das Update installiert ist      |

Wenn ein Gerät seit mehr als 24 Stunden auf den Leerlauf wartet, weist OwnSand ihm keine neuen Sandboxes mehr zu, bis das Update installiert ist. Sandboxes mit einer maximalen TTL enden nach spätestens 7 Tagen. Eine Sandbox [ohne maximale TTL](/de/guide/ownsand/sandboxes#no-maximum-ttl) kann das Update länger verzögern. Löschen Sie sie, damit der Agent das Update installieren kann.

### Eine Version selbst installieren

Unter Linux und macOS können Sie die ausführbare Datei ersetzen. [Leeren Sie zuerst das Gerät](#drain). Laden Sie dann die Version herunter, prüfen Sie ihren Hashwert wie bei der Erstinstallation und führen Sie folgenden Befehl aus:

```sh
sudo install -m 0755 <downloaded-file> /usr/local/bin/ownsand-agent
```

Starten Sie den Dienst mit dem Befehl für [Linux](/de/guide/ownsand/linux-devices#service) oder [macOS](/de/guide/ownsand/macos-devices#service) neu. Das Gerät bleibt registriert und behält seine Images und Snapshots.

Unter Windows führt der Dienst eine eigene Kopie des Agenten aus. Installieren Sie den Dienst mit der neuen Datei erneut. Führen Sie dazu in PowerShell als Administrator folgende Befehle aus:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
.\ownsand-agent.exe service install
sc.exe start ownsand-agent
```

Wenn Sie die [Umgebungsvariablen](/de/guide/ownsand/agent#environment-variables) des Agenten verwenden, setzen Sie sie vor `service install` erneut.

## Gerät entfernen {#remove}

1. Öffnen Sie in der Konsole **Geräte** und wählen Sie das Gerät aus.
2. Wählen Sie unter **Gerät entfernen** die Option **Gerät entfernen** und bestätigen Sie den Vorgang.

Wenn Sie ein Gerät entfernen, führt OwnSand folgende Schritte aus:

- OwnSand widerruft die Zugangsdaten des Geräts.
- OwnSand beendet die Sandboxes des Geräts mit dem Grund **Gerät entfernt**.
- OwnSand löscht die Snapshots des Geräts und die Vorlagen, die sie verwenden. Exportierte Snapshots und auf ein anderes Gerät kopierte Snapshots bleiben erhalten.
- OwnSand weist den Agenten an, alle seine lokalen Daten einschließlich der Basis-Images zu löschen. Ist das Gerät offline, löscht der Agent die Daten, wenn er innerhalb eines Jahres wieder eine Verbindung herstellt.

Deinstallieren Sie anschließend den Agenten auf dem Gerät. Unter Linux:

```sh
sudo systemctl disable --now ownsand-agent
sudo rm /etc/systemd/system/ownsand-agent.service /usr/local/bin/ownsand-agent
sudo systemctl daemon-reload
```

Unter macOS:

```sh
sudo launchctl bootout system/io.delino.ownsand-agent
sudo rm /Library/LaunchDaemons/io.delino.ownsand-agent.plist /usr/local/bin/ownsand-agent
```

Unter Windows in PowerShell als Administrator:

```powershell
sc.exe stop ownsand-agent
sc.exe delete ownsand-agent
Remove-Item -Recurse "$env:ProgramFiles\OwnSand Agent"
```

## Gerät zurücksetzen {#reset}

`ownsand-agent reset --yes` löscht alle Sandboxes, Snapshots, Basis-Images und den Geräteschlüssel auf dem Computer. OwnSand wird darüber nicht benachrichtigt. Verwenden Sie den Befehl in folgenden Fällen:

- Das Gerät wurde vor mehr als einem Jahr aus der Organisation entfernt oder kann keine Verbindung mehr herstellen.
- Sie möchten den Computer bei einer anderen Organisation registrieren. Entfernen Sie ihn zunächst aus seiner aktuellen Organisation.

Stoppen Sie vor dem Zurücksetzen den Dienst:

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

Um den Computer wieder zu verwenden, [registrieren Sie ihn](/de/guide/ownsand/quickstart#enroll-the-device), installieren Sie die Basis-Images und starten Sie den Dienst. OwnSand behandelt ihn als neues Gerät, daher sind seine Limits auf 0 gesetzt.

## Nächste Schritte

- [Geräteagent](/de/guide/ownsand/agent): Befehle, Variablen und Dateien.
- [Fehlerbehebung](/de/guide/ownsand/troubleshooting): Geräte im Offlinestatus und fehlgeschlagene Prüfungen.
