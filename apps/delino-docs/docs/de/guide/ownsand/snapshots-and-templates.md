# Snapshots und Vorlagen

Ein Snapshot speichert die Festplatte einer Sandbox. Eine Vorlage gibt einem Snapshot einen Namen. Sie können aus einem Snapshot oder einer Vorlage viele Sandboxes erstellen. Jede davon erhält eine eigene Kopie der Festplatte.

Damit installieren Sie Tools einmal und haben sie in jeder späteren Sandbox parat.

## Eine Vorlage vorbereiten {#prepare}

Für dieses Beispiel benötigen Sie ein [Linux-Image mit einem Paketmanager](/de/guide/ownsand/larger-linux-image).

1. Erstellen Sie eine Sandbox und installieren Sie Ihre Tools:

   ```sh
   delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 4h
   delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y nodejs npm'
   ```

2. Entfernen Sie Zugangsdaten und Daten, die spätere Benutzer nicht erhalten dürfen. Ein Snapshot enthält alle Dateien auf der Festplatte.
3. Erstellen Sie den Snapshot:

   ```sh
   delino ownsand snapshot create <sandbox-id>
   ```

   Die Ausgabe enthält eine `snapshot_id` und den Status `SNAPSHOT_STATE_CREATING`.

4. Warten Sie, bis der Snapshot bereit ist. Führen Sie diesen Befehl so oft aus, bis der Status `SNAPSHOT_STATE_READY` lautet:

   ```sh
   delino ownsand snapshot get <snapshot-id>
   ```

5. Erstellen Sie die Vorlage:

   ```sh
   delino ownsand template create --snapshot <snapshot-id> --name node-tools
   ```

6. Erstellen Sie daraus Sandboxes. Die Festplatte muss mindestens so groß sein wie die Festplatte des Snapshots.

   ```sh
   delino ownsand sandbox create --template <template-id> --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 8h
   ```

Anschließend können Sie die erste Sandbox löschen. Der Snapshot bleibt erhalten.

Öffnen Sie in der Konsole die Sandbox und wählen Sie **Snapshot erstellen**. Öffnen Sie dann **Snapshots**. Für jeden bereiten Snapshot stehen die Aktionen **Exportieren**, **Vorlage erstellen** und **Löschen** zur Verfügung. Die Vorlage erscheint in der Liste **Vorlagen** und steht im Formular **Sandbox erstellen** als Quelle zur Verfügung.

## Was ein Snapshot enthält {#contents}

- Ein Snapshot enthält die gesamte Festplatte. Eine neue Sandbox daraus startet von der Festplatte wie ein Computer, den Sie einschalten. Es laufen darin also noch keine Programme.
- `/tmp`, `/run` und `/dev/shm` einer Linux-Sandbox liegen im Arbeitsspeicher. Daher sind die darin enthaltenen Dateien bei einem Neustart nicht mehr vorhanden.
- Eine laufende Sandbox wird kurz pausiert, während das Gerät die Festplatte kopiert, und läuft danach weiter. Auf Linux-Geräten im Modus `OUTBOUND` führen reine Festplatten-Snapshots eine Best-Effort-Synchronisierung durch und frieren das Gast-Root-Dateisystem über `ownsand-guest` ein. Dies erfordert ein Linux-Image mit einem kompatiblen Gasthilfsprogramm; andernfalls schlägt die Erfassung mit `FAILED_PRECONDITION` fehl. Dateien, die ein Programm noch nicht auf die Festplatte geschrieben hat, können weiterhin fehlen. Für Konsistenz auf Anwendungsebene bei Datenbanken sollten Sie das Programm zuerst beenden.
- Sie können einen Snapshot einer laufenden oder pausierten Sandbox erstellen.

### Arbeitsspeicherzustand

Bei einer Sandbox mit dem Netzwerkmodus `none` auf einem Linux-Gerät oder einem Mac kann der Snapshot auch den Arbeitsspeicher enthalten. In einer neuen Sandbox laufen die zuvor aktiven Programme dann weiter. Dafür müssen alle folgenden Bedingungen erfüllt sein:

- Die neue Sandbox läuft auf dem Gerät, das den Snapshot erstellt hat.
- Sie hat dieselbe Anzahl an vCPUs, dieselbe Arbeitsspeicher- und Festplattengröße wie der Snapshot und den Netzwerkmodus `none`.
- Der Hypervisor des Geräts kann den gespeicherten Arbeitsspeicher lesen.

Wenn eine dieser Bedingungen nicht erfüllt ist, startet OwnSand die Sandbox wie gewohnt von der Festplatte. Das Feld `restore_path` der Sandbox zeigt, welcher Startvorgang stattgefunden hat: `SANDBOX_RESTORE_PATH_MEMORY_STATE` oder `SANDBOX_RESTORE_PATH_DISK_COLD_BOOT`.

**Warnung:** Der Arbeitsspeicher kann Passwörter und Schlüssel der zuvor laufenden Programme enthalten. Behandeln Sie einen solchen Snapshot wie ein Secret.

## Lokale und exportierte Snapshots {#export}

Ein neuer Snapshot bleibt auf dem Gerät, das ihn erstellt hat. Nur dieses Gerät kann daraus Sandboxes erstellen. Wenn Sie den Snapshot auf anderen Geräten benötigen, exportieren Sie ihn. OwnSand speichert dann eine Kopie im Cloud-Speicher von Delino.

1. Öffnen Sie in der Konsole **Snapshots** und wählen Sie **Exportieren**. In der CLI:

   ```sh
   delino ownsand snapshot export <snapshot-id>
   ```

2. Warten Sie, bis die Konsole **Exportiert** anzeigt. In der CLI hat `export_state` dann den Wert `SNAPSHOT_EXPORT_STATE_EXPORTED`.
3. Erstellen Sie eine Sandbox aus dem Snapshot oder seiner Vorlage. Wenn das ausgewählte Gerät keine Kopie hat, lädt es den Snapshot zuerst herunter. Während des Downloads bleibt die Sandbox im Status „Wird erstellt“. Der Download muss innerhalb von 2 Stunden abgeschlossen sein und, wenn die Sandbox eine maximale TTL hat, auch vor deren Ablauf.

| Exportstatus                      | Bedeutung                                                                                                                                          |
| --------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Nur auf dem zugehörigen Gerät** | Der Snapshot ist lokal gespeichert                                                                                                                 |
| **Wird exportiert**               | Das Gerät lädt den Snapshot hoch                                                                                                                   |
| **Exportiert**                    | Die Kopie ist vollständig                                                                                                                          |
| **Export fehlgeschlagen**         | Der Upload wurde abgebrochen, etwa weil das Gerät offline war oder der Export 7 Tage lang unvollständig blieb. Exportieren Sie den Snapshot erneut |

Beachten Sie vor dem Export folgende Punkte:

- Ein exportierter Snapshot lässt sich nur auf Geräten mit demselben Betriebssystem und derselben Architektur wie das ursprüngliche Gerät ausführen. Ein macOS-Snapshot benötigt außerdem einen Mac, der sein Hardwaremodell unterstützt.
- Die Größe des Exports entspricht der gesamten Festplattengröße, nicht nur dem belegten Speicherplatz. Ein Snapshot einer Sandbox mit einer 20-GiB-Festplatte belegt mindestens 20 GiB. Sie bezahlen für den [Speicherplatz](/de/guide/accounts-billing/prices), bis Sie den Snapshot löschen, und bei jedem Export mindestens für 24 Stunden. Verwenden Sie für Vorlagen, die Sie exportieren, eine kleine Festplatte.
- Das Gerät benötigt während eines Exports oder Downloads freien Speicherplatz auf der Festplatte für eine temporäre Kopie.
- Unvollständige Snapshot-Exporte schlagen nach 7 Tagen automatisch fehl, und OwnSand bereinigt die hochgeladenen Teile.
- Ein exportierter Snapshot bleibt erhalten, wenn sein Gerät entfernt wird. Ein lokaler Snapshot geht mit seinem Gerät verloren.

Die exportierte Kopie allein lässt sich nicht löschen. Löschen Sie stattdessen den Snapshot.

## Snapshots und Vorlagen löschen {#delete}

```sh
delino ownsand template delete <template-id>
delino ownsand snapshot delete <snapshot-id>
```

- Sie können einen Snapshot nicht löschen, solange eine Vorlage ihn verwendet. Löschen Sie zuerst die Vorlage.
- Sie können einen Snapshot oder eine Vorlage nicht löschen, solange ein aktiver Warm-Pool sie verwendet (`an active warm pool references this source`). Löschen Sie zuerst den Warm-Pool.
- Beim Löschen einer Vorlage bleibt ihr Snapshot erhalten.
- Sandboxes, die Sie aus dem Snapshot erstellt haben, laufen weiter.
- Wenn ein Gerät mit einer Kopie offline ist, löscht es die Kopie, sobald es wieder eine Verbindung herstellt.

OwnSand löscht alte Snapshots nicht automatisch. Sie belegen Speicherplatz auf der Festplatte des Geräts, werden aber nicht auf dessen Festplattenlimit angerechnet.

## Eine Vorlage aktualisieren

Sie können weder eine Vorlage noch ihren Namen ändern. Erstellen Sie stattdessen daraus eine Sandbox, ändern Sie diese und erstellen Sie einen neuen Snapshot und eine neue Vorlage. Ein Vorlagenname muss innerhalb der Organisation eindeutig sein und darf höchstens 100 Byte lang sein. Verwenden Sie daher einen neuen Namen, etwa `node-tools-2`. Geben Sie die neue ID an Programme weiter, die die Vorlagen-ID verwenden.

## Nächste Schritte

- [Sandboxes](/de/guide/ownsand/sandboxes): alle Optionen zum Erstellen einer Sandbox.
- [SandRun](/de/guide/sandrun): eine Vorlage für Runner verwenden.
