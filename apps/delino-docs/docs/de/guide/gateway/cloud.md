# Gateway Cloud

Gateway Cloud ist eine gehostete Vorschauversion von Delino Gateway. Sie bietet zwei Modi:

- **Gehostete Inferenz:** Delino betreibt das Gateway. Ihre Anwendungen senden Anfragen an `https://gateway.api.delino.io`, und Sie stellen Ihre eigenen Anbieterschlüssel bereit.
- **Hybrid:** Ihre eigene Installation verarbeitet die Anfragen. Sie veröffentlichen die Richtlinie Ihrer Installation in Gateway Cloud, und Gateway Cloud empfängt den Status und die Gesamtnutzungsdaten der Installation.

Sie bezahlen die Modellanbieter direkt. Während der Vorschauphase erhebt Gateway Cloud keine zusätzlichen Gebühren und erfordert kein Abrechnungskonto.

## Bevor Sie beginnen

- [Installieren Sie das Archiv oder das Image](/de/guide/gateway/installation) von `delino-gateway` in Version 0.2.0 oder höher. Gateway Cloud hat keine Webkonsole. Sie verwenden die Befehle von `delino-gateway cloud`.
- Sie benötigen ein Delino-Konto. Sie verwalten es unter [Delino Accounts](https://accounts.delino.io).
- Fordern Sie den Anmeldeendpunkt und die Anwendungs-ID für die Vorschauversion bei dem Administrator an, der Ihnen Zugriff gewährt hat. Der Befehl hat keine Standardwerte für diese Angaben.
- Installieren Sie `jq`. Die Beispiele sind für Bash ausgelegt.

## Anmelden {#sign-in}

1. Legen Sie die beiden Werte fest:

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. Starten Sie die Anmeldung. Der Befehl zeigt eine Webadresse und einen Code an. Öffnen Sie die Adresse, melden Sie sich an und geben Sie den Code ein.

   ```bash
   export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
   ```

Der Befehl schreibt das Token ausschließlich in die Standardausgabe, sodass es im Beispiel nicht angezeigt wird. Das Token ist nur kurze Zeit gültig. Wenn ein Befehl `unauthenticated` meldet, melden Sie sich erneut an. Führen Sie zum Schluss `unset DELINO_GATEWAY_CLOUD_TOKEN` aus.

## Gehostete Inferenz verwenden {#hosted}

1. Rufen Sie die ID Ihres Arbeitsbereichs ab. Beim ersten Aufruf werden für Ihr Konto eine private Organisation, ein Team und ein Arbeitsbereich erstellt.

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. Fügen Sie einen simulierten Anbieter und einen Alias hinzu:

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
   ```

3. Stellen Sie einen virtuellen Schlüssel aus und senden Sie eine Anfrage:

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

Um einen echten Anbieter zu verwenden, folgen Sie der Anleitung unter [Anbieter und Schlüssel](/de/guide/gateway/providers) und verwenden Sie dabei `cloud rpc` und `--workspace`. Legen Sie [Limits](/de/guide/gateway/policies) fest, bevor Sie Schlüssel ausstellen. Verwenden Sie in Anwendungen für die OpenAI-SDKs die Basis-URL `https://gateway.api.delino.io/v1` und für die Anthropic- und Google-SDKs die Basis-URL `https://gateway.api.delino.io`.

Die CLI verwendet für `cloud`-Befehle weder `DELINO_GATEWAY_WORKSPACE` noch `DELINO_GATEWAY_TOKEN` oder `DELINO_GATEWAY_URL`. Geben Sie den Arbeitsbereich immer mit `--workspace` an.

### Unterschiede zu Ihrer eigenen Installation {#differences}

- Ein echter Anbieter muss einen Schlüssel erfordern, und seine Basis-URL muss ein von Delino genehmigter HTTPS-Ursprung sein. Bei einem anderen Ursprung schlägt `provider.set` mit `permission_denied` fehl. Standardmäßig ist `https://api.openai.com` der genehmigte Ursprung.
- Geben Sie den Anbieterschlüssel in `Secret` an. Verweise auf Geheimnisspeicher sind nicht verfügbar.
- Sie können Teams, Arbeitsbereiche und [Diensttokens](#service-tokens) erstellen, aber keine Personen einladen oder Rollen zuweisen.
- Folgende Funktionen sind nicht verfügbar: Sicherung und Wiederherstellung, Agentenausführungen, geplante Schlüsselrotation, Webhooks, öffentlicher Status, Anbieterabrechnungen und OIDC-Anmeldung.
- Sie können die gesamte [Arbeitsbereichskonfiguration](/de/guide/gateway/configuration) mit `config.preview`, `config.apply`, `config.history` und `config.rollback` ändern. Jeder darin enthaltene Anbieter muss entweder ein simulierter Anbieter sein oder einen genehmigten Ursprung verwenden und einen Schlüssel erfordern. `config.import` entfernt andere Endpunkte und gibt eine Warnung aus.
- `Health.ProbeInterval` muss 0 sein oder mindestens eine Minute betragen. Ohne Zustandsprüfungen kehrt ein [fehlerhaftes Modell](/de/guide/gateway/routing#health) nicht in den fehlerfreien Zustand zurück.
- Eine Überwachungsregel darf kein `Destination` enthalten. Rufen Sie die [aufgezeichneten Warnmeldungen](/de/guide/gateway/monitoring#recorded-alerts) mit `monitor.get` und den Zustand der Anbieter mit `status.get` ab.

Anfragedetails werden 30 Tage lang aufbewahrt. Nutzungsdaten und Audit-Einträge werden 365 Tage lang aufbewahrt.

### Einem Programm eigenen Zugriff gewähren {#service-tokens}

Das Token von `cloud login` ist nur kurze Zeit gültig. Erstellen Sie für einen KI-Agenten oder ein anderes Programm ein Diensttoken für einen einzelnen Arbeitsbereich. Wählen Sie nur die Berechtigungen aus, die das Programm benötigt. In diesem Beispiel ist das Token 30 Tage lang gültig:

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

Verwenden Sie unter macOS für die erste Zeile `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ`.

Die Datei `service.json` enthält das Token. Übertragen Sie den Wert von `Token` als `DELINO_GATEWAY_CLOUD_TOKEN` in die Geheimnisverwaltung des Programms und löschen Sie die Datei.

- `Scope` ist die ID eines Teams oder eines Arbeitsbereichs. `ExpiresAt` ist optional und darf höchstens 365 Tage in der Zukunft liegen.
- `Permissions` kann die Werte `view`, `use`, `manage` und `manage_keys` enthalten.
- Das Token funktioniert nur mit `cloud rpc`. Damit können Sie weder Inferenz ausführen noch Hybrid-Installationen ändern oder Teams, Arbeitsbereiche oder weitere Diensttokens erstellen.
- `identity.list` zeigt die aktiven Dienstkonten unter `Services` an. Um einem Dienstkonto den Zugriff zu entziehen, verwenden Sie `service.revoke` mit seiner `ID`. Virtuelle Schlüssel, die das Konto für sich selbst ausgestellt hat, werden gleichzeitig ungültig.

## Ihre Installation mit Hybrid verwalten {#hybrid}

Mit Hybrid verarbeitet Ihre Installation weiterhin alle Anfragen und behält die Anbieterschlüssel. Sie baut die Verbindung zu Gateway Cloud auf, sodass kein eingehender Zugriff erforderlich ist.

### Eine Installation verbinden

1. Konfigurieren Sie die Anbieter, die Anbieterschlüssel und die Routen in Ihrer Installation. Behalten Sie die [lokale Verwaltungssitzung](/de/guide/gateway/cli#session) in `DELINO_GATEWAY_TOKEN` und `DELINO_GATEWAY_WORKSPACE` und das Cloud-Token in `DELINO_GATEWAY_CLOUD_TOKEN`.
2. Registrieren Sie die Installation. Der Name dient der leichteren Identifizierung durch Personen.

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. Veröffentlichen Sie die aktuelle Konfiguration als erste Version. Das Dokument ist ein JSON-Objekt mit einem Eintrag pro Arbeitsbereich. Die erwartete Version für die erste Veröffentlichung ist 0.

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   Wenn in der Installation mehrere Arbeitsbereiche konfiguriert sind, nehmen Sie alle in dasselbe Objekt auf. Stellen Sie vor der Veröffentlichung sicher, dass Namen, URLs und simulierte Antworten weder Geheimnisse noch Kundendaten enthalten.

4. Übertragen Sie zwei Werte aus `registration` in die Geheimnisverwaltung der Installation: `.credentials.token` als `HYBRID_TOKEN` und `.credentials.signingKey` als `HYBRID_SIGNING_KEY`. Gateway Cloud zeigt diese Werte nicht erneut an. Führen Sie anschließend `unset registration` aus.
5. Legen Sie `HYBRID` für jeden Prozess der Installation fest und starten Sie die Installation neu. `Validity` wird in Nanosekunden angegeben. Dieser Wert entspricht fünf Minuten.

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. Prüfen Sie die Verbindung. `Serving` muss den Wert `true` haben.

   ```bash
   delino-gateway rpc hybrid.status
   ```

   Die Konsole zeigt dieselben Daten unter **Zugriff** auf der Registerkarte **Hybrid** an. Nur der Eigentümer der Installation kann sie sehen.

### Die Richtlinie ändern

1. Rufen Sie die aktuelle Version und die Richtlinie ab:

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. Bearbeiten Sie die vollständige Richtlinie und veröffentlichen Sie sie mit der aktuellen Versionsnummer:

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

Die Installation prüft die neue Version innerhalb weniger Sekunden und wendet sie an. Wenn in der Zwischenzeit eine andere Person eine Version veröffentlicht hat, schlägt der Befehl mit `failed_precondition` fehl. Rufen Sie die Richtlinie in diesem Fall erneut ab.

Solange Hybrid aktiv ist, lehnt die Installation lokale Änderungen an Anbietern, Aliasen, Richtlinien und der Konfiguration sowie eine Wiederherstellung ab. Anbieterschlüssel, virtuelle Schlüssel und Rollen bleiben lokal und können weiterhin geändert werden.

Gateway Cloud kann keine Anbieter hinzufügen oder ändern. Die Anbieter in der veröffentlichten Richtlinie müssen mit denen in der Installation übereinstimmen. So ändern Sie einen Anbieter:

1. Entfernen Sie die drei `HYBRID`-Einstellungen aus der Installation und starten Sie sie neu.
2. Ändern Sie den Anbieter lokal.
3. Veröffentlichen Sie die neue Konfiguration.
4. Stellen Sie die Einstellungen wieder her und starten Sie die Installation erneut.

### Verbindungsverlust

Jede erfolgreiche Synchronisierung verlängert die Gültigkeit der Richtlinie um fünf Minuten oder um die in `Validity` angegebene kürzere Dauer. Wenn die Verbindung abbricht, arbeitet die Installation bis zum Ablauf dieser Frist mit der letzten Richtlinie weiter. Danach lehnt sie alle Anfragen mit dem Statuscode 403 ab, und `GET /readyz` gibt 503 zurück. Sobald die Synchronisierung wieder erfolgreich ist, nimmt die Installation den Betrieb wieder auf.

### Status und Nutzung anzeigen

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

Das Ergebnis enthält den zuletzt gemeldeten Status, den Zeitpunkt der Meldung in `reportedUnix` und die stündlichen Nutzungsdaten für maximal 168 Stunden. Ein Status kann veraltet sein. Prüfen Sie daher den Zeitpunkt der Meldung. Um ältere Nutzungsdaten abzurufen, geben Sie nach der Installations-ID die älteste zurückgegebene Stunde in Unix-Sekunden an.

Wenn die Übermittlung eines Berichts mehrmals fehlschlägt, hält die Installation ihn zurück. Beheben Sie das Problem und verwenden Sie auf der Registerkarte **Hybrid** die Option **Übermittlung per ID erneut versuchen** oder `hybrid.replay` mit der `ID` aus `HeldIDs`.

### Welche Daten Gateway Cloud empfängt {#hybrid-data}

- Die veröffentlichte Konfiguration.
- Den Status: Richtlinienversion, letzte Synchronisierung, Ablaufzeitpunkt, Betriebszustand, Synchronisierungsfehler und Anzahl der zurückgehaltenen Berichte.
- Die stündlichen Nutzungsdaten der gesamten Installation: Anfragen, Eingabetokens, Ausgabetokens und Kosten.

Gateway Cloud empfängt weder Prompts noch Antworten, Anbieterschlüssel, virtuelle Schlüssel oder Nutzungsdaten einzelner Schlüssel oder Kunden.

### Die Zugangsdaten der Verbindung rotieren oder die Verbindung widerrufen

- `delino-gateway cloud rotate "$installation" --json` ersetzt das Token und den Signaturschlüssel. Die alten Werte werden sofort ungültig. Hinterlegen Sie daher die neuen Werte für jeden Prozess, bevor die aktuelle Richtlinie abläuft.
- `delino-gateway cloud revoke "$installation"` beendet die Registrierung dauerhaft. Die Installation kann bis zu fünf Minuten lang mit der letzten Richtlinie weiterarbeiten. Um die Installation ohne Gateway Cloud zu verwenden, entfernen Sie die `HYBRID`-Einstellungen und starten Sie die Installation neu. Sie behält die letzte Richtlinie als lokale Konfiguration bei.

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/gateway/security) vergleicht die Datenspeicherung in allen Modi.
- Die [Befehlsreferenz](/de/guide/gateway/cli) listet die Cloud-Befehle auf.
