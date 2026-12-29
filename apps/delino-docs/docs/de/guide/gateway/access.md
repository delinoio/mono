# Benutzer und Zugriff

Personen und Programme verwalten das Gateway mit Konten der Installation. Diese Konten gibt es nur in Ihrer Installation. Es sind keine Delino Accounts.

## Geltungsbereiche

- Der **Inhaber der Installation** ist das Konto, das `bootstrap` erstellt hat. Nur dieses Konto kann Organisationen und Wiederherstellungstokens erstellen, das Audit-Protokoll der gesamten Installation einsehen und den Hybrid-Status abrufen. Diese Rolle ist nicht übertragbar.
- Eine **Organisation** enthält Teams und ein **Team** enthält Arbeitsbereiche.
- Sie weisen eine Rolle auf Organisations- oder Teamebene zu. Eine Rolle auf Organisationsebene gilt für alle Teams der Organisation. Hat eine Person zusätzlich eine Rolle auf Teamebene, gilt dort die Rolle auf Teamebene.

Ein Arbeitsbereich hat keine eigenen Rollen. Um den Zugriff zu trennen, verwenden Sie ein anderes Team.

## Rollen {#roles}

| Berechtigung   | `viewer` | `member` | `admin` | `owner` | Erlaubte Aktionen                                                                                                        |
| -------------- | -------- | -------- | ------- | ------- | ------------------------------------------------------------------------------------------------------------------------ |
| `view`         | Ja       | Ja       | Ja      | Ja      | Konfiguration, Anfragen, Nutzung und Systemzustand einsehen.                                                             |
| `use`          | Nein     | Ja       | Ja      | Ja      | Einen funktionierenden virtuellen Schlüssel besitzen, Simulationen durchführen, den Playground nutzen und Läufe starten. |
| `manage`       | Nein     | Nein     | Ja      | Ja      | Aliasse, Richtlinien, virtuelle Schlüssel, Modelle und Warnmeldungen ändern. Das Audit-Protokoll einsehen.               |
| `manage_keys`  | Nein     | Nein     | Ja      | Ja      | Anbieter und Anbieterschlüssel ändern, eigene Konten verbinden und eigene Pools ändern.                                  |
| `manage_roles` | Nein     | Nein     | Ja      | Ja      | Personen einladen und Rollen zuweisen.                                                                                   |

Für `backup.create` benötigen Sie `view` und `manage_keys`. Für `backup.restore` benötigen Sie `manage` und `manage_keys`.

Ein Administrator kann nur die Rollen `viewer` und `member` zuweisen. Ein Inhaber kann alle Rollen zuweisen. Sie können Ihre eigene Rolle nicht ändern. Eine Organisation muss immer mindestens einen Inhaber haben.

In Versionen nach 0.6.4 kann nur eine Person mit der Rolle `owner` in einem Team die Teammitgliedschaften eines Organisationsinhabers ändern.

Öffnen Sie in der Konsole **Zugriff**, um die Mitglieder, Geltungsbereiche, Dienstkonten und Ihre Sitzungen anzuzeigen. In der CLI zeigt `identity.list` die für Sie sichtbaren Organisationen, Teams, Arbeitsbereiche, Personen und Rollen mit ihren IDs an.

## Ein Team oder einen Arbeitsbereich erstellen

Öffnen Sie unter **Zugriff** die Registerkarte **Org. & Arbeitsbereiche** und wählen Sie **+ Organisation erstellen**, **+ Team erstellen** oder **+ Arbeitsbereich erstellen**. Mit der CLI:

```bash
printf '%s\n' '{"Name":"Research","Organization":"<organization-id>"}' |
  delino-gateway rpc team.create --input -
printf '%s\n' '{"Name":"Staging","Team":"<team-id>"}' |
  delino-gateway rpc workspace.create --input -
```

Ein neues Team enthält einen Arbeitsbereich mit dem Namen `Default`. In dieser Version können Sie Organisationen, Teams und Arbeitsbereiche weder umbenennen noch löschen.

Um in einem anderen Arbeitsbereich zu arbeiten, wählen Sie ihn in der Konsole aus der Liste **Arbeitsbereich** aus oder setzen Sie `DELINO_GATEWAY_WORKSPACE` oder `--workspace`.

## Eine Person einladen

1. Wählen Sie unter **Zugriff** die Option **+ Benutzer einladen**. Geben Sie die E-Mail-Adresse, die ID des Teams oder der Organisation und die Rolle ein. Mit der CLI:

   ```bash
   printf '%s\n' '{"Email":"dev@example.org","Scope":"<team-id>","Role":"member"}' |
     delino-gateway rpc invite --input - --json
   ```

2. Das Ergebnis enthält ein Einladungstoken, das mit `dgi_` beginnt. Das Gateway versendet keine E-Mail. Übermitteln Sie der Person das Token über einen privaten Kanal.
3. Innerhalb von 24 Stunden öffnet die Person die Konsole, wählt **Einladungstoken annehmen** und gibt das Token sowie ein Passwort mit 12 bis 1024 Byte ein.

Eine Einladung funktioniert nur für eine E-Mail-Adresse, für die noch kein Konto existiert. Weisen Sie einer Person, die bereits ein Konto hat, stattdessen eine Rolle zu.

## Eine Rolle ändern oder entfernen

Verwenden Sie auf der Registerkarte **Mitglieder & Rollen** in der Zeile der Person die Option **Rolle zuweisen**, **Verschieben** oder **Rolle entfernen**. Mit der CLI:

```bash
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>","Role":"admin"}' |
  delino-gateway rpc role.bind --input -
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>"}' |
  delino-gateway rpc role.remove --input -
```

`team.transfer` verschiebt eine Person in einem Schritt in ein anderes Team. Dafür sind `User`, das aktuelle Team in `Scope`, das neue Team in `Team` und `Role` erforderlich. Der Vorgang schlägt fehl, wenn die Person auch eine Rolle auf Organisationsebene hat oder bereits Zugriff auf das neue Team hat.

Wenn eine Person die Berechtigung `use` verliert, funktionieren die virtuellen Schlüssel dieser Person nicht mehr. Stellen Sie neue Schlüssel mit einem anderen Inhaber aus, bevor Sie die Rolle entfernen.

## Dienstkonten {#service-accounts}

Verwenden Sie ein Dienstkonto für CI, Automatisierung, [KI-Agenten](/de/guide/gateway/ai-agents) und Anwendungen.

1. Wählen Sie auf der Registerkarte **Dienstkonten** die Option **+ Dienstkonto erstellen**. Mit der CLI:

   ```bash
   printf '%s\n' '{
     "Name": "deploy",
     "Scope": "<team-id>",
     "Role": "admin",
     "Permissions": ["view", "use", "manage"]
   }' | delino-gateway rpc service.create --input - --json
   ```

2. Kopieren Sie das Token, das mit `dgsa_` beginnt. Das Gateway zeigt es nicht erneut an.
3. Stellen Sie es dem Programm als `DELINO_GATEWAY_TOKEN` zusammen mit `DELINO_GATEWAY_WORKSPACE` zur Verfügung.

- `Permissions` kann `view`, `use`, `manage` und `manage_keys` enthalten, sofern sowohl die Rolle als auch Sie über diese Berechtigungen verfügen. Wählen Sie nur die Berechtigungen aus, die das Programm benötigt. Ein Dienstkonto kann keine Personen, Rollen, Teams, Arbeitsbereiche, Sitzungen oder anderen Dienstkonten verwalten.
- Das Dienstkonto gehört Ihnen. Wenn Sie eine Berechtigung verlieren, verliert das Dienstkonto sie ebenfalls.
- `Scope` ist die ID einer Organisation, eines Teams oder eines einzelnen Arbeitsbereichs.
- `ExpiresAt` ist optional: ein Zeitpunkt wie `2027-01-31T00:00:00Z`, der höchstens 365 Tage in der Zukunft liegt. Ohne diese Angabe hat das Token kein Ablaufdatum. `identity.list` zeigt das Ablaufdatum an.
- Sie können das Token nicht rotieren. Um es zu ersetzen, erstellen Sie ein neues Dienstkonto, passen das Programm an und widerrufen das alte Dienstkonto mit `service.revoke` und dessen `ID`. Die virtuellen Schlüssel des alten Kontos funktionieren ab diesem Zeitpunkt ebenfalls nicht mehr.

## Sitzungen und Passwörter

- Eine persönliche Sitzung dauert 12 Stunden. Das Neuladen der Konsolenseite verlängert sie nicht. Nach einer Anmeldung mit Passwort behält die Konsole die Sitzung beim Neuladen bei. Nach einer Einladung, einem Zurücksetzen des Passworts oder einer OIDC-Anmeldung öffnet sich beim Neuladen wieder die Anmeldeseite.
- Die Registerkarte **Meine Sitzungen** listet Ihre Sitzungen auf. Wählen Sie **Widerrufen**, um eine Sitzung zu beenden. Die CLI-Aktionen sind `session.list` und `session.revoke`.
- Sie können ein Passwort nicht direkt ändern. Der Inhaber der Installation erstellt mit **Wiederherstellen** oder `recover` ein Wiederherstellungstoken, das mit `dgr_` beginnt. Innerhalb von 15 Minuten wählt die Person auf der Anmeldeseite **Passwort mit Wiederherstellungstoken zurücksetzen**. Das Zurücksetzen beendet alle Sitzungen der Person und entfernt die OIDC-Verknüpfung. Danach muss die Person ihre [eigenen Konten](/de/guide/gateway/account-pools#manage) erneut bestätigen.
- Der Inhaber der Installation kann auch für das eigene Konto ein Wiederherstellungstoken erstellen, solange er angemeldet ist. Ohne Sitzung und ohne Passwort ist keine Wiederherstellung möglich. Bewahren Sie dieses Passwort in einem Passwortmanager auf.

## Mit OpenID Connect anmelden {#oidc}

Der Betreiber kann die Anmeldung mit einem ID-Token Ihres Identitätsanbieters zulassen:

1. Setzen Sie für jeden Gateway-Prozess `OIDC_ISSUER` auf die HTTPS-Adresse des Ausstellers und `OIDC_CLIENT_ID` auf die Client-ID. Starten Sie das Gateway neu.
2. Jede Person meldet sich einmal mit dem Passwort an und verknüpft das Konto: Wählen Sie unter **Meine Sitzungen** die Option **OIDC verknüpfen** und fügen Sie ein ID-Token ein. Die CLI-Aktion ist `oidc.link`.
3. Danach kann die Person auf der Anmeldeseite **OIDC** auswählen und ein neues ID-Token einfügen. Die CLI-Aktion ist `oidc.login`.

Das Token darf nur für diese Client-ID ausgestellt sein und muss eine verifizierte E-Mail-Adresse enthalten, die mit der Adresse des Kontos übereinstimmt. Das Gateway leitet Sie nicht zum Identitätsanbieter weiter, Sie müssen das ID-Token also selbst beschaffen. OIDC erstellt keine Konten.

## Audit-Protokoll {#audit}

Das Gateway protokolliert jeden Verwaltungsvorgang, einschließlich Lesezugriffen und abgelehnten Vorgängen, mit Zeitpunkt, Akteur, Aktion, Ziel, Ergebnis und Anfrage-ID. Die Eingabe protokolliert es nicht.

- Öffnen Sie in der Konsole **Zustand** und dann **Audit-Log**. Verwenden Sie in der CLI `audit.list`. Sie benötigen die Berechtigung `manage`.
- Für die gesamte Installation verwendet der Inhaber der Installation `audit.list` ohne Angabe eines Arbeitsbereichs:

  ```bash
  env -u DELINO_GATEWAY_WORKSPACE delino-gateway rpc audit.list --json
  ```

Das Gateway bewahrt die Einträge 365 Tage lang auf. Mit der [Einstellung `AUDIT_TTL`](/de/guide/gateway/settings) ändern Sie diesen Zeitraum.

Das Gateway bewahrt höchstens 1.000 Einträge zu Aufrufen ohne angemeldeten Akteur auf, etwa zu fehlgeschlagenen Anmeldungen, und höchstens 1.000 Einträge zu abgelehnten Aufrufen angemeldeter Akteure. Ist eine Grenze erreicht, entfernt es den ältesten Eintrag dieser Art. Ohne Arbeitsbereich liefert `audit.list` außerdem die Gesamtzahl der abgelehnten Aufrufe je Aktion und Ergebnis in Einträgen mit `Count`.

## Nächste Schritte

- [Virtuelle Schlüssel](/de/guide/gateway/virtual-keys) erklärt, wie Anwendungen Zugriff auf Modelle erhalten.
- [Sicherheit und Daten](/de/guide/gateway/security) listet alle Zugangsdaten auf und beschreibt, wie Sie sie rotieren.
