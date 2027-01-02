# Organisation

Alle Produkte einer Organisation nutzen dieselbe Mitgliederliste. OwnSand verwaltet Geräte und Sandboxes, SandRun verwaltet Runner-Profile und Integrationen. SandRun nutzt die OwnSand-Geräte derselben Organisation. Deshalb müssen Sie keinen OwnSand-API-Schlüssel an SandRun weitergeben.

## Rollen

Mitgliederverwaltung, Übertragung der Inhaberschaft und Löschung der Organisation sind Aktionen auf Organisationsebene in [Delino Console](https://console.delino.io).

| Aktion                                                                                     | Inhaber | Administrator | Mitglied   |
| ------------------------------------------------------------------------------------------ | ------- | ------------- | ---------- |
| Mitglieder, Profile, Integrationen, Anfragen, Runner, Geräte und Audit-Ereignisse anzeigen | Ja      | Ja            | Ja         |
| Entwicklungssitzungen und persönliche API-Schlüssel erstellen                              | Ja      | Ja            | Ja         |
| Befehle in einer Entwicklungssitzung ausführen und Dateien kopieren                        | Eigene  | Eigene        | Eigene     |
| Eine Entwicklungssitzung pausieren und fortsetzen                                          | Eigene  | Eigene        | Eigene     |
| Eine Entwicklungssitzung löschen                                                           | Alle    | Alle          | Nur eigene |
| Anfragen abbrechen und Runner löschen                                                      | Ja      | Ja            | Nein       |
| Runner-Profile ändern                                                                      | Ja      | Ja            | Nein       |
| GitHub-Installationen verwalten                                                            | Ja      | Ja            | Nein       |
| Das Limit für Entwicklungssitzungen ändern                                                 | Ja      | Ja            | Nein       |
| Die Inhaberschaft übertragen und die Organisation löschen                                  | Ja      | Nein          | Nein       |

Der Inhaber hat Administratorzugriff auf alle Produkte. Unter **Einstellungen** → **Berechtigungen** gewährt er allen anderen Mitgliedern, auch Administratoren der Organisation, Zugriff auf jedes einzelne Produkt.

## Ein Mitglied einladen

Unter **Einstellungen** → **Mitglieder** gibt der Inhaber oder ein Administrator des Teams die E-Mail-Adresse des Mitglieds ein und teilt den Einladungslink. Der Empfänger muss sich mit dieser bestätigten primären E-Mail-Adresse anmelden und die Einladung innerhalb von 7 Tagen annehmen.

## Eine Rolle ändern oder ein Mitglied entfernen

Verwalten Sie Teammitglieder in [Delino Console](https://console.delino.io) unter **Einstellungen** → **Mitglieder**. Nur der Inhaber kann Administratoren ernennen oder die Inhaberschaft übertragen. Administratoren können einfache Mitglieder entfernen.

Wenn eine Person die Organisation verlässt oder entfernt wird, führt SandRun sofort folgende Schritte aus:

- SandRun widerruft die persönlichen API-Schlüssel der Person in dieser Organisation.
- SandRun beendet die Entwicklungssitzungen der Person und löscht ihre Sandboxes.

Andere Aufträge, Runner-Profile und Integrationen bleiben erhalten.

Der Inhaber kann die Organisation weder verlassen noch aus ihr entfernt werden. Übertragen Sie zuerst die Inhaberschaft.

## Persönliche API-Schlüssel

Mit einem persönlichen API-Schlüssel kann ein Programm, beispielsweise die [CLI](/de/guide/sandrun/cli) oder der [MCP-Server](/de/guide/sandrun/mcp), in Ihrem Namen Entwicklungssitzungen nutzen. Der Schlüssel gilt nur für Entwicklungssitzungen in einer einzigen Organisation. Er kann keine anderen Daten lesen oder ändern.

1. Öffnen Sie **API-Schlüssel** und wählen Sie **API-Schlüssel erstellen**.
2. Geben Sie einen Namen mit höchstens 64 Zeichen ein, beispielsweise den Namen des Computers.
3. Wählen Sie unter **Läuft ab nach** die Option 30 Tage, 90 Tage, 365 Tage oder **Nie**. Die Standardeinstellung ist 90 Tage.
4. Wählen Sie **Schlüssel erstellen** und kopieren Sie den Schlüssel. Die Konsole zeigt ihn nur einmal an.

Sie sehen nur Ihre eigenen Schlüssel. Ein Administrator kann die Schlüssel anderer Mitglieder weder einsehen noch widerrufen. Wird ein Mitglied jedoch entfernt, werden alle seine Schlüssel widerrufen. Die Liste zeigt an, wann jeder Schlüssel zuletzt verwendet wurde.

Um einen Schlüssel zu ersetzen, erstellen Sie einen neuen Schlüssel, stellen Sie Ihre Programme darauf um und wählen Sie dann für den alten Schlüssel **Widerrufen**. Programme können einen widerrufenen Schlüssel nicht mehr verwenden.

## Entwicklungssitzungen pro Benutzer begrenzen

Standardmäßig kann ein Mitglied beliebig viele Entwicklungssitzungen erstellen. Um ein Limit festzulegen, öffnen Sie **Einstellungen**, geben Sie unter **Limit pro Nutzer** eine Zahl ein und wählen Sie **Limit speichern**. Für das Limit zählen alle nicht beendeten Sitzungen, auch wartende und pausierte. Ein niedrigeres Limit beendet keine bestehenden Sitzungen. Um das Limit aufzuheben, leeren Sie das Feld und speichern Sie die Änderung.

## Audit-Ereignisse

Unter **Audit-Ereignisse** sehen Sie die Änderungen in der Organisation, die neuesten zuerst. Alle Mitglieder können sie einsehen. SandRun bewahrt sie 90 Tage lang auf. Jedes Ereignis enthält den Zeitpunkt, die Aktion, die handelnde Person, das Ziel und gegebenenfalls den betroffenen Benutzer. Bei Aktionen mit einem API-Schlüssel wird auch der Schlüssel angezeigt. Wenn ein anderer Delino-Dienst wie SandCrew oder SandFlow für die Person gehandelt hat, zeigt das Ereignis auch die Client-ID dieses Dienstes.

SandRun protokolliert folgende Aktionen:

- Änderungen an Einstellungen und GitHub-Installationen
- Änderungen an Runner-Profilen
- von Benutzern abgebrochene Anfragen und gelöschte Runner
- Erstellung und Widerruf persönlicher API-Schlüssel
- Erstellung, Pausieren, Fortsetzen und Löschung von Entwicklungssitzungen

SandRun protokolliert weder Befehle noch Dateiübertragungen in Entwicklungssitzungen. Audit-Ereignisse enthalten niemals Zugangsdaten, Befehle, Ausgaben oder Dateien.

## Die Inhaberschaft übertragen

Unter **Einstellungen** → **Mitglieder** kann der Inhaber das Team an ein anderes Mitglied übertragen. Der bisherige Inhaber wird Administrator der Organisation. Prüfen Sie anschließend die Produktzugriffe.

## Die Organisation löschen

Nur der Inhaber kann ein Team unter **Einstellungen** → **Mitglieder** löschen. Dadurch entfällt der Zugriff auf die Organisation in allen Produkten dauerhaft. Eine persönliche Organisation lässt sich nicht separat löschen.

Deinstallieren Sie die SandRun GitHub App in jeder GitHub-Organisation. SandRun kann sie nicht deinstallieren.

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/sandrun/security)
- [OwnSand-Geräte verwenden](/de/guide/sandrun/ownsand-link)
