# Geräte verwalten

Der Inhaber und die OwnSand-[Administratoren](/de/guide/ownsand/organizations#roles) können die Limits eines Geräts festlegen, seine Updates steuern und es entfernen. Alle mit Zugriff auf OwnSand können die Geräte sehen.

## Gerätestatus

Die Geräteliste in der Konsole und `delino ownsand device list` zeigen die folgenden Status an:

| Status   | Bedeutung                                                                                                                                      |
| -------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| Online   | Der Agent ist verbunden. Dem Gerät können Sandboxes zugewiesen werden, sofern seine Limits dies zulassen                                       |
| Offline  | Der Agent ist nicht verbunden. Seine Sandboxes werden als **Nicht erreichbar** angezeigt und dem Gerät werden keine neuen Sandboxes zugewiesen |
| Entfernt | Das Gerät wurde aus der Organisation entfernt                                                                                                  |

OwnSand markiert ein Gerät als offline, sobald die Verbindung getrennt wird oder 45 Sekunden seit der letzten Nachricht des Agenten vergangen sind. Auf der Geräteseite werden außerdem die Kapazität des Hosts, die unterstützten Gastbetriebssysteme und der Zeitpunkt des letzten Kontakts angezeigt.

Wenn ein Gerät offline ist, können seine Sandboxes weiterlaufen. Der Agent setzt ihre Zeitlimits auch ohne Verbindung durch. Sobald das Gerät wieder verbunden ist, zeigt OwnSand den tatsächlichen Status jeder Sandbox an.

## Limits festlegen {#limits}

Die Limits geben an, wie viele Ressourcen alle Sandboxes auf dem Gerät zusammen nutzen dürfen. Bei einem neuen Gerät sind die Limits 0, daher führt es keine Sandboxes aus.

1. Öffnen Sie in der Konsole **Geräte** und wählen Sie das Gerät aus.
2. Ändern Sie unter **Limits** die Werte.
3. Wählen Sie **Limits speichern**.

| Limit                          | Bedeutung                                                                                       |
| ------------------------------ | ----------------------------------------------------------------------------------------------- |
| **vCPU-Limit**                 | Gesamtzahl der vCPUs. Eine einzelne Sandbox kann nie mehr vCPUs als diesen Wert erhalten        |
| **Arbeitsspeicherlimit (MiB)** | Gesamter Arbeitsspeicher                                                                        |
| **Speicherplatzlimit (GiB)**   | Gesamte Festplattenkapazität der Sandboxes                                                      |
| **vCPU-Überbuchung**           | 100 % bis 400 % in Schritten von 25 %. OwnSand kann diesen Prozentsatz des vCPU-Limits zuweisen |

- Wählen Sie die Limits so, dass genügend Arbeits- und Festplattenspeicher für das Betriebssystem des Geräts verbleibt. OwnSand gleicht Ihre Limits nicht mit der Kapazität des Hosts ab.
- Snapshots und Basis-Images werden nicht auf das Festplattenlimit angerechnet, belegen aber Festplattenspeicher. Zusätzlich zum Limit prüft OwnSand den vom Gerät gemeldeten freien Festplattenspeicher.
- Nutzen Sie die Überbuchung, wenn die Sandboxes die meiste Zeit im Leerlauf sind, etwa bei Programmieragenten, die auf ein Modell warten. Für Arbeits- und Festplattenspeicher ist keine Überbuchung möglich.
- Sie können ein Limit unterhalb der aktuellen Nutzung festlegen. Die bestehenden Sandboxes laufen weiter und dem Gerät werden erst wieder neue Sandboxes zugewiesen, wenn genügend Kapazität frei ist.
- Sandboxes mit dem Status „Wird erstellt“, „Wird ausgeführt“, „Pausiert“ und „Wird gelöscht“ belegen Kapazität. Eine pausierte Sandbox behält ihre vCPUs und ihren Arbeitsspeicher.

## Gerät leeren {#drain}

OwnSand hat keinen Schalter zum Deaktivieren eines Geräts. Um die Zuweisung neuer Sandboxes zu verhindern, setzen Sie die Limits auf 0:

1. Notieren Sie die aktuellen Limits.
2. Setzen Sie die Limits für vCPUs, Arbeitsspeicher und Festplattenspeicher auf `0` und speichern Sie sie. Neue Sandboxes werden anderen Geräten zugewiesen.
3. Warten Sie, bis die Sandboxes beendet sind, oder löschen Sie sie. Filtern Sie die Sandbox-Liste nach Gerät, um sie anzuzeigen. Die Liste zeigt die Sandboxes, die SandRun erstellt, nicht an. Warten Sie, bis diese beendet sind, oder brechen Sie die zugehörige Arbeit in SandRun ab.
4. Führen Sie die Wartungsarbeiten durch.
5. Setzen Sie die Limits auf die vorherigen Werte zurück.

**Warnung:** Wenn Sie den Agenten stoppen oder neu starten oder den Computer neu starten, werden alle Sandboxes auf dem Gerät beendet, auch die pausierten. Sie werden mit dem Status **Fehlgeschlagen** und dem Grund **Auf dem Gerät verloren** angezeigt. Snapshots bleiben erhalten.

## Agenten aktualisieren {#updates}

Der Agent kann sich selbst aktualisieren. Er lädt eine signierte Version herunter, prüft die Signatur und den Hashwert und installiert die Version, wenn sich auf dem Gerät keine Sandboxes befinden und keine Snapshot-Übertragung läuft. Anschließend startet der Dienst die neue Version.

Die Richtlinie der Organisation legt fest, welche Version die Geräte erhalten. Ein Inhaber oder Administrator kann sie unter **Einstellungen**, **Allgemein & Richtlinie**, **Richtlinie für die Agent-Version** ändern:

| Aktualisierungsmodus           | Auswirkung                                                                                                                                      |
| ------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| **Standardversion übernehmen** | Die Geräte installieren die von OwnSand ausgewählte Standardversion. Dies ist die Standardeinstellung. Eine ältere Version wird nie installiert |
| **Version fixieren**           | Die Geräte installieren die von Ihnen angegebene Version, auch wenn sie älter ist                                                               |
| **Updates aussetzen**          | Die Geräte behalten ihre aktuelle Version                                                                                                       |

Die Standardversion kann älter sein als die neueste auf GitHub veröffentlichte Version. Wenn eine Version aus Sicherheitsgründen zurückgezogen wird, erhalten Geräte mit dieser Version in jedem Modus die Standardversion.

Die Geräteliste zeigt neben der Agentenversion den Aktualisierungsstatus an:

| Status                                         | Bedeutung                                                                                                           |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| **Auf dem neuesten Stand**                     | Kein Update erforderlich                                                                                            |
| **Wird heruntergeladen**                       | Der Agent lädt die Version gerade herunter und prüft sie                                                            |
| **Wartet auf Leerlauf**                        | Das Update ist bereit. Der Agent installiert es, sobald keine Sandboxes mehr vorhanden sind                         |
| **Wird installiert**                           | Der Agent installiert gerade das Update. Währenddessen werden dem Gerät keine Sandboxes zugewiesen                  |
| **Update fehlgeschlagen**                      | Der Download, die Prüfung oder die Installation ist fehlgeschlagen. Die Ursache finden Sie im Agentenprotokoll      |
| **Version zurückgezogen, wartet auf Leerlauf** | Die Version wurde zurückgezogen. Dem Gerät werden bis zur Installation des Updates keine neuen Sandboxes zugewiesen |

Wenn ein Gerät länger als 24 Stunden auf den Leerlauf wartet, weist OwnSand ihm bis zur Installation des Updates keine neuen Sandboxes mehr zu. Sandboxes mit einer maximalen TTL werden nach spätestens 7 Tagen beendet. Eine Sandbox [ohne maximale TTL](/de/guide/ownsand/sandboxes#no-maximum-ttl) kann das Update länger verzögern. Löschen Sie sie, damit der Agent das Update installieren kann.

### Eine Version manuell installieren

Unter Linux und macOS können Sie die ausführbare Datei ersetzen. [Leeren Sie zuerst das Gerät](#drain). Laden Sie dann die Version herunter und prüfen Sie ihren Hashwert wie bei der Erstinstallation. Führen Sie anschließend folgenden Befehl aus:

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

Wenn Sie [Umgebungsvariablen](/de/guide/ownsand/agent#environment-variables) für den Agenten verwenden, setzen Sie diese vor `service install` erneut.

## Gerät entfernen {#remove}

1. Öffnen Sie in der Konsole **Geräte** und wählen Sie das Gerät aus.
2. Wählen Sie unter **Gerät entfernen** die Option **Gerät entfernen** und bestätigen Sie die Auswahl.

Beim Entfernen eines Geräts geschieht Folgendes:

- Die Zugangsdaten des Geräts werden widerrufen.
- Die Sandboxes des Geräts werden mit dem Grund **Gerät entfernt** beendet.
- Die Snapshots des Geräts und die Vorlagen, die diese verwenden, werden gelöscht. Exportierte Snapshots bleiben ebenso erhalten wie Snapshots, von denen ein anderes Gerät eine Kopie hat.
- Der Agent wird angewiesen, alle lokalen Daten einschließlich der Basis-Images zu löschen. Wenn das Gerät offline ist, führt der Agent diesen Schritt aus, sofern innerhalb eines Jahres wieder eine Verbindung hergestellt wird.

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

`ownsand-agent reset --yes` löscht alle Sandboxes, Snapshots, Basis-Images und den Geräteschlüssel auf dem Computer. OwnSand wird darüber nicht informiert. Verwenden Sie den Befehl in folgenden Fällen:

- Das Gerät wurde vor mehr als einem Jahr aus der Organisation entfernt oder kann keine Verbindung mehr herstellen.
- Sie möchten den Computer in einer anderen Organisation registrieren. Entfernen Sie ihn zuerst aus seiner aktuellen Organisation.

Stoppen Sie vor dem Zurücksetzen den Dienst:

```sh
sudo systemctl stop ownsand-agent
sudo ownsand-agent reset --yes
```

Um den Computer wieder zu verwenden, registrieren Sie ihn mit einem neuen Token, installieren Sie die Basis-Images und starten Sie den Dienst. OwnSand behandelt ihn als neues Gerät, daher sind seine Limits 0.

## Nächste Schritte

- [Geräteagent](/de/guide/ownsand/agent): Befehle, Variablen und Dateien.
- [Fehlerbehebung](/de/guide/ownsand/troubleshooting): Offlinegeräte und fehlgeschlagene Prüfungen.
