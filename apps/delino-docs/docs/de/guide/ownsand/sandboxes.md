# Sandboxes

Eine Sandbox ist eine virtuelle Maschine auf einem Ihrer Geräte. Alle mit [Zugriff auf OwnSand](/de/guide/ownsand/organizations#roles) und alle API-Schlüssel der Organisation können Sandboxes erstellen und die Sandboxes der Organisation verwenden und löschen. Die Sandboxes, die [SandRun](/de/guide/sandrun) erstellt, sehen sie nicht, aber diese belegen Kapazität auf denselben Geräten.

## Sandbox erstellen {#create}

Sie benötigen ein Gerät, das online ist, für das Limits festgelegt sind und auf dem das gewünschte Basis-Image, der gewünschte Snapshot oder die gewünschte Vorlage verfügbar ist.

### In der Konsole

1. Öffnen Sie **Sandboxes** und wählen Sie **Sandbox erstellen**.
2. Wählen Sie die **Quelle**: ein Basis-Image, eine Vorlage oder einen Snapshot.
3. Passen Sie die Ressourcen, die Zeitlimits, das Netzwerk und das Gerät nach Bedarf an. Das Formular ist mit 2 vCPUs, 4096 MiB Arbeitsspeicher, 20 GiB Festplattenspeicher, einer Leerlauf-TTL von 60 Minuten, einer maximalen TTL von 24 Stunden und ausgehendem Netzwerkzugriff vorbelegt.
4. Wählen Sie **Erstellen**. Die neue Sandbox zeigt zunächst den Status **Wird erstellt** und dann **Wird ausgeführt** an.

### Mit der CLI

```sh
delino ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

Der Befehl wartet, bis die Sandbox ausgeführt wird. Wenn der Start der Sandbox fehlschlägt, endet der Befehl mit dem Status 1. Wenn Sie nicht warten möchten, verwenden Sie `--wait=false`.

Verwenden Sie in einem Skript die JSON-Ausgabe:

```bash
sandbox_id="$(delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --output json | jq -r .sandbox_id)"
```

## Optionen zum Erstellen {#options}

| Option              | CLI-Flags                                 | Erforderlich | Regeln                                                                                                               |
| ------------------- | ----------------------------------------- | ------------ | -------------------------------------------------------------------------------------------------------------------- |
| Quelle              | `--image`, `--template` oder `--snapshot` | ja           | Genau eine. Für `--image` sind `linux`, `macos` oder `windows` zulässig                                              |
| vCPUs               | `--vcpu`                                  | ja           | Mindestens 1 und höchstens das vCPU-Limit des Geräts                                                                 |
| Arbeitsspeicher     | `--memory`                                | ja           | In MiB                                                                                                               |
| Festplattenspeicher | `--disk`                                  | ja           | In GiB. Mindestens die Größe des Basis-Images oder der Festplatte des Snapshots                                      |
| Leerlauf-TTL        | `--idle-ttl`                              | ja           | Nicht länger als die maximale TTL. Ohne maximale TTL höchstens 7 Tage                                                |
| Maximale TTL        | `--max-ttl`                               | nein         | Höchstens 7 Tage (`7d` oder `168h`). Ohne diese Option hat die Sandbox [keine maximale Lebensdauer](#no-maximum-ttl) |
| Netzwerk            | `--network`                               | nein         | `outbound` (Standard) oder `none`. Windows-Sandboxes erfordern `none`                                                |
| Gerät               | `--device`                                | nein         | ID des zu verwendenden Geräts                                                                                        |
| Gerätefilter        | `--os`, `--arch`                          | nein         | `linux`, `macos` oder `windows` sowie `amd64` oder `arm64`                                                           |
| Labels              | `--label <key>=<value>`                   | nein         | Höchstens 32. Ein Schlüssel ist 1 bis 63 Byte lang, ein Wert höchstens 255 Byte                                      |

Die CLI akzeptiert Zeitangaben wie `90s`, `30m`, `8h` und `7d`.

**Warnung:** Speichern Sie keine Secrets in Labels. Alle Mitglieder und API-Schlüssel können sie lesen.

Nach dem Erstellen einer Sandbox können Sie ihre Ressourcen, Zeitlimits, Netzwerkeinstellungen und Labels nicht mehr ändern. In der CLI können Sie nicht nach Labels filtern. In der Konsole durchsucht die Suche auf der Seite **Sandboxes** auch die Labels.

## So wählt OwnSand ein Gerät aus {#placement}

Ohne `--device` berücksichtigt OwnSand jedes Gerät, das:

- online ist und den Filtern entspricht,
- das Betriebssystem der Sandbox ausführen kann und über die Quelle verfügt,
- ausgehenden Netzwerkzugriff unterstützt, falls die Sandbox ihn benötigt,
- innerhalb seiner Limits genügend vCPUs, Arbeitsspeicher und Festplattenspeicher frei hat und auf dessen Computer genügend Festplattenplatz und Arbeitsspeicher verfügbar sind.

Von diesen Geräten wählt OwnSand das am wenigsten ausgelastete aus. Für jedes Gerät nimmt es den höchsten dieser Werte: den genutzten Anteil jedes Limits sowie die CPU- und Arbeitsspeicherauslastung des Computers. Es wählt das Gerät, bei dem dieser Wert am niedrigsten ist. Bei einem Snapshot mit Speicherzustand hat das Gerät Vorrang, das den Arbeitsspeicher wiederherstellen kann. Mit `--device` prüft OwnSand dieselben Regeln nur für dieses Gerät.

Wenn derzeit kein Gerät passt, später aber eines passen könnte, lautet der Fehlercode `unavailable`. Wenn nie ein Gerät passen kann, lautet der Code `failed_precondition`. Die Meldung nennt den Grund, und unter [Fehlerbehebung](/de/guide/ownsand/troubleshooting#placement-errors) finden Sie alle Gründe. OwnSand stellt Anfragen nicht in eine Warteschlange. Versuchen Sie es daher später erneut.

## Zustände {#states}

| Konsole              | CLI                         | Bedeutung                                                                                                                |
| -------------------- | --------------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| **Wird erstellt**    | `SANDBOX_STATE_CREATING`    | Das Gerät bereitet gerade die Festplatte vor und startet die virtuelle Maschine                                          |
| **Wird ausgeführt**  | `SANDBOX_STATE_RUNNING`     | Die Sandbox nimmt Befehle und Dateioperationen an                                                                        |
| **Pausiert**         | `SANDBOX_STATE_PAUSED`      | Die virtuelle Maschine ist angehalten, und ihr Arbeitsspeicher bleibt erhalten                                           |
| **Wird gelöscht**    | `SANDBOX_STATE_DELETING`    | Das Gerät löscht die Sandbox                                                                                             |
| **Gelöscht**         | `SANDBOX_STATE_DELETED`     | Die Sandbox wurde beendet. Ihre Festplatte wurde gelöscht                                                                |
| **Fehlgeschlagen**   | `SANDBOX_STATE_FAILED`      | Die Sandbox konnte nicht gestartet werden oder ging auf dem Gerät verloren. Ihre Festplatte wurde gelöscht               |
| **Nicht erreichbar** | `SANDBOX_STATE_UNREACHABLE` | Das Gerät ist offline. OwnSand zeigt auch den letzten bekannten Zustand an. Die Sandbox kann weiterhin ausgeführt werden |

Die Konsole und `delino ownsand sandbox list` blenden gelöschte und fehlgeschlagene Sandboxes aus. Um sie zu sehen, wählen Sie **Beendete Sandboxes anzeigen** oder verwenden Sie `--include-ended`. OwnSand bewahrt den Datensatz einer beendeten Sandbox 30 Tage lang auf.

Für eine gelöschte oder fehlgeschlagene Sandbox liegt einer der folgenden Gründe vor:

| Konsole                       | CLI                    | Ursache                                                                                      |
| ----------------------------- | ---------------------- | -------------------------------------------------------------------------------------------- |
| **Durch Aufrufer gelöscht**   | `deleted-by-caller`    | Eine Person oder ein Programm hat sie gelöscht                                               |
| **Leerlauf-TTL abgelaufen**   | `idle-ttl-expired`     | Während der gesamten Leerlauf-TTL gab es keine Aktivität                                     |
| **Maximale TTL abgelaufen**   | `max-ttl-expired`      | Sie hat ihr Höchstalter erreicht                                                             |
| **Gerät entfernt**            | `device-removed`       | Das Gerät wurde aus der Organisation entfernt                                                |
| **Organisation gelöscht**     | `organization-deleted` | Die Organisation wurde gelöscht                                                              |
| **Erstellung fehlgeschlagen** | `create-failed`        | Das Gerät konnte sie nicht starten                                                           |
| **Auf dem Gerät verloren**    | `lost-on-device`       | Der Agent oder der Computer wurde neu gestartet oder die virtuelle Maschine wurde angehalten |

`sandbox list` zeigt die Kurzbezeichnungen aus der Tabelle an. `sandbox get` und die JSON-Ausgabe zeigen die vollständigen Bezeichnungen an, z. B. `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`.

## Zeitlimits {#time-limits}

Die **maximale TTL** beginnt mit dem Erstellen der Sandbox und läuft auch weiter, während die Sandbox pausiert ist.

Die **Leerlauf-TTL** beginnt in jedem dieser Fälle von vorn:

- Ein Befehl startet oder endet.
- Eine Datei wird gelesen oder geschrieben.
- Die Sandbox wird fortgesetzt.

Während ein Befehl ausgeführt wird, gilt die Sandbox nicht als inaktiv, auch wenn der Befehl nichts ausgibt. Ein Prozess, den Sie im Hintergrund weiterlaufen lassen, zählt nach dem Ende seines Befehls nicht mehr als Aktivität. Während die Sandbox pausiert ist, läuft die Leerlauf-TTL nicht weiter.

### Sandboxes ohne maximale TTL {#no-maximum-ttl}

Um eine Sandbox ohne maximale Lebensdauer zu erstellen, lassen Sie `--max-ttl` in der CLI weg oder wählen Sie in der Konsole **Keine maximale TTL**. Die Sandbox endet, wenn Sie sie löschen, ihre Leerlauf-TTL abläuft, ihr Gerät oder ihre Organisation entfernt wird oder sie ausfällt. Die Konsole zeigt für ihre maximale TTL **Unbegrenzt** an.

- Die Leerlauf-TTL ist erforderlich und beträgt höchstens 7 Tage.
- Die CLI akzeptiert für `--max-ttl` weder einen leeren Wert noch null, damit eine fehlende Shell-Variable das Limit nicht aufhebt.
- Der Geräteagent muss diese Sandboxes unterstützen. OwnSand wählt kein Gerät mit einem älteren Agenten aus. Wenn kein Gerät sie unterstützt, schlägt der Befehl mit der Meldung `the device agent does not support sandboxes without max_ttl; update the agent` fehl.
- Eine solche Sandbox kann eine [Aktualisierung des Agenten](/de/guide/ownsand/manage-devices#updates) verzögern, weil der Agent ein Update nur installiert, wenn keine Sandbox vorhanden ist.

Das Gerät setzt alle Zeitlimits auch dann durch, wenn es keine Verbindung zu OwnSand hat. Sie können die Zeitlimits nicht verlängern. Um Ihre Arbeit länger aufzubewahren, kopieren Sie die Dateien aus der Sandbox oder erstellen Sie einen [Snapshot](/de/guide/ownsand/snapshots-and-templates), bevor die Sandbox endet.

## Pausieren und fortsetzen {#pause}

Beim Pausieren werden die Prozessoren der virtuellen Maschine angehalten. Der Inhalt des Arbeitsspeichers und alle Prozesse bleiben erhalten. Nach dem Fortsetzen laufen die Prozesse weiter.

```sh
delino ownsand sandbox pause <sandbox-id>
delino ownsand sandbox resume <sandbox-id>
```

Öffnen Sie in der Konsole die Sandbox und wählen Sie **Pausieren** oder **Fortsetzen**.

- Die vCPUs, der Arbeitsspeicher und der Festplattenspeicher einer pausierten Sandbox zählen weiterhin zu den Limits des Geräts. Durch das Pausieren wird keine Kapazität frei.
- Befehle und Dateioperationen schlagen fehl, solange die Sandbox pausiert ist.
- Eine pausierte Sandbox übersteht keinen Neustart des Agenten oder des Geräts.
- Beim Pausieren oder Fortsetzen wird bis zu 60 Sekunden auf das Gerät gewartet. Prüfen Sie nach einem `unavailable`-Fehler den Zustand der Sandbox, bevor Sie es erneut versuchen, da das Gerät den Vorgang noch abschließen kann.

## Sandbox löschen {#delete}

```sh
delino ownsand sandbox delete <sandbox-id>
```

Öffnen Sie in der Konsole die Sandbox, wählen Sie **Löschen** und dann **Sandbox löschen**. Die Festplatte wird auf dem Gerät gelöscht. Snapshots der Sandbox bleiben erhalten.

Wenn das Gerät offline ist, speichert OwnSand die Anfrage und löscht die Sandbox, sobald das Gerät wieder eine Verbindung herstellt. Löschen Sie nicht mehr benötigte Sandboxes, da eine inaktive Sandbox bis zum Ablauf ihrer Leerlauf-TTL Kapazität belegt.

## Nächste Schritte

- [Befehle und Dateien](/de/guide/ownsand/commands-and-files): Arbeiten Sie in der Sandbox.
- [Snapshots und Vorlagen](/de/guide/ownsand/snapshots-and-templates): Starten Sie mit einer vorbereiteten Festplatte.
