# Delino-Konto

Ein Delino-Konto identifiziert Sie in [Delino Console](https://console.delino.io) und [Delino Accounts](https://accounts.delino.io).

## Konto erstellen

1. Öffnen Sie die [Delino Console](https://console.delino.io) und wählen Sie **Mit Delino anmelden**.
2. Erstellen Sie auf der Anmeldeseite ein Konto. Sie können ein Google-Konto verwenden oder einen Benutzernamen, ein Passwort und eine E-Mail-Adresse eingeben.
3. Wenn Sie eine E-Mail-Adresse eingegeben haben, bestätigen Sie diese mit dem Code, den Sie erhalten.

Sobald das Konto bereit ist, gelangen Sie zurück zur Konsole.

Ihre E-Mail-Adresse ist für die Abrechnung wichtig. Einladungen zu einem Abrechnungskonto funktionieren nur mit der primären E-Mail-Adresse Ihres Kontos. Auch E-Mails zur Abrechnung werden an diese Adresse gesendet.

## Anmelden

Melden Sie sich bei [Delino Console](https://console.delino.io) an. Ihre persönliche Organisation wird automatisch erstellt.

Verwenden Sie eine der folgenden Methoden:

- Ihren Benutzernamen oder Ihre E-Mail-Adresse zusammen mit Ihrem Passwort.
- Ihre E-Mail-Adresse zusammen mit einem Code, den Sie über die Anmeldeseite erhalten.
- Google.
- Ein Passkey, den Sie Ihrem Konto hinzugefügt haben.

Auf der Anmeldeseite werden Sie möglicherweise auch aufgefordert, einen zweiten Faktor einzurichten: eine Authentifizierungs-App, einen Passkey oder Sicherungscodes.

Wenn Sie Ihr Passwort vergessen haben, melden Sie sich mit Ihrer E-Mail-Adresse und einem Code an. Auf der Anmeldeseite können Sie das Passwort nicht zurücksetzen. Nach der Anmeldung können Sie auf der Seite **Sicherheit** von [Delino Accounts](https://accounts.delino.io) ein neues Passwort festlegen.

## Abmelden

Wählen Sie oben auf der Seite **Abmelden**. In der Delino Console öffnen Sie auf einem Telefon oder in einem schmalen Fenster zuerst das Menü **Konto und Sprache**. Wenn die Seite meldet, dass die gemeinsame Abmeldung nicht gestartet wurde, wählen Sie **Abmeldung erneut versuchen**. Bis die Abmeldung erfolgreich ist, kann Ihre Delino-Sitzung im Browser weiterhin aktiv sein.

## Sprache ändern

Delino Console und Delino Accounts haben oben auf der Seite das Menü **Sprache**. In der Delino Console befindet es sich auf einem Telefon oder in einem schmalen Fenster nach der Anmeldung unter **Konto und Sprache**. Verfügbar sind Englisch, Koreanisch, Japanisch, vereinfachtes Chinesisch, Spanisch, Französisch, Deutsch und brasilianisches Portugiesisch.

- Delino Console und Delino Accounts verwenden zunächst die Sprache Ihres Browsers, sofern diese verfügbar ist, andernfalls Englisch.
- Der Browser speichert Ihre Auswahl für Delino Console und Delino Accounts getrennt. Sie wird nicht auf andere Browser oder Geräte übertragen.
- In Delino Accounts können Sie auf der Seite **Präferenzen** auch eine Sprache in Ihrem Konto speichern.
- Der Polar-Checkout öffnet sich in der Sprache, die Sie in Delino Accounts verwenden. Polar unterstützt kein vereinfachtes Chinesisch, daher erscheint der Checkout bei dieser Sprache auf Englisch.
- E-Mails zu Einladungen und zur Abrechnung sind immer auf Englisch. Einige Fehlermeldungen des Servers sind ebenfalls auf Englisch.

Beträge und Datumsangaben werden entsprechend der ausgewählten Sprache formatiert. Geben Sie Credits in Vielfachen von 10 ein, zum Beispiel `25000` oder `25,000`.

## Ihr Konto verwalten {#manage-account}

Wählen Sie auf der Startseite von [Delino Accounts](https://accounts.delino.io) **Konto verwalten**. Die Gruppe **Konto** in der Seitenleiste enthält folgende Seiten:

| Seite                 | Was Sie dort tun können                                                                            |
| --------------------- | -------------------------------------------------------------------------------------------------- |
| **Profil**            | Anzeigename, Benutzername und Foto ändern. Ihre Adresse ändern Sie über **E-Mail-Adresse ändern**. |
| **Sicherheit**        | Passkeys, Passwort, Authentifizierungs-App und Wiederherstellungscodes verwalten.                  |
| **Sitzungen**         | Andere Geräte abmelden und den Zugriff autorisierter Anwendungen widerrufen.                       |
| **Verknüpfte Konten** | Anbieter verknüpfen oder trennen, mit denen Sie sich anmelden können.                              |
| **Präferenzen**       | Sprache, Zeitzone, Farbschema und E-Mail-Benachrichtigungen festlegen.                             |
| **Gefahrenbereich**   | Kontodaten exportieren oder das Konto löschen.                                                     |

Einige dieser Aufgaben öffnen die Anmeldeeinstellungen von Delino, die Sie erneut zur Bestätigung Ihrer Identität auffordern können.

## Daten exportieren oder Konto löschen {#delete-account}

Um Ihre Daten zu exportieren, öffnen Sie **Gefahrenbereich** und wählen Sie **Datenexport anfordern**. Delino sendet Ihr Profil, Ihre Präferenzen und Ihre Mitgliedschaften in Abrechnungskonten im JSON-Format an Ihre primäre E-Mail-Adresse. Sie können bis zu drei Exporte in 24 Stunden anfordern.

Erledigen Sie vor dem Löschen Ihres Kontos Folgendes:

- Übertragen oder löschen Sie jedes Abrechnungskonto, dessen Inhaber Sie sind. Siehe [Mitglieder und Rollen](/de/guide/accounts-billing/members#transfer).
- Übertragen oder löschen Sie jede Team-Organisation, deren Inhaber Sie sind, in der [Delino Console](https://console.delino.io) unter **Einstellungen** → **Mitglieder**.
- Wenn SandRun, SandFlow und Gateway Cloud für Ihre persönliche Organisation verknüpft sind, heben Sie die Verknüpfung auf. Öffnen Sie im Abrechnungskonto **Organisationen**, geben Sie den Slug Ihrer persönlichen Organisation ein und wählen Sie **Verknüpfung der Dienste aufheben**. Wenn Sie dieses Abrechnungskonto nicht verwalten können, bitten Sie dessen Inhaber oder einen Administrator darum.

Wählen Sie dann unter **Gefahrenbereich** die Option **Konto löschen**, geben Sie `DELETE` ein und bestätigen Sie.

**Warnung:** Das Löschen kann nicht rückgängig gemacht werden. Es entfernt Profil, Präferenzen, Passkeys, Sitzungen und Ihre persönliche Organisation und beendet Ihre Mitgliedschaft in Teams und gemeinsamen Abrechnungskonten.

## Abrechnungskonto verlassen oder Team verwalten

- **Ein Abrechnungskonto verlassen:** Siehe [Mitglieder und Rollen](/de/guide/accounts-billing/members#leave).
- **Ein Abrechnungskonto löschen:** Siehe [Mitglieder und Rollen](/de/guide/accounts-billing/members#delete).
- **Teammitglieder verwalten:** Öffnen Sie in der [Delino Console](https://console.delino.io) **Einstellungen** → **Mitglieder**. Nur der Inhaber kann Administratoren ernennen oder die Inhaberschaft übertragen. Ein Administrator kann normale Mitglieder entfernen.

## Daten in Delino Accounts

- Mitglieder eines Abrechnungskontos sehen Ihren Anzeigenamen, Ihre Rolle und Ihr Beitrittsdatum. Wenn Ihr Konto keinen Anzeigenamen hat, sehen sie Ihre Benutzer-ID.
- Zahlungsdaten geben Sie ausschließlich im Polar-Checkout ein. Delino erhält keine Kartennummern.
- Delino bewahrt Nutzungsdaten, den Kontoverlauf, Guthabendaten und Audit-Ereignisse zur Abrechnung 7 Jahre lang auf, auch nachdem Sie ein Abrechnungskonto oder eine Organisation gelöscht haben.

## Nächste Schritte

- [Abrechnung einrichten](/de/guide/accounts-billing#set-up-billing).
- Unter [Mitglieder und Rollen](/de/guide/accounts-billing/members) erfahren Sie, wie Sie eine Einladung annehmen.
