# Wenn das Guthaben aufgebraucht ist

Eine OwnSand-Organisation benötigt ein verknüpftes Abrechnungskonto mit einem aktiven Abonnement und einem Guthaben von mehr als 0 Credits. Wenn eine dieser Voraussetzungen nicht erfüllt ist, schränkt OwnSand die Nutzung der Organisation in zwei Phasen ein und hebt die Einschränkungen wieder auf, sobald das Abrechnungsproblem behoben ist.

## Phasen

| Phase          | Beginn                                                                                  | Auswirkung                                                                                                     |
| -------------- | --------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------- |
| **Gesperrt**   | Sofort                                                                                  | OwnSand lehnt neue Sandboxes, Warm Pools, Snapshots, Vorlagen und Geräte ab. Laufende Sandboxes laufen weiter. |
| **Ausgesetzt** | 3 Tage nach Beginn der Sperre oder sofort bei erneuter Aufhebung innerhalb von 30 Tagen | OwnSand pausiert zusätzlich die laufenden Sandboxes und lehnt Befehle und Dateiübertragungen ab.               |

Diese Tabelle zeigt, welche Aktionen in den einzelnen Phasen möglich sind:

| Aktion                                                                                                     | Gesperrt | Ausgesetzt |
| ---------------------------------------------------------------------------------------------------------- | -------- | ---------- |
| Eine Sandbox erstellen oder fortsetzen                                                                     | Nein     | Nein       |
| Einen Warm Pool erstellen oder seine Zielgröße erhöhen                                                     | Nein     | Nein       |
| Einen Snapshot erstellen oder exportieren, eine Vorlage erstellen                                          | Nein     | Nein       |
| Ein Registrierungstoken erstellen, eine Browser-Geräteregistrierung genehmigen oder ein Gerät registrieren | Nein     | Nein       |
| Einen Befehl ausführen, eine Datei lesen oder schreiben                                                    | Ja       | Nein       |
| Eine Sandbox pausieren                                                                                     | Ja       | Ja         |
| Ressourcen auflisten und abrufen                                                                           | Ja       | Ja         |
| Sandboxes, Snapshots und Vorlagen löschen, Geräte entfernen                                                | Ja       | Ja         |
| Die Verknüpfung mit dem Abrechnungskonto ändern, die Organisation übertragen oder löschen                  | Ja       | Ja         |

- Eine neue Organisation ohne Abrechnungskonto ist ab ihrer Erstellung gesperrt und wird 3 Tage später ausgesetzt.
- Wird die Verknüpfung mit einem Abrechnungskonto weniger als 30 Tage nach der letzten Aufhebung erneut aufgehoben, wird die Organisation sofort ausgesetzt. Andernfalls hat eine Organisation mit aktiver Abrechnung 72 Stunden Zeit, bevor sie ausgesetzt wird.
- Wenn Sie die Verknüpfung mit dem Abrechnungskonto aufheben oder ein anderes Konto verknüpfen, das ebenfalls kein Guthaben hat, beginnt die Frist von 3 Tagen nicht von vorn.
- Eine pausierte Sandbox behält ihren Datenträger. Wenn sie eine maximale Lebensdauer hat, läuft diese weiter, und OwnSand löscht die Sandbox, sobald sie abgelaufen ist.
- OwnSand löscht exportierte Snapshots nicht wegen ausbleibender Zahlungen. Für ihre Speicherung fallen weiterhin Kosten an, die den ausstehenden Betrag erhöhen. Löschen Sie die Snapshots, die Sie nicht benötigen.
- Ein Gerät, das offline ist, pausiert seine Sandboxes, sobald es wieder eine Verbindung herstellt.

SandRun kann in diesen Phasen keine Runner starten. Neue Anfragen bleiben in der Warteschlange und starten, sobald Sie das Abrechnungsproblem behoben haben, sofern ihre maximale Wartezeit nicht vorher abläuft.

## SandRun, SandFlow und Gateway Cloud {#shared-services}

Diese Dienste verwenden mit OwnSand dieselbe [Verknüpfung mit einem Abrechnungskonto](/de/guide/accounts-billing#set-up-billing). Solange dieses Konto blockiert oder gesperrt ist oder kein Konto verknüpft ist, beginnen sie keine neue kostenpflichtige Arbeit:

- SandRun registriert keine neuen GitHub-Actions-Runner. Bereits registrierte Runner können weiterhin Jobs annehmen.
- SandFlow lehnt neue Ausführungen ab und schiebt die Ausführung auf.
- Gateway Cloud lehnt neue Anfragen an gehostete Modelle ab.

Sie können weiterhin Ergebnisse und Verläufe lesen, Arbeiten abbrechen und aufräumen.

## Status prüfen

- **OwnSand-Konsole:** Alle Mitglieder sehen ein Banner mit dem Grund und dem Zeitpunkt der Aussetzung.
- **Delino Accounts:** Unter **Organisationen** wird für jede Organisation der Status **Aktiv**, **Gesperrt** oder **Ausgesetzt** angezeigt, mit dem Grund **Kein aktives Abonnement** oder **Kein Guthaben mehr**.
- **E-Mail:** Der Inhaber und die Administratoren des Abrechnungskontos erhalten jeweils eine E-Mail, wenn eine Organisation gesperrt und wenn sie ausgesetzt wird. Bei einer Organisation ohne Abrechnungskonto wird keine E-Mail versendet. Inhaber und Administratoren, die die [Abrechnungsmitteilungen](/de/guide/accounts-billing/credit#emails) deaktiviert haben, erhalten diese E-Mails nicht.
- **Befehlszeile:** Führen Sie `delino ownsand billing status` aus. Geben Sie die Organisations-ID in `OWNSAND_ORG` oder `--org` an. Der Befehl verwendet den API-Schlüssel in `OWNSAND_API_KEY`, wenn Sie ihn festlegen. Andernfalls verwendet er die Anmeldung von `delino login`.

Für eine gesperrte Organisation gibt der Befehl beispielsweise Folgendes aus:

```text
organization: 0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b
status: blocked
reason: blocked
billing account: linked
```

Außerdem gibt er den Beginn der Sperre und den Zeitpunkt der Aussetzung aus. Wenn kein Abrechnungskonto verknüpft ist, lautet der Grund `account-required`.

## Zugriff wiederherstellen {#recover}

1. Prüfen Sie den Grund im Banner der OwnSand-Konsole.
2. Beheben Sie das Problem:

   | Grund                                         | Lösung                                                                                                                                                                                                                              |
   | --------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
   | Kein Abrechnungskonto verknüpft               | Der Inhaber der Organisation [verknüpft ein Abrechnungskonto](/de/guide/accounts-billing#set-up-billing).                                                                                                                           |
   | Kein Abonnement oder **Gekündigt**            | Ein Inhaber oder Administrator des Abrechnungskontos [schließt das Abonnement ab](/de/guide/accounts-billing/credit#start).                                                                                                         |
   | **Abonnement inaktiv**                        | Eine Zahlung zur Verlängerung ist fehlgeschlagen. [Korrigieren Sie die Zahlungsmethode](/de/guide/accounts-billing/credit#payment-method) und warten Sie, bis Paddle die Zahlung einzieht.                                          |
   | Der Kontostand beträgt 0 Credits oder weniger | [Laden Sie Guthaben auf](/de/guide/accounts-billing/credit#top-up), bis der Kontostand über 0 Credits liegt. Das Guthaben wird zuerst mit dem ausstehenden Betrag verrechnet. Laden Sie daher mehr als den ausstehenden Betrag auf. |

3. Warten Sie einige Minuten. OwnSand prüft den Abrechnungsstatus jede Minute.

OwnSand hebt dann die Einschränkungen auf und setzt die Sandboxes fort, die es wegen ausbleibender Zahlungen pausiert hat. Eine Sandbox, die Sie selbst pausiert haben, wird nicht fortgesetzt. Sandboxes, die in der Zwischenzeit ihre maximale Lebensdauer erreicht haben, werden gelöscht.

## Unterbrechungen vermeiden

- Aktivieren Sie die [automatische Aufladung](/de/guide/accounts-billing/credit#automatic-top-up) mit einem monatlichen Limit, das über Ihrem üblichen Verbrauch liegt.
- Wenn Sie die automatische Aufladung nicht nutzen, legen Sie als Schwellenwert für die Guthabenwarnung die Kosten für einige Nutzungstage fest.
- Fügen Sie eine zweite Person als Administrator des Abrechnungskontos hinzu, damit mehr als eine Person die E-Mails erhält und Zahlungen vornehmen kann.
- Bevor Sie die Inhaberschaft einer Organisation übertragen, bereiten Sie ein Abrechnungskonto für den neuen Inhaber vor. Heben Sie die Verknüpfung mit dem Abrechnungskonto auf, bevor Sie ein Team übertragen oder löschen.

## Nächste Schritte

- Unter [Fehlerbehebung bei der Abrechnung](/de/guide/accounts-billing/troubleshooting) finden Sie eine Liste der Fehlermeldungen.
