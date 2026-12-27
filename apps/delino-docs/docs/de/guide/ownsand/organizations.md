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
| Kontostand und Nutzung einsehen                                         | Ja      | Ja            | Nein     | Nein          |
| Abrechnungskonto verknüpfen und Verknüpfung aufheben                    | Ja      | Nein          | Nein     | Nein          |
| Inhaberschaft übertragen, Organisation löschen                          | Ja      | Nein          | Nein     | Nein          |

Der Inhaber hat Administratorzugriff auf alle Produkte. Unter **Einstellungen** → **Berechtigungen** gewährt er allen anderen Mitgliedern, auch Administratoren der Organisation, Zugriff auf jedes einzelne Produkt.

Sandboxes, Snapshots und Vorlagen gehören der Organisation, nicht der Person, die sie erstellt hat. Jedes Mitglied kann sie verwenden und löschen. Wenn Personen die Sandboxes der anderen nicht sehen dürfen, verwenden Sie separate Organisationen.

## Ein Mitglied einladen {#invite}

Unter **Einstellungen** → **Mitglieder** gibt der Inhaber oder ein Administrator des Teams die E-Mail-Adresse des Mitglieds ein und teilt den Einladungslink. Der Empfänger muss sich mit dieser bestätigten primären E-Mail-Adresse anmelden und die Einladung innerhalb von 7 Tagen annehmen.

## Rolle eines Mitglieds ändern oder Mitglied entfernen {#members}

Verwalten Sie Teammitglieder in [Delino Console](https://console.delino.io) unter **Einstellungen** → **Mitglieder**. Nur der Inhaber kann Administratoren ernennen oder die Inhaberschaft übertragen. Administratoren können einfache Mitglieder entfernen.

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

### Inhaberschaft übertragen

Unter **Einstellungen** → **Mitglieder** kann der Inhaber das Team an ein anderes Mitglied übertragen. Der bisherige Inhaber wird Administrator der Organisation. Prüfen Sie anschließend die Produktzugriffe.

**Warnung:** Beim Übertragen der Inhaberschaft wird die Verknüpfung mit dem Abrechnungskonto aufgehoben. Die Organisation bleibt gesperrt, bis der neue Inhaber ein Abrechnungskonto verknüpft. Wenn nach 3 Tagen noch keine Verknüpfung besteht, pausiert OwnSand die laufenden Sandboxes.

### Organisation löschen

Nur der Inhaber kann ein Team unter **Einstellungen** → **Mitglieder** löschen. Dadurch entfällt der Zugriff auf die Organisation in allen Produkten dauerhaft. Eine persönliche Organisation lässt sich nicht separat löschen.

## Audit-Ereignisse {#audit}

OwnSand protokolliert Änderungen an Mitgliedern, Einladungen, Geräten, Registrierungstoken, API-Schlüsseln und Richtlinien sowie den Start und das Ende von Sandboxes. Diese Aufzeichnungen werden 90 Tage lang aufbewahrt. Sie enthalten keine Befehle, Ausgaben, Dateien oder Labels. In dieser Version gibt es weder eine Seite noch einen Befehl oder eine API zum Abrufen dieser Aufzeichnungen.

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/ownsand/security): So speichert OwnSand Zugangsdaten.
- [Konten und Abrechnung](/de/guide/accounts-billing): Abrechnungskonten und Preise.
