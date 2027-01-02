# Sandboxes

Eine Sandbox ist eine virtuelle Maschine auf einem Ihrer Geräte. Alle Personen mit [Zugriff auf OwnSand](/de/guide/ownsand/organizations#roles) können Sandboxes erstellen und die Sandboxes der Organisation nutzen und löschen. Das ist auch mit jedem API-Schlüssel der Organisation möglich. Die von [SandRun](/de/guide/sandrun) erstellten Sandboxes sind für diese Personen und API-Schlüssel nicht sichtbar, belegen aber Kapazität auf denselben Geräten.

## Sandbox erstellen {#create}

Sie benötigen ein Gerät, das online ist, dessen Limits festgelegt sind und auf dem das gewünschte Basisimage, der gewünschte Snapshot oder die gewünschte Vorlage verfügbar ist.

### In der Konsole

1. Öffnen Sie **Sandboxes** und wählen Sie **Sandbox erstellen**.
2. Wählen Sie die **Quelle**: ein Basisimage, eine Vorlage oder einen Snapshot.
3. Passen Sie Ressourcen, Zeitlimits, Netzwerk und Gerät nach Bedarf an. Im Formular sind 2 vCPUs, 4096 MiB Arbeitsspeicher, 20 GiB Festplattenspeicher, eine Inaktivitäts-TTL von 60 Minuten, eine maximale TTL von 24 Stunden und ausgehender Netzwerkzugriff voreingestellt.
4. Wählen Sie **Erstellen**. Die neue Sandbox zeigt zunächst den Status **Wird erstellt** und dann **Läuft** an.

### Mit der CLI

```sh
delino ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

Der Befehl wartet, bis die Sandbox läuft. Wenn die Sandbox fehlschlägt, endet der Befehl mit Status 1. Damit der Befehl ohne Wartezeit zurückkehrt, verwenden Sie `--wait=false`.

Verwenden Sie in einem Skript die JSON-Ausgabe:

```bash
sandbox_id="$(delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --output json | jq -r .sandbox_id)"
```

## Optionen zum Erstellen {#options}

| Option                         | CLI-Flags                                 | Erforderlich | Regeln                                                                                                                                 |
| ------------------------------ | ----------------------------------------- | ------------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| Quelle                         | `--image`, `--template` oder `--snapshot` | ja           | Genau eine. Für `--image` sind `linux`, `macos` oder `windows` zulässig                                                                |
| vCPUs                          | `--vcpu`                                  | ja           | Mindestens 1 und höchstens das vCPU-Limit des Geräts                                                                                   |
| Arbeitsspeicher                | `--memory`                                | ja           | In MiB                                                                                                                                 |
| Festplattenspeicher            | `--disk`                                  | ja           | In GiB. Mindestens so groß wie das Basisimage oder die Festplatte des Snapshots                                                        |
| Inaktivitäts-TTL               | `--idle-ttl`                              | ja           | Nicht länger als die maximale TTL. Ohne maximale TTL höchstens 7 Tage                                                                  |
| Maximale TTL                   | `--max-ttl`                               | nein         | Höchstens 7 Tage (`7d` oder `168h`). Ohne diese Option hat die Sandbox [keine maximale Lebensdauer](#no-maximum-ttl)                   |
| Priorität                      | `--priority`                              | nein         | `high`, `normal` (Standard) oder `low`. Wartende Anfragen mit höherer Priorität starten zuerst. Nur CLI und SDK                        |
| Wartezeit in der Warteschlange | `--max-queue-wait`                        | nein         | Wie lange auf Kapazität gewartet wird, höchstens `24h`. Ohne diese Option wird nur die sofortige Platzierung versucht. Nur CLI und SDK |
| Netzwerk                       | `--network`                               | nein         | `outbound` (Standard) oder `none`. Windows-Sandboxes erfordern `none`                                                                  |
| Gerät                          | `--device`                                | nein         | ID des zu verwendenden Geräts                                                                                                          |
| Gerätefilter                   | `--os`, `--arch`                          | nein         | `linux`, `macos` oder `windows` und `amd64` oder `arm64`                                                                               |
| Labels                         | `--label <key>=<value>`                   | nein         | Höchstens 32. Ein Schlüssel hat 1 bis 63 Byte, ein Wert höchstens 255 Byte                                                             |

Die CLI akzeptiert Zeitangaben wie `90s`, `30m`, `8h` und `7d`. Priorität (`--priority`) und Wartezeit in der Warteschlange (`--max-queue-wait`) sind reine CLI- und SDK-Optionen und erscheinen nicht im Dialog **Sandbox erstellen** der Konsole.

**Warnung:** Geben Sie in Labels keine Secrets an. Alle Mitglieder können die Labels lesen, ebenso ist dies mit allen API-Schlüsseln möglich.

Nach dem Erstellen einer Sandbox können Sie deren Ressourcen, Zeitlimits, Netzwerk und Labels nicht mehr ändern. Die CLI kann nicht nach Labels filtern. In der Konsole berücksichtigt die Suche auf der Seite **Sandboxes** auch Labels.

## So wählt OwnSand ein Gerät aus {#placement}

Vor einer Kaltplatzierung prüft `CreateSandbox` zuerst, ob in einem Warm-Pool der Organisation eine passende laufende VM bereitsteht. Ist keine vorhanden, wählt OwnSand ein Gerät für die Kaltplatzierung aus.

Ohne `--device` berücksichtigt OwnSand jedes Gerät, das:

- online ist und den Filtern entspricht,
- das Betriebssystem der Sandbox ausführen kann und über die Quelle verfügt,
- ausgehenden Netzwerkzugriff unterstützt, falls die Sandbox ihn benötigt,
- innerhalb seiner Limits über genügend freie vCPUs, Arbeitsspeicher und Festplattenspeicher verfügt und auf dessen Computer zudem genügend freier Festplattenspeicher und verfügbarer Arbeitsspeicher vorhanden sind.

Aus diesen Geräten wählt OwnSand das am wenigsten ausgelastete aus. Für jedes Gerät ermittelt OwnSand den höchsten der folgenden Werte: die prozentuale Auslastung jedes einzelnen Limits sowie die CPU- und Arbeitsspeicherauslastung des Computers. OwnSand wählt das Gerät aus, bei dem dieser Wert am niedrigsten ist. Bei einem Snapshot mit gespeichertem Arbeitsspeicherzustand hat das Gerät Vorrang, das den Arbeitsspeicher wiederherstellen kann. Mit `--device` wendet OwnSand dieselben Regeln nur auf das angegebene Gerät an.

Wenn derzeit kein Gerät geeignet ist, aber später eines geeignet sein könnte, gibt die sofortige Platzierung den Fehlercode `unavailable` zurück. Wenn kein Gerät die Anforderungen jemals erfüllen kann, lautet der Code `failed_precondition`. Die Meldung nennt den Grund. Unter [Fehlerbehebung](/de/guide/ownsand/troubleshooting#placement-errors) finden Sie eine Liste aller Gründe.

Mit einer maximalen Wartezeit in der Warteschlange versetzt ein vorübergehender Kapazitätsmangel die Sandbox in den Zustand **In der Warteschlange**, statt `unavailable` zurückzugeben. Eine Sandbox in der Warteschlange belegt keine Gerätekapazität. OwnSand startet Sandboxes in der Warteschlange nach Priorität (`high`, `normal` oder `low`; Standard ist `normal`) und bei gleicher Priorität nach Erstellungsreihenfolge. OwnSand beendet die Sandbox mit **Wartezeit abgelaufen** (`queue-expired`), wenn die maximale Wartezeit in der Warteschlange endet. Wenn die maximale TTL zuerst endet, beendet OwnSand die Sandbox mit **Maximale TTL abgelaufen** (`max-ttl-expired`). Wenn Sie eine Sandbox in der Warteschlange löschen, wird sie mit **Abgebrochen** (`canceled`) beendet.

## Status {#states}

| Konsole                  | CLI                         | Bedeutung                                                                                                        |
| ------------------------ | --------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| **In der Warteschlange** | `SANDBOX_STATE_QUEUED`      | Die Sandbox wartet auf ein Gerät. Sie belegt keine Gerätekapazität.                                              |
| **Wird erstellt**        | `SANDBOX_STATE_CREATING`    | Das Gerät bereitet die Festplatte vor und startet die virtuelle Maschine                                         |
| **Läuft**                | `SANDBOX_STATE_RUNNING`     | Die Sandbox nimmt Befehle und Dateioperationen an                                                                |
| **Pausiert**             | `SANDBOX_STATE_PAUSED`      | Die virtuelle Maschine ist angehalten, der Inhalt des Arbeitsspeichers bleibt erhalten                           |
| **Wird gelöscht**        | `SANDBOX_STATE_DELETING`    | Das Gerät löscht die Sandbox                                                                                     |
| **Gelöscht**             | `SANDBOX_STATE_DELETED`     | Die Sandbox wurde beendet. Ihre Festplatte ist gelöscht                                                          |
| **Fehlgeschlagen**       | `SANDBOX_STATE_FAILED`      | Die Sandbox konnte nicht gestartet werden oder ging auf dem Gerät verloren. Ihre Festplatte ist gelöscht         |
| **Nicht erreichbar**     | `SANDBOX_STATE_UNREACHABLE` | Das Gerät ist offline. OwnSand zeigt auch den letzten bekannten Status an. Die Sandbox läuft möglicherweise noch |

Die Konsole und `delino ownsand sandbox list` blenden gelöschte und fehlgeschlagene Sandboxes aus. Um sie anzuzeigen, wählen Sie **Beendete Sandboxes anzeigen** oder verwenden Sie `--include-ended`. OwnSand bewahrt den Datensatz einer beendeten Sandbox 30 Tage lang auf.

Bei einer gelöschten oder fehlgeschlagenen Sandbox wird einer der folgenden Gründe angegeben:

| Konsole                              | CLI                    | Ursache                                                                                       |
| ------------------------------------ | ---------------------- | --------------------------------------------------------------------------------------------- |
| **Durch Aufrufer gelöscht**          | `deleted-by-caller`    | Eine Person oder ein Programm hat die Sandbox gelöscht                                        |
| **Leerlauf-TTL abgelaufen**          | `idle-ttl-expired`     | Während der gesamten Inaktivitäts-TTL gab es keine Aktivität                                  |
| **Maximale TTL abgelaufen**          | `max-ttl-expired`      | Die Sandbox hat ihr maximales Alter erreicht                                                  |
| **Gerät entfernt**                   | `device-removed`       | Das Gerät wurde aus der Organisation entfernt                                                 |
| **Organisation gelöscht**            | `organization-deleted` | Die Organisation wurde gelöscht                                                               |
| **Erstellung fehlgeschlagen**        | `create-failed`        | Das Gerät konnte die Sandbox nicht starten                                                    |
| **Auf dem Gerät verloren**           | `lost-on-device`       | Der Agent oder der Computer wurde neu gestartet oder die virtuelle Maschine wurde angehalten  |
| **Wiederherstellung fehlgeschlagen** | `restore-failed`       | Der gespeicherte Arbeitsspeicherzustand konnte beim Fortsetzen nicht wiederhergestellt werden |
| **Wartezeit abgelaufen**             | `queue-expired`        | Die Anfrage wartete länger als ihre maximale Wartezeit in der Warteschlange.                  |
| **Abgebrochen**                      | `canceled`             | Eine Person oder ein Programm hat die Sandbox in der Warteschlange vor dem Start gelöscht.    |

`sandbox list` zeigt die Kurzbezeichnungen aus der Tabelle an. `sandbox get` und die JSON-Ausgabe zeigen die vollständigen Bezeichnungen an, z. B. `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`.

## Zeitlimits {#time-limits}

Die **maximale TTL** beginnt mit der Erstellung der Sandbox und läuft auch dann weiter, wenn die Sandbox pausiert ist.

Die **Inaktivitäts-TTL** beginnt jedes Mal von Neuem, wenn:

- ein Befehl startet oder endet,
- eine Datei gelesen oder geschrieben wird,
- die Sandbox fortgesetzt wird.

Solange ein Befehl läuft, gilt die Sandbox nicht als inaktiv, selbst wenn der Befehl nichts ausgibt. Ein im Hintergrund weiterlaufender Prozess zählt nicht mehr als Aktivität, sobald der zugehörige Befehl beendet ist. Die Inaktivitäts-TTL läuft nicht, solange die Sandbox pausiert ist.

### Sandboxes ohne maximale TTL {#no-maximum-ttl}

Um eine Sandbox ohne maximale Lebensdauer zu erstellen, lassen Sie in der CLI `--max-ttl` weg oder wählen Sie in der Konsole **Keine maximale TTL**. Die Sandbox endet, wenn Sie sie löschen, ihre Inaktivitäts-TTL abläuft, ihr Gerät oder ihre Organisation entfernt wird oder sie fehlschlägt. Die Konsole zeigt für die maximale TTL **Unbegrenzt** an.

- Eine Inaktivitäts-TTL ist erforderlich und darf höchstens 7 Tage betragen.
- Die CLI akzeptiert für `--max-ttl` weder einen leeren Wert noch den Wert null. So hebt eine fehlende Shell-Variable das Limit nicht auf.
- Eine solche Sandbox kann ein [Agentenupdate](/de/guide/ownsand/manage-devices#updates) verzögern, da der Agent ein Update nur installiert, wenn keine Sandbox vorhanden ist.

Das Gerät setzt alle Zeitlimits auch dann durch, wenn es keine Verbindung zu OwnSand hat. Sie können die Zeitlimits nicht verlängern. Um Ihre Arbeit länger aufzubewahren, kopieren Sie die Dateien aus der Sandbox oder erstellen Sie einen [Snapshot](/de/guide/ownsand/snapshots-and-templates), bevor die Sandbox endet.

## Pausieren und fortsetzen {#pause}

Beim Pausieren werden die Prozessoren der virtuellen Maschine angehalten. Der Inhalt des Arbeitsspeichers und alle Prozesse bleiben erhalten. Die Prozesse laufen weiter, wenn Sie die Sandbox fortsetzen.

```sh
delino ownsand sandbox pause <sandbox-id>
delino ownsand sandbox resume <sandbox-id>
```

Öffnen Sie in der Konsole die Sandbox und wählen Sie **Pausieren** oder **Fortsetzen**.

- Standardmäßig behält eine pausierte Sandbox ihre vCPUs, ihren Arbeitsspeicher und ihren Festplattenspeicher. Bei einem Neustart des Agenten oder des Geräts geht sie verloren.
- Dateioperationen schlagen fehl, solange die Sandbox pausiert ist. Ein Befehl, den Sie mit [`sandbox exec`](/de/guide/ownsand/commands-and-files#run-a-command) starten, wartet, bis die Sandbox fortgesetzt wird.
- Beim Pausieren oder Fortsetzen wartet OwnSand bis zu 60 Sekunden auf das Gerät. Prüfen Sie nach einem `unavailable`-Fehler den Status der Sandbox, bevor Sie es erneut versuchen, da das Gerät den Vorgang möglicherweise noch abschließt.

### Arbeitsspeicher auf der Festplatte speichern (experimentell)

Diese Option hat bisher bei keiner nativen Laufzeitumgebung die vollständige Überprüfung bestanden. Um sie auszuprobieren, setzen Sie [`OWNSAND_AGENT_MEMORY_STATE_PAUSE=true`](/de/guide/ownsand/agent#environment-variables) und prüfen Sie, ob das Gerät den Test `memory-state-pause` für die Laufzeitumgebung besteht. Die Einstellung allein garantiert nicht, dass der Zustand gespeichert wird.

Wenn der Agent den Zustand speichert und die VM anhält, gibt die Sandbox ihre vCPUs und ihren Arbeitsspeicher frei. Sie reserviert zusätzlichen Festplattenspeicher in Höhe der auf volle GiB aufgerundeten Arbeitsspeichergröße. Wenn nicht genügend Festplattenspeicher verfügbar ist, schlägt das Pausieren mit `resource_exhausted` fehl und die Sandbox läuft weiter.

Ein vollständig gespeicherter Zustand bleibt bei einem Neustart des Agenten, einem Agentenupdate oder einem Neustart des Geräts erhalten. Er ist kein Backup. Die maximale TTL gilt weiterhin. Nach einem Neustart können die Prozesse beim Fortsetzen der Sandbox weiterlaufen. Sie können jedoch keine Verbindung mehr zu den alten Befehlen herstellen, und diese verhindern nicht mehr, dass die Inaktivitäts-TTL abläuft.

Zum Fortsetzen benötigen Sie das ursprüngliche Gerät und genügend freie vCPUs und Arbeitsspeicher. Wenn das Gerät offline oder ausgelastet ist oder gerade ein Update installiert, warten Sie und versuchen Sie es erneut. Wenn die VM den gespeicherten Zustand nicht wiederherstellen kann, endet die Sandbox mit `RESTORE_FAILED`, statt mit leerem Arbeitsspeicher zu starten.

## Sandbox löschen {#delete}

```sh
delino ownsand sandbox delete <sandbox-id>
```

Öffnen Sie in der Konsole die Sandbox, wählen Sie **Löschen** und dann **Sandbox löschen**. Das Gerät löscht die Festplatte. Snapshots der Sandbox bleiben erhalten.

Wenn das Gerät offline ist, speichert OwnSand die Anfrage und löscht die Sandbox, sobald das Gerät wieder verbunden ist. Löschen Sie Sandboxes, die Sie nicht benötigen, da auch eine inaktive Sandbox bis zum Ablauf ihrer Inaktivitäts-TTL Kapazität belegt.

## Nächste Schritte

- [Befehle und Dateien](/de/guide/ownsand/commands-and-files): Arbeiten Sie in der Sandbox.
- [Snapshots und Vorlagen](/de/guide/ownsand/snapshots-and-templates): Starten Sie mit einer vorbereiteten Festplatte.
