# Organisationen und Zugriff

Eine Organisation umfasst Geräte, Sandboxes, Snapshots, Mitglieder und API-Schlüssel. Mitglieder und API-Schlüssel einer Organisation haben keinen Einblick in andere Organisationen. Sie können Mitglied mehrerer Organisationen sein.

## Rollen {#roles}

Der Inhaber hat Administratorzugriff auf alle Produkte. Alle anderen, auch Administratoren der Organisation, können OwnSand nur verwenden, wenn der Inhaber ihnen in Delino Console unter **Einstellungen** → **Berechtigungen** Zugriff gewährt. Dabei wählt er **Administrator** oder **Mitglied**. Diese Rollen sind in der folgenden Tabelle gemeint.

| Aktion                                                                                 | Inhaber | Administrator | Mitglied | API-Schlüssel |
| -------------------------------------------------------------------------------------- | ------- | ------------- | -------- | ------------- |
| Sandboxes erstellen, verwenden, pausieren und löschen                                  | Ja      | Ja            | Ja       | Ja            |
| Warm-Pools verwalten                                                                   | Ja      | Ja            | Ja       | Ja            |
| Snapshots und Vorlagen erstellen, exportieren und löschen                              | Ja      | Ja            | Ja       | Ja            |
| Geräte und die Versionsrichtlinie für den Agenten einsehen                             | Ja      | Ja            | Ja       | Ja            |
| Abrechnungsstatus einsehen                                                             | Ja      | Ja            | Ja       | Ja            |
| Organisation und ihre Mitglieder einsehen                                              | Ja      | Ja            | Ja       | Nein          |
| Geräte hinzufügen und entfernen, Registrierungstoken erstellen, Gerätelimits festlegen | Ja      | Ja            | Nein     | Nein          |
| Versionsrichtlinie für den Agenten ändern                                              | Ja      | Ja            | Nein     | Nein          |
| API-Schlüssel der Organisation erstellen und widerrufen                                | Ja      | Ja            | Nein     | Nein          |
| Eigene persönliche API-Schlüssel erstellen und widerrufen                              | Ja      | Ja            | Ja       | Nein          |
| Kontostand und Nutzung einsehen                                                        | Ja      | Ja            | Nein     | Nein          |
| Abrechnungskonto verknüpfen                                                            | Ja      | Nein          | Nein     | Nein          |
| Inhaberschaft übertragen, Organisation löschen                                         | Ja      | Nein          | Nein     | Nein          |

Sandboxes, Snapshots und Vorlagen gehören der Organisation, nicht der Person, die sie erstellt hat. Alle mit Zugriff auf OwnSand und alle API-Schlüssel können sie verwenden und löschen. Eine Ausnahme sind die Sandboxes, die [SandRun](/de/guide/sandrun) für seine Runner und Entwicklungssitzungen erstellt: Auf sie kann nur SandRun zugreifen. Wenn Personen die Sandboxes der anderen nicht sehen dürfen, verwenden Sie separate Organisationen.

## Ein Mitglied einladen {#invite}

Unter **Einstellungen** → **Mitglieder** gibt der Inhaber oder ein Administrator des Teams die E-Mail-Adresse der einzuladenden Person ein und teilt den Einladungslink. Der Empfänger muss sich mit dieser bestätigten primären E-Mail-Adresse anmelden und die Einladung innerhalb von 7 Tagen annehmen.

## Rolle eines Mitglieds ändern oder Mitglied entfernen {#members}

Verwalten Sie Teammitglieder in [Delino Console](https://console.delino.io) unter **Einstellungen** → **Mitglieder**. Nur der Inhaber kann Administratoren ernennen oder die Inhaberschaft übertragen. Administratoren können einfache Mitglieder entfernen.

Wenn Sie ein Mitglied entfernen:

- Die Person verliert sofort den Zugriff auf die Organisation. Ihre offenen Verbindungen zu Sandboxes werden kurz darauf beendet.
- Ausstehende Einladungen dieser Person werden widerrufen.
- Die regulären OwnSand-Sandboxes der Person laufen weiter (für SandCrew erstellte Sandboxes werden gelöscht, sobald ihr Inhaber den Zugriff verliert).
- Die persönlichen API-Schlüssel und die ungenutzten Registrierungstoken der Person funktionieren nicht mehr.
- API-Schlüssel der Organisation, die diese Person erstellt hat, funktionieren weiterhin. Widerrufen Sie die Schlüssel, die der Person bekannt sind.

## API-Schlüssel {#api-keys}

Programme, CI-Jobs und die CLI verwenden einen API-Schlüssel. Es gibt zwei Arten:

- Ein **Schlüssel der Organisation** gehört der Organisation. Inhaber und Administratoren verwalten diese Schlüssel. Er funktioniert auch dann weiter, wenn die Person, die ihn erstellt hat, die Organisation verlässt.
- Ein **persönlicher Schlüssel** gehört Ihnen. Alle mit Zugriff auf OwnSand können eigene Schlüssel erstellen und widerrufen. Er funktioniert nur, solange Sie diesen Zugriff haben, und OwnSand widerruft ihn, wenn Sie die Organisation verlassen.

Beide Arten können Sandboxes, Snapshots und Vorlagen verwenden und Geräteinformationen lesen. Mitglieder, Geräte oder andere Schlüssel können sie nicht verwalten.

1. Öffnen Sie in der Konsole **API-Schlüssel**. Inhaber und Administratoren sehen zuerst die Schlüssel der Organisation und können **Persönliche API-Schlüssel** wählen, um ihre eigenen zu verwalten. Mitglieder sehen nur ihre persönlichen Schlüssel.
2. Wählen Sie **API-Schlüssel erstellen**.
3. Geben Sie einen Namen ein, der erkennen lässt, welches Programm den Schlüssel verwendet, und wählen Sie **Schlüssel erstellen**.
4. Kopieren Sie den Schlüssel. Er beginnt mit `osk_`. Die Konsole zeigt ihn nur einmal an.
5. Speichern Sie ihn im Secret-Store des Programms und stellen Sie ihn als `OWNSAND_API_KEY` bereit.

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

Unter **Einstellungen** → **Mitglieder** kann der Inhaber das Team an ein anderes Mitglied übertragen. Der bisherige Inhaber wird Administrator der Organisation und verliert den Produktzugriff, bis der neue Inhaber ihn unter **Einstellungen** → **Berechtigungen** erneut gewährt.

**Warnung:** Bevor Sie ein Team übertragen oder löschen, heben Sie in Delino Accounts die Verknüpfung mit dem Abrechnungskonto auf: Öffnen Sie im Abrechnungskonto den Bereich **Organisationen**, geben Sie den Slug der Organisation ein und wählen Sie **Verknüpfung der Dienste aufheben**. Die Organisation bleibt gesperrt, bis der neue Inhaber ein Abrechnungskonto verknüpft. Wird die Verknüpfung mit einem Abrechnungskonto weniger als 30 Tage nach der letzten Aufhebung erneut aufgehoben, wird die Organisation sofort ausgesetzt. Andernfalls hat eine Organisation mit aktiver Abrechnung 72 Stunden Zeit, bevor sie ausgesetzt wird. Setzt OwnSand die Organisation aus, pausiert es laufende Sandboxes und lehnt Befehle und Dateiübertragungen ab.

### Organisation löschen

Nur der Inhaber kann ein Team unter **Einstellungen** → **Mitglieder** löschen. Dadurch entfällt der Zugriff auf die Organisation in allen Produkten dauerhaft. Eine persönliche Organisation lässt sich nicht separat löschen.

## Audit-Ereignisse {#audit}

OwnSand protokolliert Änderungen an Geräten, Registrierungstoken, API-Schlüsseln und Richtlinien sowie den Start und das Ende von Sandboxes. Diese Aufzeichnungen werden 90 Tage lang aufbewahrt. Sie enthalten keine Befehle, Ausgaben, Dateien oder Labels. In dieser Version können Sie Audit-Ereignisse weder in der Konsole noch über die CLI oder die API einsehen.

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/ownsand/security): So speichert OwnSand Zugangsdaten.
- [Konten und Abrechnung](/de/guide/accounts-billing): Abrechnungskonten und Preise.
