# Gateway Cloud

Gateway Cloud ist eine gehostete Vorschauversion von Delino Gateway. Sie bietet zwei Betriebsmodi:

- **Gehostete Inferenz:** Delino betreibt das Gateway. Ihre Anwendungen senden Anfragen an `https://gateway.api.delino.io`, und Sie verwenden Ihre eigenen Anbieterschlüssel.
- **Hybrid:** Ihre eigene Installation verarbeitet die Anfragen. Sie veröffentlichen die Richtlinie Ihrer Installation in Gateway Cloud, und Gateway Cloud erhält deren Status und Gesamtnutzung.

Sie bezahlen die Modellanbieter direkt. Bei der gehosteten Inferenz berechnet Gateway Cloud zusätzlich 0,1 Credits pro erfolgreicher Modellanfrage. [Verknüpfen Sie deshalb ein Abrechnungskonto](/de/guide/accounts-billing#set-up-billing), bevor Sie Anfragen an einen Anbieter senden. Mock-Anfragen und Hybrid werden nicht berechnet.

Sie benötigen ein [Delino-Konto](/de/guide/accounts-billing/account).

## Webkonsole verwenden {#console}

1. Melden Sie sich bei [Delino Console](https://console.delino.io) an. Ihre persönliche Organisation wird automatisch erstellt. Öffnen Sie [Gateway Cloud](https://console.delino.io/products/gateway); Sie gelangen zur **Übersicht** Ihrer persönlichen Organisation. Wählen Sie für die Teamarbeit zuerst die Teamorganisation in Delino Console und öffnen Sie dort Gateway Cloud. Beim Öffnen von Gateway Cloud entsteht kein Arbeitsbereich. Deshalb erstellt zuerst ein Gateway-Administrator unter **Zugriff** ein Team, wodurch automatisch auch dessen Arbeitsbereich `Default` entsteht.
2. Fügen Sie einen Anbieter, einen Anbieterschlüssel und einen Alias hinzu. Die Seiten entsprechen denen der Konsole Ihrer eigenen Installation, allerdings ohne die Funktionen, die [in Gateway Cloud nicht verfügbar sind](#differences).
3. Stellen Sie einen virtuellen Schlüssel aus. Unter **Übersicht** finden Sie die Basis-URL für die SDKs.
4. Um mehrere Ihrer eigenen Abonnements zu nutzen, öffnen Sie **Konten**. **Modelle** zeigt große Preisänderungen, die auf Ihre Entscheidung warten.

Auf der Seite **Installationen** registrieren und verwalten Sie die Installationen für [Hybrid](#hybrid).

Die Konsole hat noch keine Seiten **Zustand** und **Konfiguration** und kann keine Diensttokens erstellen. Verwenden Sie für Warnmeldungen, das Audit-Protokoll, die [Arbeitsbereichskonfiguration](/de/guide/gateway/configuration) und [Diensttokens](#service-tokens) das Befehlszeilenwerkzeug.

Die nächsten Abschnitte beschreiben dieselben Aufgaben auf der Befehlszeile.

## Befehlszeile vorbereiten {#before-you-start}

- [Installieren Sie das Archiv oder das Image](/de/guide/gateway/installation) von `delino-gateway` in Version 0.7.0 oder höher.
- Lassen Sie sich den Anmeldeendpunkt und die Anwendungs-ID für die Vorschauversion von dem Administrator geben, der Ihnen den Zugriff gewährt hat. Der Befehl hat für diese Werte keine Standardwerte.
- Installieren Sie `jq`. Die Beispiele sind für Bash ausgelegt.

## Über die Befehlszeile anmelden {#sign-in}

1. Legen Sie die Anmeldedaten und die Organisations-ID für Gateway Cloud fest.

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_CLOUD_ORGANIZATION_ID=<organization-id>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. Starten Sie die Anmeldung. Der Befehl zeigt eine Webadresse und einen Code an. Öffnen Sie die Adresse, melden Sie sich an und geben Sie den Code ein.

   ```bash
   delino-gateway cloud login --save
   delino-gateway cloud whoami
   ```

Der Befehl [speichert die Anmeldung](/de/guide/gateway/cli#saved-login) und Ihren ersten Arbeitsbereich für spätere `cloud`-Befehle. Er erneuert das Zugriffstoken automatisch. Um die Anmeldung zu widerrufen und zu löschen, führen Sie `delino-gateway cloud logout` aus.

Versionen nach 0.7.4 können eine Anmeldung nicht erneuern, die eine frühere Version im Schlüsselbund des Betriebssystems gespeichert hat. Führen Sie nach dem Upgrade `delino-gateway cloud login --save` erneut aus.

Um das Token stattdessen nur im aktuellen Terminal zu speichern, verwenden Sie diesen Befehl:

```bash
export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
```

Dieses Token ist nur kurze Zeit gültig. Wenn ein Befehl `unauthenticated` meldet, melden Sie sich erneut an. Führen Sie `unset DELINO_GATEWAY_CLOUD_TOKEN` aus, wenn Sie fertig sind.

## Gehostete Inferenz verwenden {#hosted}

1. Rufen Sie die ID des in Gateway Cloud erstellten Arbeitsbereichs ab.

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. Fügen Sie einen Mock-Anbieter und einen Alias hinzu:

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

Um einen echten Anbieter zu verwenden, folgen Sie der Anleitung unter [Anbieter und Schlüssel](/de/guide/gateway/providers) und verwenden Sie dabei `cloud rpc` und `--workspace`. Legen Sie [Limits](/de/guide/gateway/policies) fest, bevor Sie Schlüssel ausstellen. Verwenden Sie in Anwendungen die Basis-URL `https://gateway.api.delino.io/v1` für OpenAI-SDKs und `https://gateway.api.delino.io` für die SDKs von Anthropic und Google.

Diese Befehle funktionieren auch mit Gateway Cloud:

- `delino-gateway account connect <service> --name <name> --pool <pool> --cloud` verbindet [Ihre eigenen Abonnements](/de/guide/gateway/account-pools).
- `delino-gateway setup <client> --model <alias> --issue-key --cloud` richtet [Claude Code, Codex oder OpenCode](/de/guide/gateway/applications#coding-agents) ein.
- `delino mcp install <client> --cloud` lässt einen [KI-Agenten](/de/guide/gateway/ai-agents) Ihren Arbeitsbereich betreiben.

Die CLI verwendet `DELINO_GATEWAY_WORKSPACE`, `DELINO_GATEWAY_TOKEN` und `DELINO_GATEWAY_URL` nicht für `cloud`-Befehle. Geben Sie den Arbeitsbereich mit `--workspace` an oder verwenden Sie den Arbeitsbereich der gespeicherten Anmeldung.

### Unterschiede zur eigenen Installation {#differences}

- Ein echter Anbieter muss einen Schlüssel erfordern, und seine Basis-URL muss unter einem von Delino genehmigten HTTPS-Ursprung liegen. Bei einem anderen Ursprung schlägt `provider.set` mit `permission_denied` fehl. Standardmäßig sind die Ursprünge aller Vorlagen mit einer öffentlichen Basis-URL genehmigt. Einen Anbieter in Ihrem eigenen Netzwerk können Sie nicht nutzen.
- Geben Sie den Anbieterschlüssel in `Secret` an. Verweise auf Secret-Stores sind nicht verfügbar.
- Sie können Teams, Arbeitsbereiche und [Diensttokens](#service-tokens) erstellen. Der Inhaber hat Administratorzugriff auf alle Produkte. Unter **Einstellungen** → **Berechtigungen** gewährt er allen anderen Mitgliedern, auch Administratoren der Organisation, Zugriff auf jedes einzelne Produkt.
- Folgende Funktionen sind nicht verfügbar: Sicherung und Wiederherstellung, Agentenläufe, geplante Schlüsselrotation, Webhooks, öffentlicher Status, Anbieterabrechnungen und OIDC-Anmeldung.
- Sie können die gesamte [Arbeitsbereichskonfiguration](/de/guide/gateway/configuration) mit `config.preview`, `config.apply`, `config.history` und `config.rollback` ändern. Jeder darin enthaltene Anbieter muss entweder ein Mock-Anbieter sein oder einen genehmigten Ursprung verwenden und einen Schlüssel erfordern. `config.import` entfernt andere Endpunkte und gibt eine Warnung aus.
- `Health.ProbeInterval` muss 0 oder mindestens eine Minute betragen. Ohne Prüfungen wird ein [nicht funktionsfähiges Modell](/de/guide/gateway/routing#health) erst durch eine spätere Anfrage wieder verfügbar.
- Eine [Zugriffsregel](/de/guide/gateway/policies#access) mit `CIDRs` vergleicht die IP-Adresse Ihres Clients.
- Eine Überwachungsregel darf keine `Destination` enthalten. Rufen Sie die [aufgezeichneten Warnmeldungen](/de/guide/gateway/monitoring#recorded-alerts) mit `monitor.get` und den Zustand der Anbieter mit `status.get` ab.

Anfragedetails werden 30 Tage lang aufbewahrt. Nutzungsdaten und Audit-Protokolleinträge werden 365 Tage lang aufbewahrt.

### Einem Programm eigenen Zugriff gewähren {#service-tokens}

Das Token von `cloud login` ist nur kurze Zeit gültig. Erstellen Sie für einen KI-Agenten oder ein anderes Programm ein Diensttoken für einen einzelnen Arbeitsbereich. Wählen Sie nur die Berechtigungen aus, die das Programm benötigt. Das Token in diesem Beispiel ist 30 Tage lang gültig:

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

Verwenden Sie unter macOS für die erste Zeile `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ`.

Die Datei `service.json` enthält das Token. Übertragen Sie den Wert von `Token` als `DELINO_GATEWAY_CLOUD_TOKEN` in den Secret-Manager des Programms und löschen Sie die Datei.

- Wenn das Programm ein eigenes Benutzerkonto auf einem Computer hat, kann es stattdessen mit `delino-gateway cloud login --token --save` [das Token speichern](/de/guide/gateway/cli#saved-login).
- `Scope` ist die ID eines Teams oder eines Arbeitsbereichs. `ExpiresAt` ist optional und darf höchstens 365 Tage in der Zukunft liegen.
- `Permissions` kann `view`, `use`, `manage` und `manage_keys` enthalten. Ein Programm, das Konten verbindet oder Pools ändert, benötigt `manage_keys`. Um ein neues Konto zu prüfen und seinen Status anzuzeigen, benötigt es zusätzlich `view`. Um einen virtuellen Schlüssel auszustellen, benötigt es `manage` und `use`.
- Das Token funktioniert mit `cloud rpc` sowie mit den Befehlen `account`, `setup` und `delino mcp` mit der Option `--cloud`. Es kann weder Inferenzanfragen ausführen noch Hybrid-Installationen ändern oder Teams, Arbeitsbereiche oder weitere Diensttokens erstellen.
- `identity.list` zeigt die aktiven Dienstkonten unter `Services` an. Um ein Dienstkonto zu widerrufen, verwenden Sie `service.revoke` mit dessen `ID`. Virtuelle Schlüssel, die das Konto für sich selbst ausgestellt hat, werden gleichzeitig ungültig.

## Eigene Installation mit Hybrid verwalten {#hybrid}

Mit Hybrid verarbeitet Ihre Installation weiterhin alle Anfragen und behält die Anbieterschlüssel. Sie baut die Verbindung zu Gateway Cloud selbst auf, sodass Sie keinen eingehenden Zugriff erlauben müssen.

### Installation verbinden

1. Konfigurieren Sie die Anbieter, die Anbieterschlüssel und die Routen in Ihrer Installation. Speichern Sie die [lokale Verwaltungssitzung](/de/guide/gateway/cli#session) in `DELINO_GATEWAY_TOKEN` und `DELINO_GATEWAY_WORKSPACE` und das Cloud-Token in `DELINO_GATEWAY_CLOUD_TOKEN`.
2. Registrieren Sie die Installation. Der Name dient Personen zur Identifizierung und kann bis zu 128 Byte lang sein. Jede Ihrer Installationen benötigt einen eigenen Namen, bis Sie sie widerrufen. Gateway Cloud begrenzt außerdem die Zahl der Installationen pro Konto, einschließlich widerrufener Installationen.

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. Veröffentlichen Sie die aktuelle Konfiguration als erste Version. Das Dokument ist ein JSON-Objekt mit einem Eintrag pro Arbeitsbereich. Bei der ersten Veröffentlichung ist die erwartete Version 0.

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   Wenn in der Installation mehrere Arbeitsbereiche konfiguriert sind, fügen Sie alle in dasselbe Objekt ein. Stellen Sie vor der Veröffentlichung sicher, dass Namen, URLs und Mock-Antworten weder Secrets noch Kundendaten enthalten.

4. Übertragen Sie zwei Werte aus `registration` in den Secret-Manager der Installation: `.credentials.token` als `HYBRID_TOKEN` und `.credentials.signingKey` als `HYBRID_SIGNING_KEY`. Gateway Cloud zeigt diese Werte nicht erneut an. Führen Sie anschließend `unset registration` aus.
5. Legen Sie `HYBRID` für jeden Prozess der Installation fest und starten Sie die Installation neu. `Validity` wird in Nanosekunden angegeben. Der folgende Wert entspricht fünf Minuten.

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. Überprüfen Sie die Verbindung. `Serving` muss den Wert `true` haben.

   ```bash
   delino-gateway rpc hybrid.status
   ```

   Die Konsole zeigt dieselben Daten unter **Zugriff** auf der Registerkarte **Hybrid** an. Nur der Inhaber der Installation kann sie sehen.

### Richtlinie ändern

1. Rufen Sie die aktuelle Version und die Richtlinie ab:

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. Bearbeiten Sie die vollständige Richtlinie und veröffentlichen Sie sie mit der aktuellen Versionsnummer:

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

Die Installation prüft die neue Version innerhalb weniger Sekunden und wendet sie an. Wenn in der Zwischenzeit eine andere Person eine Version veröffentlicht hat, schlägt der Befehl mit `failed_precondition` fehl. Rufen Sie die Richtlinie erneut ab.

Solange Hybrid aktiv ist, lehnt die Installation lokale Änderungen an Anbietern, Aliassen, Richtlinien und der Konfiguration sowie Wiederherstellungen ab. Anbieterschlüssel, virtuelle Schlüssel und Rollen bleiben lokal, und Sie können sie ändern.

Gateway Cloud kann keine Anbieter hinzufügen oder ändern. Die Anbieter in der veröffentlichten Richtlinie müssen mit denen in der Installation übereinstimmen. So ändern Sie einen Anbieter:

1. Entfernen Sie die drei `HYBRID`-Einstellungen aus der Installation und starten Sie sie neu.
2. Ändern Sie den Anbieter lokal.
3. Veröffentlichen Sie die neue Konfiguration.
4. Stellen Sie die Einstellungen wieder her und starten Sie die Installation erneut.

### Verbindungsabbruch

Jede erfolgreiche Synchronisierung verlängert die Gültigkeit der Richtlinie um fünf Minuten oder um die kürzere, in `Validity` angegebene Dauer. Wenn die Verbindung abbricht, arbeitet die Installation bis zum Ablauf dieses Zeitraums mit der letzten Richtlinie weiter. Danach lehnt sie alle Anfragen mit dem Status 403 ab, und `GET /readyz` gibt 503 zurück. Sobald eine Synchronisierung gelingt, nimmt sie wieder Anfragen an.

### Status und Nutzung anzeigen

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

Das Ergebnis enthält den zuletzt gemeldeten Status, den Zeitpunkt dieses Status in `reportedUnix` und die stündlichen Nutzungsdaten für maximal 168 Stunden. Ein Status kann veraltet sein, prüfen Sie daher den Zeitpunkt. Um ältere Nutzungsdaten abzurufen, geben Sie nach der Installations-ID die älteste zurückgegebene Stunde in Unix-Sekunden an.

Wenn die Übermittlung eines Berichts mehrmals fehlschlägt, hält die Installation ihn zurück. Beheben Sie das Problem und verwenden Sie **Zustellung per ID wiederholen** auf der Registerkarte **Hybrid** oder `hybrid.replay` mit der `ID` aus `HeldIDs`.

### Welche Daten Gateway Cloud erhält {#hybrid-data}

- Die veröffentlichte Konfiguration.
- Den Status: Richtlinienversion, letzte Synchronisierung, Ablaufzeitpunkt, Betriebsbereitschaft, Synchronisierungsfehler und Anzahl der zurückgehaltenen Berichte.
- Die stündliche Nutzung der gesamten Installation: Anfragen, Eingabetokens, Ausgabetokens und Kosten. In Versionen nach 0.7.4 sendet die Installation die Nutzung einer Stunde frühestens fünf Minuten nach deren Ende.

Gateway Cloud erhält weder Prompts noch Antworten, Anbieterschlüssel, virtuelle Schlüssel oder Nutzungsdaten einzelner Schlüssel oder Kunden.

### Zugangsdaten rotieren oder Verbindung widerrufen

- `delino-gateway cloud rotate "$installation" --json` ersetzt das Token und den Signaturschlüssel. Die alten Werte werden sofort ungültig, übertragen Sie daher die neuen Werte auf jeden Prozess, bevor die aktuelle Richtlinie abläuft.
- `delino-gateway cloud revoke "$installation"` beendet die Registrierung dauerhaft. Die Installation kann noch bis zu fünf Minuten mit der letzten Richtlinie weiterarbeiten. Um die Installation ohne Gateway Cloud zu verwenden, entfernen Sie die `HYBRID`-Einstellungen und starten Sie sie neu. Die letzte Richtlinie bleibt als lokale Konfiguration erhalten.

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/gateway/security) vergleicht, was jeder Betriebsmodus speichert.
- Die [Befehlsreferenz](/de/guide/gateway/cli) listet die Cloud-Befehle auf.
