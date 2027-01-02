# Mitglieder und Rollen

Ein Abrechnungskonto hat einen Inhaber und kann weitere Mitglieder haben. Seine Mitglieder sind unabhängig von den Mitgliedern der Organisationen, für die es bezahlt.

## Abrechnungskonto erstellen

1. Öffnen Sie in [Delino Accounts](https://accounts.delino.io) den Bereich **Abrechnung** und wählen Sie **Abrechnungskonto erstellen** aus.
2. Geben Sie einen Namen mit 1 bis 100 Zeichen ein. Er muss nicht eindeutig sein.
3. Wählen Sie **Erstellen** aus.

Sie werden zum Inhaber. Ein neues Abrechnungskonto hat kein Guthaben und kann erst für die Nutzung bezahlen, wenn Sie das [Abonnement abschließen](/de/guide/accounts-billing/credit#start). Sie können mehrere Abrechnungskonten erstellen, aber jedes benötigt ein eigenes Abonnement.

Inhaber und Administratoren können den Namen unter **Einstellungen** ändern.

## Rollen {#roles}

| Aktion                                                                                             | Inhaber | Administrator | Leseberechtigt |
| -------------------------------------------------------------------------------------------------- | ------- | ------------- | -------------- |
| Kontostand, Guthaben, Kontoverlauf, Nutzung, Abonnement, Einstellungen und Organisationen einsehen | Ja      | Ja            | Ja             |
| Mitglieder anzeigen                                                                                | Ja      | Ja            | Ja             |
| Rechnungen öffnen                                                                                  | Ja      | Ja            | Nein           |
| Abonnement abschließen, kündigen und fortsetzen                                                    | Ja      | Ja            | Nein           |
| Guthaben aufladen und die automatische Aufladung sowie die Warnung bei niedrigem Kontostand ändern | Ja      | Ja            | Nein           |
| Eine Organisation verknüpfen, deren Inhaber sie sind                                               | Ja      | Ja            | Nein           |
| Namen ändern                                                                                       | Ja      | Ja            | Nein           |
| Personen einladen, Rollen ändern sowie Administratoren und Leseberechtigte entfernen               | Ja      | Ja            | Nein           |
| Abrechnungskonto verlassen                                                                         | Nein    | Ja            | Ja             |
| Inhaberschaft übertragen                                                                           | Ja      | Nein          | Nein           |
| Abrechnungskonto löschen                                                                           | Ja      | Nein          | Nein           |

Inhaber und Administratoren erhalten außerdem die [E-Mails zur Abrechnung](/de/guide/accounts-billing/credit#emails).

## Person einladen {#invite}

1. Öffnen Sie das Abrechnungskonto und dann **Mitglieder**.
2. Wählen Sie **Per E-Mail einladen** aus.
3. Geben Sie die E-Mail-Adresse ein. Es muss sich um die primäre E-Mail-Adresse des Delino-Kontos handeln, das die Person verwenden wird.
4. Wählen Sie die Rolle **Leseberechtigt** oder **Administrator** und anschließend **Einladung senden** aus.

Die Person erhält eine E-Mail mit einem Link. Die Einladung wird unter **Ausstehende Einladungen** angezeigt, bis die Person sie annimmt.

- Der Link kann nur einmal verwendet werden und läuft nach 7 Tagen ab.
- Pro Abrechnungskonto kann für eine E-Mail-Adresse nur eine Einladung ausstehen.
- Sie können innerhalb von 24 Stunden höchstens 30 Einladungen erstellen. Eine E-Mail-Adresse kann innerhalb von 24 Stunden höchstens 5 Einladungen erhalten. Für diese Limits zählen die Einladungen zu allen Abrechnungskonten, auch die Einladungen, die Sie widerrufen haben.

Um eine Einladung zurückzuziehen, wählen Sie daneben **Widerrufen** aus. Um derselben Person einen neuen Link zu senden, widerrufen Sie zuerst die ausstehende Einladung.

## Einladung annehmen {#accept}

1. Öffnen Sie den Link in der Einladungs-E-Mail.
2. Wählen Sie **Zum Annehmen anmelden** aus und melden Sie sich mit der E-Mail-Adresse an, an die die Einladung gesendet wurde.
3. Wählen Sie **Einladung annehmen** aus.

Das Abrechnungskonto wird geöffnet. Wenn Sie sich mit einem Konto mit einer anderen E-Mail-Adresse angemeldet haben, melden Sie sich ab, öffnen Sie den Link erneut und verwenden Sie das richtige Konto.

## Rolle ändern oder Mitglied entfernen

Unter **Mitglieder** können Inhaber und Administratoren für jedes andere Mitglied die Rolle **Administrator** oder **Leseberechtigt** auswählen. Die Änderung wird sofort wirksam. Um eine Person zu entfernen, wählen Sie **Entfernen** und dann **Mitglied entfernen** aus.

Wenn ein Mitglied entfernt wird (einschließlich beim eigenen Verlassen des Kontos) oder die Rolle eines Administrators auf **Leseberechtigt** geändert wird, werden auch alle ausstehenden, noch nicht abgelaufenen Einladungen dieses Mitglieds im Abrechnungskonto widerrufen. Eine spätere erneute Heraufstufung stellt widerrufene Einladungen nicht wieder her.

Änderungen an der Mitgliedschaft haben keine Auswirkungen auf die verknüpften Organisationen. Sie bleiben auch dann verknüpft, wenn die Person, die sie verknüpft hat, das Abrechnungskonto verlässt.

Niemand kann die Rolle des Inhabers ändern oder den Inhaber entfernen.

## Abrechnungskonto verlassen {#leave}

Administratoren und Leseberechtigte können unter **Mitglieder** die Option **Abrechnungskonto verlassen** auswählen. Sie verlieren sofort den Zugriff, aber ein Inhaber oder Administrator kann Sie erneut einladen. Der Inhaber muss vor dem Verlassen die Inhaberschaft übertragen.

## Inhaberschaft übertragen {#transfer}

1. Wenn der neue Inhaber noch kein Mitglied ist, laden Sie ihn ein.
2. Wählen Sie unter **Mitglieder** neben der Person **Inhaberschaft übertragen** aus und bestätigen Sie mit **Inhaberschaft übertragen**.

Die Person wird sofort zum Inhaber und Sie werden zum Administrator. Nur der neue Inhaber kann die Inhaberschaft wieder auf Sie übertragen.

## Abrechnungskonto löschen {#delete}

**Warnung:** Das Löschen kann nicht rückgängig gemacht werden. Das Abonnement endet sofort und Delino erstattet das verbleibende Guthaben nicht.

Nur der Inhaber kann ein Abrechnungskonto löschen. Alle folgenden Bedingungen müssen erfüllt sein:

- Die Schulden des Kontos betragen weniger als 0,01 USD (10 Credits).
- Es ist keine Organisation verknüpft. Geben Sie unter **Organisationen** für jede Organisation den jeweiligen Slug ein und wählen Sie **Verknüpfung der Dienste aufheben**. OwnSand sperrt Organisationen, die kein Abrechnungskonto haben.
- Keine Aufladung wartet noch auf die Zahlungsbestätigung.

Um das Abrechnungskonto zu löschen, öffnen Sie **Einstellungen**, wählen Sie **Abrechnungskonto löschen** aus und bestätigen Sie den Vorgang. Alle Mitglieder verlieren den Zugriff und die ausstehenden Einladungen werden ungültig. Laden Sie die benötigten Rechnungen herunter, bevor Sie das Abrechnungskonto löschen, da die Seiten des Kontos danach nicht mehr verfügbar sind.

## Nächste Schritte

- [Abonnement abschließen](/de/guide/accounts-billing/credit#start).
- [Organisation verknüpfen](/de/guide/accounts-billing#set-up-billing).
