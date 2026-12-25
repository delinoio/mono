# Delino Gateway

Delino Gateway ist ein selbst gehostetes KI-Gateway. Ihre Anwendungen rufen einen einzigen Endpunkt mit einem Workspace-Schlüssel und einem Modell-Alias auf. Sie können das Modell, den Anbieter oder die Zugangsdaten hinter einem Alias ändern, ohne Ihre Anwendungen anzupassen.

**Delino Gateway ist eine Entwicklungsvorschau.** Beginnen Sie mit einem simulierten Anbieter und lesen Sie das [Betriebshandbuch](https://github.com/delinoio/mono/blob/main/oss/gateway/OPERATIONS.md), bevor Sie einen kostenpflichtigen Anbieter aktivieren.

## Gateway installieren

1. Öffnen Sie die [Delino-Gateway-Releases](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true).
2. Laden Sie `delino-gateway-v<version>-linux-<arch>.tar.gz` für `amd64` oder `arm64` herunter.
3. Vergleichen Sie die Datei mit ihrem Eintrag in `SHA256SUMS`.
4. Entpacken Sie das Archiv und legen Sie `delino-gateway` in Ihrem `PATH` ab.

Die ausführbare Datei enthält den Server, das Befehlszeilentool und die Webkonsole.

## Gateway starten

Sie benötigen eine eigene PostgreSQL-Datenbank und eine Datenbankrolle, die Tabellen erstellen darf.

1. Setzen Sie `DATABASE_URL` auf die Verbindungs-URL der Datenbank.
2. Erstellen Sie mit `openssl rand -base64 32` einen Installationsschlüssel und setzen Sie ihn als `MASTER_KEY`. Bewahren Sie den Schlüssel in einem Secret-Manager auf. Wenn Sie ihn verlieren, können Sie die gespeicherten Daten nicht mehr lesen.
3. Erstellen Sie den Eigentümer und starten Sie den Server. Das Passwort muss 12 bis 1024 Byte lang sein.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   delino-gateway serve
   ```

4. Öffnen Sie `http://127.0.0.1:8080` und melden Sie sich an der Webkonsole an.

Stellen Sie dem Gateway einen TLS-Endpunkt voran, bevor Sie den Fernzugriff erlauben.

## Testanfrage senden

Dieses Beispiel verwendet einen simulierten Anbieter. Es benötigt daher kein Anbieterkonto und verursacht keine Kosten. Es benötigt `curl` und `jq`.

1. Melden Sie sich in einem zweiten Terminal an und speichern Sie die Sitzung in Umgebungsvariablen:

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. Fügen Sie den simulierten Anbieter, den Alias `coding` und einen Workspace-Schlüssel hinzu:

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

3. Rufen Sie den Alias über den OpenAI-kompatiblen Endpunkt auf:

   ```bash
   curl http://127.0.0.1:8080/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

Die Konsole zeigt die Anfrage, das ausgewählte Modell und die Versuche beim Anbieter.

## Anbieter verbinden

Das Gateway akzeptiert die nativen Anfrageformate von OpenAI, Anthropic und Gemini. Um einen echten Anbieter zu verwenden, registrieren Sie dessen Endpunkt und Zugangsdaten, legen Sie die Ausgabenlimits fest und ersetzen Sie dann die simulierte Route des Alias. Die Befehle finden Sie in der [Anbietereinrichtung](https://github.com/delinoio/mono/blob/main/oss/gateway/README.md#connect-an-authorized-provider). Ein Aufruf bei einem echten Anbieter kann dort Kosten verursachen.

## Gateway Cloud verwenden

Delino Gateway Cloud ist eine gehostete Vorschau mit zwei Modi:

- **Gehostete Inferenz:** Delino betreibt das Gateway, und Sie stellen Ihre eigenen Anbieter-Zugangsdaten bereit.
- **Hybrid:** Ihre Installation führt die Anfragen aus, und Sie verwalten deren Richtlinie über Gateway Cloud.

Sie bezahlen den Modellanbieter direkt. Gateway Cloud erhebt während der Vorschau keine zusätzlichen Gebühren. Informationen zur Einrichtung finden Sie im [Gateway-Cloud-Leitfaden](https://github.com/delinoio/mono/blob/main/oss/gateway/CLOUD.md).
