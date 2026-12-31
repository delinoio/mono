# Sicherung und Upgrade

Es gibt zwei Arten von Sicherungen. Eine Datenbanksicherung sichert die gesamte Installation. Ein Arbeitsbereichsarchiv sichert die Konfiguration und die Nutzungsdaten eines einzelnen Arbeitsbereichs, damit Sie ihn wiederherstellen oder verschieben können.

|                   | Datenbanksicherung            | Arbeitsbereichsarchiv                                                   |
| ----------------- | ----------------------------- | ----------------------------------------------------------------------- |
| Erstellt mit      | PostgreSQL-Werkzeugen         | Der Konsole oder `backup.create`                                        |
| Enthält           | Den vollständigen Zustand     | Konfiguration, Nutzungsdatensätze, Budgets und Rollen                   |
| Enthält nicht     | Den Installationsschlüssel    | Nutzbare Anbieterschlüssel, virtuelle Schlüssel, Sitzungen und Anfragen |
| Verschlüsselt mit | Dem Installationsschlüssel    | Einem von Ihnen gewählten Passwort                                      |
| Verwendung        | Wiederherstellung des Servers | Fehler in einem Arbeitsbereich, Umzug in einen anderen Arbeitsbereich   |

## Installation sichern {#database}

1. Sichern Sie die PostgreSQL-Datenbank täglich, beispielsweise mit `pg_dump`. Der Zustand ist in der Tabelle `delino_gateway_state` gespeichert, deren Inhalt verschlüsselt ist.
2. Bewahren Sie `MASTER_KEY` an einem anderen Ort auf. Ohne den Schlüssel ist die Sicherung unbrauchbar, und mit ihm lässt sich ihr Inhalt lesen.

### Installation wiederherstellen {#disaster}

Eine Datenbanksicherung bildet einen früheren Zustand ab. Sie weiß nicht, welche Schlüssel Sie danach widerrufen haben, welche Anfragen ausgeführt wurden und welche Kosten entstanden sind.

1. Stellen Sie die Datenbank wieder her und lassen Sie das Gateway für Anwendungen weiterhin gesperrt.
2. Starten Sie einen einzelnen Gateway-Prozess mit demselben `MASTER_KEY`. Prüfen Sie `GET /readyz`.
3. Widerrufen Sie erneut alle Schlüssel, Rollen und Dienstkonten, die Sie nach der Sicherung widerrufen haben.
4. Vergleichen Sie die Nutzungsdaten mit den Aufzeichnungen der Anbieter und passen Sie die Budgets um die fehlenden Kosten an.
5. Senden Sie eine Anfrage über einen Mock-Alias. Geben Sie das Gateway anschließend wieder frei.

## Arbeitsbereich archivieren {#archive}

Sie benötigen beide Berechtigungen `view` und `manage_keys`. Das Passwort muss 12 bis 1024 Byte lang sein. Ohne das Passwort lässt sich das Archiv nicht öffnen.

Wenn ein Sicherungsjob ein Dienstkonto ohne die Berechtigung `view` verwendet, erstellen Sie mit `service.create` ein Ersatzkonto mit `view` und `manage_keys`. Aktualisieren Sie `DELINO_GATEWAY_TOKEN` im Job und prüfen Sie, ob er ein Archiv erstellen kann. Stellen Sie vor dem Widerruf des alten Kontos alle anderen Programme um, die dessen Token verwenden, und ersetzen Sie die virtuellen Schlüssel des alten Kontos.

Öffnen Sie in der Konsole **Konfiguration**, wählen Sie **Backup erstellen** und geben Sie ein Passwort ein. Kopieren Sie den Wert von `Archive`.

Mit der CLI:

```bash
read -rs -p 'Backup password: ' backup_password
printf '%s' "$backup_password" | jq -Rs '{Password: .}' |
  delino-gateway rpc backup.create --input - --json > workspace-backup.json
```

Die Datei enthält das Archiv als Base64-Text. Sie enthält nicht das Passwort. Die Anbieterschlüssel im Archiv sind zusätzlich mit dem Installationsschlüssel verschlüsselt und werden bei einer Wiederherstellung niemals verwendet.

Ein Archiv darf bis zu 63 MiB Base64-Text umfassen. Bei einem Arbeitsbereich mit mehr Daten schlägt `backup.create` mit dem Code `resource_exhausted` und der Meldung `archive_too_large` fehl. Erstellen Sie stattdessen ein [Datenbank-Backup](#database).

## Arbeitsbereich wiederherstellen {#restore}

Für eine Wiederherstellung benötigen Sie die Berechtigungen `manage` und `manage_keys`. Die Wiederherstellung erfolgt in zwei Schritten: Vorschau und Bestätigung.

Eine Anfrage für `backup.restore` darf bis zu 64 MiB groß sein. Damit passt jedes Archiv hinein, das `backup.create` zurückgibt. Das Gateway lehnt eine größere Anfrage mit dem Code `resource_exhausted` ab und ändert nichts.

Öffnen Sie in der Konsole die Registerkarte **Import & Backups** und wählen Sie **Wiederherstellungsvorschau**. Geben Sie das Passwort und das Archiv ein, prüfen Sie die Änderungen und wählen Sie **Backup wiederherstellen**.

Mit der CLI:

```bash
preview="$(printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json '{Password: ., Archive: $backup[0].Archive}' |
  delino-gateway rpc backup.restore --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'

confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json --arg confirm "$confirmation" \
    '{Password: ., Archive: $backup[0].Archive, Confirmation: $confirm}' |
  delino-gateway rpc backup.restore --input -
unset backup_password
```

Bei einer Wiederherstellung im selben Arbeitsbereich gilt Folgendes:

- Die Konfiguration aus dem Archiv ersetzt die aktuelle Konfiguration.
- Die Nutzungsdatensätze aus dem Archiv werden den aktuellen Datensätzen hinzugefügt.
- Rollen, virtuelle Schlüssel, Budgetzähler und aktive Reservierungen bleiben unverändert.
- Routen, die einen nach der Sicherung ersetzten oder widerrufenen Anbieterschlüssel verwenden, werden entfernt. Binden Sie sie erneut.
- Die [Pools](/de/guide/gateway/account-pools#pool) anderer Personen bleiben in ihrem aktuellen Zustand. Wurde der Pool einer anderen Person nach der Sicherung entfernt, werden weder der Pool noch die Routen zu ihm wiederhergestellt.
- Die Wiederherstellung schlägt fehl, wenn ein aktueller Anbieterschlüssel zu einem Anbieter gehört, der im Archiv nicht enthalten ist oder dort eine andere Basis-URL hat. Widerrufen Sie diesen Schlüssel zuerst.

Wenn eine andere Person den Arbeitsbereich zwischen den beiden Schritten ändert, lehnt das Gateway die Bestätigung ab, und Sie müssen eine neue Vorschau erstellen. Bei einem falschen Passwort wird der Code `invalid_argument` zurückgegeben.

### Arbeitsbereich verschieben {#move}

Sie können ein Archiv in einem anderen Arbeitsbereich wiederherstellen, auch in einer anderen Installation.

1. Stoppen Sie den Datenverkehr zum alten Arbeitsbereich und [rechnen Sie alle Anfragen mit ungewissen Kosten ab](/de/guide/gateway/usage#settle). Ein Archiv mit offenen Reservierungen oder Anfragen ohne Preis lässt sich nicht verschieben.
2. Erstellen Sie das Archiv.
3. Erstellen Sie einen neuen Arbeitsbereich. Er darf keine Anbieter, Aliasse, Anbieterschlüssel oder Nutzungsdaten enthalten.
4. Stellen Sie das Archiv im neuen Arbeitsbereich wieder her. Fügen Sie in beiden Schritten `SourceWorkspace` mit der ID des alten Arbeitsbereichs hinzu. In der Konsole gibt es dafür das Feld **ID des Quellarbeitsbereichs für ein leeres Ziel**.
5. Fügen Sie die Anbieterschlüssel hinzu, binden Sie die Routen und stellen Sie neue virtuelle Schlüssel aus. Das Archiv enthält diese nicht.

Bei der Wiederherstellung werden auch die abgerechneten Kosten der Budgets übertragen. Rollen werden standardmäßig nicht übertragen. Um Rollen zu kopieren, verwenden Sie ein neues Team, das nur seinen Standardarbeitsbereich hat, und fügen Sie in beiden Schritten `GrantMappings` hinzu:

```json
[
  {
    "SourceUser": "<old-user-id>",
    "SourceScope": "<old-team-or-organization-id>",
    "Role": "member",
    "User": "<new-user-id>"
  }
]
```

Die Person muss bereits ein Konto in der neuen Installation haben und darf noch keinen Zugriff auf das neue Team haben.

## Upgrade {#upgrade}

Die Kompatibilität zwischen Vorschauversionen ist nicht garantiert. Lesen Sie zuerst die [Release-Hinweise](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true).

Ab Version 0.9.0 prüft das Gateway beim Start die gespeicherten Datensätze zu Routing, Konten und Überwachung und startet nicht, wenn ein Datensatz unvollständig oder ungültig ist. Bevor Sie von einer älteren Version aktualisieren, [rechnen Sie alle Anfragen mit ungewissen Kosten ab](/de/guide/gateway/usage#settle).

1. Ermitteln Sie die aktuelle Version mit `delino-gateway version` und notieren Sie sie. Bewahren Sie die alte ausführbare Datei oder das alte Image auf.
2. Erstellen Sie eine Datenbanksicherung.
3. Testen Sie die neue Version mit einer Kopie der Datenbank auf einem separaten Host.
4. Stoppen Sie **alle** Gateway-Prozesse. Betreiben Sie nicht zwei Versionen gleichzeitig mit derselben Datenbank.
5. Installieren Sie die neue Version und starten Sie sie mit denselben Einstellungen.
6. Prüfen Sie `GET /readyz`, melden Sie sich bei der Konsole an und senden Sie eine Anfrage über einen Mock-Alias. Senden Sie anschließend eine Anfrage an einen echten Anbieter.

Wenn die neue Version nicht funktioniert, stoppen Sie sie und starten Sie die alte Version. Falls die neue Version den gespeicherten Zustand so geändert hat, dass die alte Version nicht mehr starten kann, stellen Sie die Datenbanksicherung wieder her und befolgen Sie die Anweisungen unter [Installation wiederherstellen](#disaster).

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/gateway/security) zeigt, welche Daten der Zustand enthält.
