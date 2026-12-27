# Organisationen und Zugriff

Eine Organisation umfasst Geräte, Sandboxes, Snapshots, Mitglieder und API-Schlüssel. Mitglieder und API-Schlüssel einer Organisation haben keinen Einblick in andere Organisationen. Sie können Mitglied mehrerer Organisationen sein.

## Rollen {#roles}

| Aktion                                                                  | Inhaber | Administrator | Mitglied | API-Schlüssel |
| ----------------------------------------------------------------------- | ------- | ------------- | -------- | ------------- |
| Sandboxes erstellen, verwenden, pausieren und löschen                   | Ja      | Ja            | Ja       | Ja            |
| Snapshots und Vorlagen erstellen, exportieren und löschen               | Ja      | Ja            | Ja       | Ja            |
| Geräte und die Versionsrichtlinie für den Agenten einsehen              | Ja      | Ja            | Ja       | Ja            |
| Abrechnungsstatus einsehen                                              | Ja      | Ja            | Ja       | Ja            |
| Organisation und ihre Mitglieder einsehen                               | Ja      | Ja            | Ja       | Nein          |
| Registrierungstoken erstellen, Gerätelimits festlegen, Geräte entfernen | Ja      | Ja            | Nein     | Nein          |
| Versionsrichtlinie für den Agenten ändern                               | Ja      | Ja            | Nein     | Nein          |
| API-Schlüssel erstellen und widerrufen                                  | Ja      | Ja            | Nein     | Nein          |
| Mitglieder einladen und entfernen, Rollen ändern                        | Ja      | Ja            | Nein     | Nein          |
| Kontostand und Nutzung einsehen                                         | Ja      | Ja            | Nein     | Nein          |
| Abrechnungskonto verknüpfen und Verknüpfung aufheben                    | Ja      | Nein          | Nein     | Nein          |
| Inhaberschaft übertragen, Organisation löschen                          | Ja      | Nein          | Nein     | Nein          |

Eine Organisation hat genau einen Inhaber. Ein Administrator kann den Inhaber weder entfernen noch dessen Rolle ändern.

Sandboxes, Snapshots und Vorlagen gehören der Organisation, nicht der Person, die sie erstellt hat. Jedes Mitglied kann sie verwenden und löschen. Wenn Personen die Sandboxes der anderen nicht sehen dürfen, verwenden Sie separate Organisationen.

## Ein Mitglied einladen {#invite}

1. Öffnen Sie in der Konsole **Mitglieder**.
2. Wählen Sie unter **Einladungen** die Option **Person einladen**, wählen Sie die Rolle und dann **Link erstellen**.
3. Kopieren Sie den Link und senden Sie ihn an die Person. Die Konsole zeigt ihn nur einmal an.
4. Die Person öffnet den Link, meldet sich an und wählt **Einladung annehmen**.

Ein Link ist 7 Tage lang gültig und kann nur einmal verwendet werden. OwnSand versendet keine E-Mail und prüft nicht, wer den Link verwendet. Senden Sie ihn daher über einen privaten Kanal. Um die Einladung zurückzuziehen, wählen Sie in der Liste der ausstehenden Einladungen **Widerrufen**.

## Rolle eines Mitglieds ändern oder Mitglied entfernen {#members}

Unter **Mitglieder** kann ein Inhaber oder Administrator die Rolle in der Liste ändern oder **Entfernen** wählen. Mit **Organisation verlassen** können Sie eine Organisation verlassen. Der Inhaber muss zuvor die Inhaberschaft übertragen.

Wenn Sie ein Mitglied entfernen:

- Die Person verliert sofort den Zugriff auf die Organisation. Offene Verbindungen zu Sandboxes werden beendet.
- Ausstehende Einladungen dieser Person werden widerrufen.
- Die Sandboxes der Person laufen weiter.
- API-Schlüssel und Registrierungstoken, die diese Person erstellt hat, funktionieren weiterhin. Widerrufen Sie die Schlüssel, die der Person bekannt sind.

## API-Schlüssel {#api-keys}

Programme, CI-Jobs und die CLI verwenden einen API-Schlüssel. Ein Schlüssel gehört der Organisation, nicht einer Person. Er kann Geräte, Sandboxes, Snapshots und Vorlagen verwenden, aber keine Mitglieder, Geräte oder anderen Schlüssel verwalten.

1. Öffnen Sie in der Konsole **API-Schlüssel** und wählen Sie **API-Schlüssel erstellen**.
2. Geben Sie einen Namen ein, der erkennen lässt, welches Programm den Schlüssel verwendet, und wählen Sie **Schlüssel erstellen**.
3. Kopieren Sie den Schlüssel. Er beginnt mit `osk_`. Die Konsole zeigt ihn nur einmal an.
4. Speichern Sie ihn im Secret-Store des Programms und stellen Sie ihn als `OWNSAND_API_KEY` bereit.

Ein Schlüssel läuft nicht ab, und seine Berechtigungen lassen sich nicht einschränken. Verwenden Sie für jedes Programm einen eigenen Schlüssel, damit Sie einen ersetzen können, ohne die anderen zu beeinträchtigen.

So ersetzen Sie einen Schlüssel:

1. Erstellen Sie einen neuen Schlüssel und stellen Sie ihn dem Programm bereit.
2. Vergewissern Sie sich, dass das Programm mit dem neuen Schlüssel funktioniert.
3. Wählen Sie neben dem alten Schlüssel **Widerrufen** und bestätigen Sie den Vorgang. Programme, die den alten Schlüssel verwenden, funktionieren ab sofort nicht mehr.

Sie können einen widerrufenen Schlüssel nicht wiederherstellen.

## Organisationseinstellungen {#settings}

| Registerkarte unter **Einstellungen** | Inhalt                                                                                                              |
| ------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| **Allgemein & Richtlinie**            | Organisations-ID, Ihre Rolle und die [Versionsrichtlinie für den Agenten](/de/guide/ownsand/manage-devices#updates) |
| **Abrechnung & Nutzung**              | Abrechnungskonto, Kontostand und Nutzung im laufenden Monat. Für Inhaber und Administratoren                        |
| **Gefahrenbereich**                   | Inhaberschaft übertragen und Organisation löschen. Für den Inhaber                                                  |

### Inhaberschaft übertragen

Der neue Inhaber muss bereits Mitglied sein. Wählen Sie im **Gefahrenbereich** unter **Neuer Inhaber** das Mitglied und dann **Übertragen**. Sie werden zum Administrator.

**Warnung:** Beim Übertragen der Inhaberschaft wird die Verknüpfung mit dem Abrechnungskonto aufgehoben. Die Organisation bleibt gesperrt, bis der neue Inhaber ein Abrechnungskonto verknüpft. Wenn nach 3 Tagen noch keine Verknüpfung besteht, pausiert OwnSand die laufenden Sandboxes.

### Organisation löschen

Wählen Sie im **Gefahrenbereich** die Option **Organisation löschen**. Dadurch werden alle Sandboxes beendet, alle Geräte, API-Schlüssel und Mitglieder entfernt und die exportierten Snapshots gelöscht. Sie können diesen Vorgang nicht rückgängig machen. Offene Nutzungsgebühren verbleiben auf dem Abrechnungskonto.

## Audit-Ereignisse {#audit}

OwnSand protokolliert Änderungen an Mitgliedern, Einladungen, Geräten, Registrierungstoken, API-Schlüsseln und Richtlinien sowie den Start und das Ende von Sandboxes. Diese Aufzeichnungen werden 90 Tage lang aufbewahrt. Sie enthalten keine Befehle, Ausgaben, Dateien oder Labels. In dieser Version gibt es weder eine Seite noch einen Befehl oder eine API zum Abrufen dieser Aufzeichnungen.

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/ownsand/security): So speichert OwnSand Zugangsdaten.
- [Konten und Abrechnung](/de/guide/accounts-billing): Abrechnungskonten und Preise.
