# Organisation

Eine Organisation in SandRun hat eigene Mitglieder, Schlüssel, Einstellungen und einen eigenen Verlauf. Sie verwalten diese in der [SandRun-Konsole](https://sandrun.delino.io).

## Rollen

| Aktion                                                                                     | Inhaber | Admin  | Mitglied   |
| ------------------------------------------------------------------------------------------ | ------- | ------ | ---------- |
| Mitglieder, Profile, Integrationen, Anfragen, Runner, Geräte und Audit-Ereignisse anzeigen | Ja      | Ja     | Ja         |
| Entwicklungssitzungen und persönliche API-Schlüssel erstellen                              | Ja      | Ja     | Ja         |
| Befehle in einer Entwicklungssitzung ausführen und Dateien kopieren                        | Eigene  | Eigene | Eigene     |
| Eine Entwicklungssitzung pausieren und fortsetzen                                          | Eigene  | Eigene | Eigene     |
| Eine Entwicklungssitzung löschen                                                           | Alle    | Alle   | Nur eigene |
| Anfragen abbrechen und Runner löschen                                                      | Ja      | Ja     | Nein       |
| Runner-Profile ändern                                                                      | Ja      | Ja     | Nein       |
| Die OwnSand-Verknüpfung, GitHub-Installationen und Agenten-Integrationen ändern            | Ja      | Ja     | Nein       |
| Mitglieder einladen und entfernen sowie Rollen ändern                                      | Ja      | Ja     | Nein       |
| Das Limit für Entwicklungssitzungen ändern                                                 | Ja      | Ja     | Nein       |
| Die Inhaberschaft übertragen und die Organisation löschen                                  | Ja      | Nein   | Nein       |

Jede Organisation hat genau einen Inhaber. Die Rolle in OwnSand hat keinen Einfluss auf die Rolle in SandRun.

Niemand kann gespeicherte Zugangsdaten einsehen. Die Konsole zeigt nur an, wann sie festgelegt wurden.

## Ein Mitglied einladen

1. Öffnen Sie **Mitglieder** und wählen Sie **Person einladen**.
2. Wählen Sie unter **Rolle** die Option **Admin** oder **Mitglied**. Wählen Sie **Link erstellen**.
3. Kopieren Sie den Link und senden Sie ihn an die Person. Die Konsole zeigt den Link nur einmal an.

Der Link gilt für eine Person und läuft nach 7 Tagen ab. Die Person öffnet ihn, meldet sich mit einem Delino-Konto an und wählt **Organisation beitreten**. SandRun versendet keine E-Mail.

Um eine Einladung zurückzuziehen, wählen Sie in der Liste der ausstehenden Einladungen **Widerrufen**. SandRun widerruft auch die ausstehenden Einladungen, die eine Person erstellt hat, wenn sie die Organisation verlässt oder nicht mehr Admin oder Inhaber ist.

## Eine Rolle ändern oder ein Mitglied entfernen

Wählen Sie auf der Seite **Mitglieder** in der Zeile des Mitglieds eine Rolle oder **Entfernen**. Um die Organisation selbst zu verlassen, wählen Sie **Organisation verlassen**.

Wenn eine Person die Organisation verlässt oder entfernt wird, führt SandRun sofort folgende Schritte aus:

- SandRun widerruft die persönlichen API-Schlüssel und die ausstehenden Einladungen der Person in dieser Organisation.
- SandRun beendet die Entwicklungssitzungen der Person und löscht ihre Sandboxes.

Runner-Profile, Integrationen und andere Arbeiten sind davon nicht betroffen. Wenn die Person den OwnSand-API-Schlüssel oder Zugangsdaten eines Anbieters kannte, ersetzen Sie diese.

Der Inhaber kann die Organisation weder verlassen noch aus ihr entfernt werden. Übertragen Sie zuerst die Inhaberschaft.

## Persönliche API-Schlüssel

Mit einem persönlichen API-Schlüssel kann ein Programm, beispielsweise die [CLI](/de/guide/sandrun/cli) oder der [MCP-Server](/de/guide/sandrun/mcp), in Ihrem Namen Entwicklungssitzungen nutzen. Der Schlüssel gilt nur für Entwicklungssitzungen in einer einzigen Organisation. Er kann keine anderen Daten lesen oder ändern.

1. Öffnen Sie **API-Schlüssel** und wählen Sie **API-Schlüssel erstellen**.
2. Geben Sie einen Namen mit höchstens 64 Zeichen ein, beispielsweise den Namen des Computers.
3. Wählen Sie unter **Läuft ab nach** die Option 30 Tage, 90 Tage, 365 Tage oder **Nie**. Die Standardeinstellung ist 90 Tage.
4. Wählen Sie **Schlüssel erstellen** und kopieren Sie den Schlüssel. Die Konsole zeigt ihn nur einmal an.

Sie sehen nur Ihre eigenen Schlüssel. Ein Admin kann die Schlüssel anderer Mitglieder weder einsehen noch widerrufen. Wird ein Mitglied jedoch entfernt, werden alle seine Schlüssel widerrufen. Die Liste zeigt an, wann jeder Schlüssel zuletzt verwendet wurde.

Um einen Schlüssel zu ersetzen, erstellen Sie einen neuen Schlüssel, stellen Sie Ihre Programme darauf um und wählen Sie dann für den alten Schlüssel **Widerrufen**. Programme können einen widerrufenen Schlüssel nicht mehr verwenden.

## Entwicklungssitzungen pro Benutzer begrenzen

Standardmäßig kann ein Mitglied beliebig viele Entwicklungssitzungen erstellen. Um ein Limit festzulegen, öffnen Sie **Einstellungen**, geben Sie unter **Limit pro Nutzer** eine Zahl ein und wählen Sie **Limit speichern**. Für das Limit zählen alle nicht beendeten Sitzungen, auch wartende und pausierte. Ein niedrigeres Limit beendet keine bestehenden Sitzungen. Um das Limit aufzuheben, leeren Sie das Feld und speichern Sie die Änderung.

## Audit-Ereignisse

Unter **Audit-Ereignisse** sehen Sie die Änderungen in der Organisation, die neuesten zuerst. Alle Mitglieder können sie einsehen. SandRun bewahrt sie 90 Tage lang auf. Jedes Ereignis enthält den Zeitpunkt, die Aktion, die handelnde Person, das Ziel und gegebenenfalls den betroffenen Benutzer. Bei Aktionen mit einem API-Schlüssel wird auch der Schlüssel angezeigt.

SandRun protokolliert folgende Aktionen:

- Erstellung und Löschung der Organisation, Übertragung der Inhaberschaft und Änderungen der Einstellungen
- Einladungen, neue Mitglieder, Rollenänderungen und Entfernungen von Mitgliedern
- Änderungen an der OwnSand-Verknüpfung, an GitHub-Installationen, Agenten-Integrationen und den zugehörigen Zugangsdaten
- Änderungen an Runner-Profilen
- von Benutzern abgebrochene Anfragen und gelöschte Runner
- Erstellung und Widerruf persönlicher API-Schlüssel
- Erstellung und Löschung von Entwicklungssitzungen

SandRun protokolliert weder Befehle noch Dateiübertragungen in Entwicklungssitzungen. Audit-Ereignisse enthalten niemals Zugangsdaten, Befehle, Ausgaben oder Dateien.

## Die Inhaberschaft übertragen

1. Der neue Inhaber muss Mitglied der Organisation sein.
2. Öffnen Sie **Einstellungen**, wählen Sie unter **Neuer Inhaber** die Person aus und wählen Sie **Übertragen**.

Sie werden Admin. Nur der neue Inhaber kann Ihnen die Inhaberschaft zurückübertragen.

## Die Organisation löschen

**Warnung:** Sie können diese Aktion nicht rückgängig machen. SandRun bricht alle wartenden Anfragen ab, löscht alle Runner und entfernt alle Mitglieder, Schlüssel, Integrationen und Profile.

1. Öffnen Sie **Einstellungen** und wählen Sie **Organisation löschen**.
2. Deinstallieren Sie die SandRun GitHub App in jeder GitHub-Organisation. SandRun kann sie nicht deinstallieren.
3. Widerrufen Sie den OwnSand-API-Schlüssel in der OwnSand-Konsole und die Zugangsdaten der Anbieter bei den jeweiligen Anbietern.

Wenn ein Gerät offline ist oder ein Anbieter nicht antwortet, kann die Löschung fehlschlagen, da SandRun zuerst die Sandboxes löschen und die Sitzungen an den Anbieter zurückgeben muss. Versuchen Sie es später erneut.

Die OwnSand-Organisation, ihre Geräte und ihre Vorlagen sind davon nicht betroffen.

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/sandrun/security)
- [OwnSand-Verknüpfung](/de/guide/sandrun/ownsand-link)
