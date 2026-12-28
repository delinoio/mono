# Abonnement und Guthaben

Ein Abrechnungskonto bezahlt die Nutzung aus Prepaid-Guthaben. Das monatliche Abonnement erhöht das Guthaben, und durch Aufladungen können Sie es weiter erhöhen. Beides verwalten Sie in [Delino Accounts](https://accounts.delino.io) als Inhaber oder Administrator des Abrechnungskontos.

| Kauf                   | Betrag                                   | Guthaben                          |
| ---------------------- | ---------------------------------------- | --------------------------------- |
| Abonnement             | 10 $ pro Monat                           | Bis zu 10.000 Credits pro Zahlung |
| Aufladung              | 25 $ bis 10.000 $ in ganzen Cent         | 25.000 – 10.000.000 Credits       |
| Automatische Aufladung | Jeweils 25 $ bis 10.000 $ in ganzen Cent | 25.000 – 10.000.000 Credits       |

Steuern kommen hinzu und erhöhen das Guthaben nicht. 1 USD vor Steuern entspricht 1.000 Credits. Kontostand und Kosten erscheinen exakt in Credits mit bis zu drei Nachkommastellen.

## Abonnement abschließen {#start}

1. Öffnen Sie das Abrechnungskonto und dann die **Übersicht**.
2. Wählen Sie **Abonnement abschließen**.
3. Schließen Sie die Zahlung im Checkout von Polar ab. Polar speichert die Zahlungsmethode für die nächsten Zahlungen und für Aufladungen.

Der Status lautet **Zahlung ausstehend**, bis Polar die Zahlung bestätigt, und danach **Aktiv**. Das Guthaben kann kurz nach der Statusänderung erscheinen. Wenn Sie den Checkout vor der Zahlung geschlossen haben, wählen Sie **Kaufabwicklung fortsetzen**.

Das Guthaben aus einer Abonnementzahlung entspricht dem Betrag, den Sie vor Steuern und nach Abzug von Rabatten bezahlt haben, höchstens jedoch 10.000 Credits. Bei einem Rabatt von 100 % wird kein Guthaben gutgeschrieben.

| Status                 | Bedeutung                                                                  | Verknüpfte Organisationen                         |
| ---------------------- | -------------------------------------------------------------------------- | ------------------------------------------------- |
| **Kein Abonnement**    | Sie haben kein Abonnement abgeschlossen.                                   | Gesperrt                                          |
| **Zahlung ausstehend** | Die erste Zahlung ist noch nicht bestätigt.                                | Gesperrt                                          |
| **Aktiv**              | Das Abonnement ist bezahlt.                                                | Nutzbar, wenn der Kontostand über 0 Credits liegt |
| **Abonnement inaktiv** | Das Abonnement ist pausiert oder eine Verlängerungszahlung ist überfällig. | Gesperrt                                          |
| **Gekündigt**          | Das Abonnement ist beendet. Sie können ein neues abschließen.              | Gesperrt                                          |

## Abonnement kündigen oder fortsetzen {#cancel}

Um zu kündigen, wählen Sie in der **Übersicht** die Option **Abonnement kündigen** und bestätigen Sie die Kündigung. Das Abonnement bleibt bis zum Ende des bezahlten Zeitraums aktiv, und die Seite zeigt das Enddatum an. Vor diesem Datum können Sie **Abonnement fortsetzen** wählen, um das Abonnement beizubehalten.

Nach dem Enddatum werden die verknüpften Organisationen gesperrt, auch wenn das Abrechnungskonto noch Guthaben hat. Das Guthaben bleibt bis zum Ablauf auf dem Abrechnungskonto. Sie können es wieder nutzen, wenn Sie ein neues Abonnement abschließen.

## Guthaben aufladen {#top-up}

Für Aufladungen benötigen Sie ein aktives Abonnement. Bei einer Aufladung wird die Zahlungsmethode des Abonnements belastet.

1. Wählen Sie in der **Übersicht** die Option **Aufladen**.
2. 25.000 – 10.000.000 Credits. Geben Sie ein Vielfaches von 10 Credits ein. Prüfen Sie den Betrag vor Steuern.
3. Wählen Sie **Aufladen**, um zu bezahlen.

Die Seite bestätigt, dass Polar die Aufladung angenommen hat. Der Betrag erscheint unter **Guthaben**, sobald Polar die Zahlung bestätigt.

Wenn die Seite meldet, dass Ihre Bank eine Bestätigung der Zahlung verlangt, wurde noch nichts abgebucht. Wählen Sie **Zahlung bestätigen** und bestätigen Sie die Zahlung auf der Polar-Seite, die sich öffnet. Danach erscheint der Betrag unter **Guthaben**. Der Link ist eine Stunde lang gültig. Wenn er nicht mehr funktioniert, wählen Sie **Aufladung erneut versuchen**, um einen neuen Link zu erhalten.

Wenn der Ausgang der Zahlung unbekannt ist, öffnen Sie erneut **Aufladen** und wählen Sie **Aufladung erneut versuchen**. Beim erneuten Versuch wird dieselbe Aufladung überprüft, ohne dass Sie erneut belastet werden. Diese Option steht 24 Stunden lang zur Verfügung, und nur solange Sie auf der Seite bleiben. Prüfen Sie danach die **Rechnungen**, bevor Sie **Weitere Aufladung vornehmen** wählen, da eine weitere Aufladung eine neue Zahlung auslöst. Manchmal meldet ein erneuter Versuch, dass die Aufladung nicht mehr erneut versucht werden kann. Dieser Versuch hat keine Zahlung ausgelöst. Prüfen Sie aber die **Rechnungen**, bevor Sie eine weitere Aufladung vornehmen.

## Automatische Aufladung einrichten {#automatic-top-up}

Die automatische Aufladung kauft Guthaben, wenn der Kontostand durch die Nutzung zu niedrig wird. Sie ist standardmäßig deaktiviert.

1. Öffnen Sie die **Einstellungen** des Abrechnungskontos.
2. Aktivieren Sie **Automatische Aufladung** und geben Sie folgende Werte ein: Geben Sie ein Vielfaches von 10 Credits ein.

   | Einstellung                 | Grenzwert                    | Wirkung                                                                                          |
   | --------------------------- | ---------------------------- | ------------------------------------------------------------------------------------------------ |
   | **Schwellenwert (Credits)** | Mindestens 10.000 Credits    | Eine Aufladung beginnt, wenn der Kontostand nach einer Nutzungsgebühr unter diesem Betrag liegt. |
   | **Aufladebetrag (Credits)** | 25.000 – 10.000.000 Credits  | Das Guthaben, das bei jeder Aufladung gekauft wird. Steuern kommen hinzu.                        |
   | **Monatslimit (Credits)**   | Mindestens der Aufladebetrag | Der Höchstbetrag für alle automatischen Aufladungen in einem Kalendermonat (UTC) vor Steuern.    |

3. Wählen Sie **Speichern**.

**Beispiel:** Der Schwellenwert beträgt 20.000 Credits, der Aufladebetrag 50.000 Credits und das Limit 150.000 Credits. Wenn eine Nutzungsgebühr den Kontostand von 20.100 Credits auf 19.900 Credits senkt, kauft Delino 50.000 Credits und der Kontostand steigt auf 69.900 Credits. Das ist dreimal im Monat möglich. Eine vierte Aufladung würde das Limit überschreiten und wird daher nicht gestartet. Der Kontostand kann dann auf 0 Credits und darunter fallen.

- Das Abonnement und manuelle Aufladungen werden nicht auf das Limit angerechnet. **Auslastung des Monatslimits** zeigt den Betrag für den laufenden Monat an.
- Es läuft immer nur eine automatische Aufladung gleichzeitig.
- Nach 2 fehlgeschlagenen Aufladungen in Folge deaktiviert Delino die automatische Aufladung und sendet eine E-Mail. Korrigieren Sie die Zahlungsmethode und aktivieren Sie die automatische Aufladung anschließend wieder.

## Ablauf und Verbrauchsreihenfolge des Guthabens {#expiry}

Guthaben verfällt 12 Monate nach der Zahlung. Unter **Guthaben** in der **Übersicht** finden Sie für jeden Kauf das Datum der Gutschrift, das Ablaufdatum und den verbleibenden Betrag.

- Für die Nutzung wird zuerst das Guthaben verbraucht, das am frühesten verfällt.
- Wenn Guthaben verfällt, wird der nicht verbrauchte Teil vom Kontostand abgezogen. Im Kontoverlauf erscheint er als **Abgelaufenes Guthaben**.
- Inhaber und Administratoren erhalten in den 7 Tagen vor dem Verfall des Guthabens eine E-Mail.

**Beispiel:** Sie erhalten am 10. Januar 10.000 Credits und kaufen am 20. Januar weitere 25.000 Credits. Bis März fallen Nutzungsgebühren von 18.000 Credits an. Dafür werden zuerst die 10.000 Credits vom 10. Januar und dann 8.000 Credits vom 20. Januar verbraucht. Die verbleibenden 17.000 Credits verfallen am 20. Januar des nächsten Jahres.

Der Kontostand kann auch negativ werden, da OwnSand die Nutzung erst einige Minuten später meldet. Ein negativer Kontostand ist eine Schuld. Neues Guthaben gleicht zuerst diese Schuld aus. Beispiel: Bei einem Kontostand von −4.000 Credits und einer Aufladung von 25.000 Credits beträgt der neue Kontostand 21.000 Credits.

## Zahlungsmethode {#payment-method}

Delino Accounts hat keine Seite zum Ändern der Zahlungsmethode, denn sie ist bei Polar gespeichert. Die E-Mails von Polar zu Ihrem Abonnement enthalten einen Link zum Kundenportal von Polar, in dem Sie eine Zahlungsmethode hinzufügen und als Standard festlegen können. Polar sendet diese E-Mails an die Person, die das Abonnement abgeschlossen hat.

## Rechnungen und Zahlungsbelege {#invoices}

Inhaber und Administratoren können unter **Rechnungen** die Zahlungen einsehen, beginnend mit der neuesten. Jede Zeile zeigt die Art der Zahlung, den Betrag ohne Steuern, das Datum und die Transaktions-ID. Wählen Sie **Rechnung öffnen**, um die PDF-Datei von Polar abzurufen. Der Link ist nur kurz gültig, öffnen Sie ihn daher jedes Mal über diese Seite.

Wenn der Browser das neue Fenster blockiert, öffnet sich die PDF-Datei im aktuellen Tab.

## Rückerstattungen und Rückbuchungen {#refunds}

Guthaben ist nicht erstattungsfähig. Das gilt auch für Guthaben, das bei der Kündigung des Abonnements oder beim Löschen des Abrechnungskontos übrig bleibt.

Wenn eine Zahlung dennoch erstattet oder zurückgebucht wird, wird das Guthaben aus diesem Kauf vom Kontostand abgezogen und im Kontoverlauf als **Rückerstattung** ausgewiesen. Der Kontostand kann dadurch negativ werden. In diesem Fall werden die verknüpften Organisationen gesperrt. Wenn eine Rückbuchung zugunsten von Delino entschieden wird, wird das Guthaben als **Aufhebung der Rückbuchung** wieder gutgeschrieben. Solange eine Rückbuchung offen ist, können Sie kein Guthaben aufladen.

## E-Mails zur Abrechnung {#emails}

Inhaber und Administratoren erhalten die folgenden E-Mails. Sie sind auf Englisch verfasst.

| Betreff                                                     | Anlass                                                                                           |
| ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------ |
| `A Delino payment failed`                                   | Eine Abonnementverlängerung, eine Aufladung oder eine automatische Aufladung ist fehlgeschlagen. |
| `Delino turned off automatic top-up`                        | Zwei automatische Aufladungen in Folge sind fehlgeschlagen.                                      |
| `Your Delino credit balance fell below its alert threshold` | Der Kontostand ist bei deaktivierter automatischer Aufladung unter die Warnschwelle gefallen.    |
| `Your Delino credit expires soon`                           | Guthaben verfällt in den nächsten 7 Tagen.                                                       |
| `A linked organization was blocked for non-payment`         | Eine Organisation ist gesperrt. Die E-Mail nennt den Zeitpunkt der Aussetzung.                   |
| `A linked organization was suspended for non-payment`       | Eine Organisation war 3 Tage lang gesperrt.                                                      |

Um den Betrag für die Warnung bei niedrigem Kontostand zu ändern, öffnen Sie die **Einstellungen** und geben Sie unter **Warnschwelle (Credits)** den gewünschten Betrag ein. Er muss ein Vielfaches von 10 Credits sein. Der Standardwert beträgt 10.000 Credits, der Mindestwert 0 Credits. Solange die automatische Aufladung deaktiviert ist, erhalten Sie jedes Mal eine E-Mail, wenn der Kontostand unter die Schwelle fällt.

Jeder Inhaber und Administrator kann diese E-Mails für das eigene Konto abstellen: Deaktivieren Sie auf der Seite **Präferenzen** von Delino Accounts **Abrechnungs- und Kontomitteilungen**. Einladungs-E-Mails werden immer versendet.

## Nächste Schritte

- [Preise und Nutzung](/de/guide/accounts-billing/prices) hilft Ihnen, das benötigte Guthaben abzuschätzen.
- [Wenn das Guthaben aufgebraucht ist](/de/guide/accounts-billing/non-payment) beschreibt, was dann nicht mehr funktioniert und wie Sie den Zugriff wiederherstellen.
