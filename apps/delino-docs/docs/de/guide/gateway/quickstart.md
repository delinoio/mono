# Schnellstart

Mit dieser Anleitung starten Sie ein Gateway auf Ihrem Computer und senden eine Anfrage über einen Mock-Anbieter. Ein Mock-Anbieter gibt eine vordefinierte Antwort zurück. Sie brauchen daher kein Konto bei einem Anbieter und zahlen nichts.

## Voraussetzungen

- [Installieren](/de/guide/gateway/installation) Sie `delino-gateway`.
- Installieren Sie `curl` und `jq`.
- Bereiten Sie eine leere PostgreSQL-Datenbank vor. Für einen Test genügt ein Container:

  ```sh
  docker run -d --name gateway-db -p 127.0.0.1:5432:5432 \
    -e POSTGRES_USER=gateway -e POSTGRES_HOST_AUTH_METHOD=trust postgres:18
  ```

  Diese Datenbank akzeptiert Verbindungen ohne Passwort. Verwenden Sie sie nur für diesen Test.

Die Befehle auf dieser Seite sind für Bash geschrieben.

## Gateway starten

1. Legen Sie im ersten Terminal die Datenbank-URL und einen neuen Installationsschlüssel fest:

   ```bash
   export DATABASE_URL='postgres://gateway@127.0.0.1:5432/gateway?sslmode=disable'
   export MASTER_KEY="$(openssl rand -base64 32)"
   ```

   Lassen Sie dieses Terminal geöffnet. Wenn Sie das Gateway mit einem anderen Schlüssel neu starten, kann es die Datenbank nicht mehr lesen.

2. Erstellen Sie das Inhaberkonto. Verwenden Sie ein Passwort mit mindestens 12 Zeichen.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

3. Starten Sie den Server:

   ```bash
   delino-gateway serve
   ```

   Im Terminal wird `gateway started address=127.0.0.1:8080` angezeigt.

## Mock-Modell in der Konsole konfigurieren

1. Öffnen Sie `http://127.0.0.1:8080`. Melden Sie sich mit `owner@example.org` und Ihrem Passwort an. Die Seite **Übersicht** wird geöffnet.
2. Öffnen Sie **Anbieter** und wählen Sie **Mock-Anbieter hinzufügen** aus. Geben Sie den Namen `demo` ein und wählen Sie **Mock-Anbieter hinzufügen** aus.
3. Öffnen Sie **Aliasse** und wählen Sie **Alias binden** aus. Geben Sie die folgenden Werte ein und wählen Sie **Alias binden** aus:

   | Feld                            | Wert       |
   | ------------------------------- | ---------- |
   | **Alias-Name**                  | `coding`   |
   | **Anbietername**                | `demo`     |
   | **Upstream-Modell**             | `demo-v1`  |
   | **Kontextlimit in Tokens**      | `8192`     |
   | **Dieses Modell ist kostenlos** | Ausgewählt |

4. Öffnen Sie **Virtuelle Schlüssel** und wählen Sie **Virtuellen Schlüssel ausstellen** aus. Geben Sie den Namen `local-demo` ein und wählen Sie **Virtuellen Schlüssel ausstellen** aus.
5. Im Dialogfeld **Kopieren Sie jetzt Ihr Token** wird das Token angezeigt. Kopieren Sie es. Das Gateway zeigt es nicht erneut an.

Im nächsten Abschnitt führen Sie dieselben Schritte auf der Befehlszeile aus. Sie brauchen nur eine der beiden Methoden.

## Mock-Modell mit der CLI konfigurieren

1. Melden Sie sich in einem zweiten Terminal an. Die Befehle speichern die Sitzungsdaten in Umgebungsvariablen.

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. Fügen Sie den Anbieter und den Alias hinzu. Jeder Befehl gibt das gespeicherte Objekt aus.

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   ```

3. Stellen Sie einen virtuellen Schlüssel aus und speichern Sie das Token in einer Variablen:

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

   Wenn Sie den Schlüssel in der Konsole erstellt haben, verwenden Sie stattdessen den folgenden Befehl und fügen Sie das Token ein:

   ```bash
   read -rs -p 'Virtual key: ' virtual_key
   ```

## Anfrage senden

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

Der Mock-Anbieter antwortet:

```json
{
  "id": "chatcmpl-mock",
  "object": "chat.completion",
  "model": "demo-v1",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Mock" },
      "finish_reason": "stop"
    }
  ]
}
```

Das Modell in der Antwort ist `demo-v1`, obwohl die Anwendung `coding` gesendet hat.

## Anfrage untersuchen

Öffnen Sie in der Konsole **Anfragen** und wählen Sie die Anfrage aus. Auf der Seite werden der Alias, das ausgewählte Modell, der Status und jeder einzelne Versuch angezeigt.

Mit der CLI können Sie die Anfragen auflisten:

```bash
delino-gateway rpc request.list
```

Die Anfrage erscheint auch in den Metriken als Mock-Datenverkehr. **Nutzung** bleibt leer, da das Gateway für Mock-Anfragen weder die Nutzung noch die Kosten erfasst.

## Modell wechseln, ohne die Anwendung zu ändern

Ordnen Sie denselben Alias einem anderen Modell zu und senden Sie dieselbe Anfrage erneut:

```bash
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v2","Context":8192,"Free":true}]}' |
  delino-gateway rpc alias.set --input -
```

Die Antwort enthält jetzt `"model":"demo-v2"`.

## Aufräumen

1. Eine Sitzung läuft nach 12 Stunden ab. Um Sitzungen früher zu beenden, wählen Sie in der Konsole **Abmelden** aus. Für die Sitzung im zweiten Terminal verwenden Sie `delino-gateway rpc session.list` und `session.revoke`.
2. Entfernen Sie die Zugangsdaten aus dem Terminal:

   ```bash
   unset DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE virtual_key
   ```

3. Drücken Sie im ersten Terminal Strg+C, um den Server zu beenden.
4. Wenn Sie die Testdatenbank verwendet haben, entfernen Sie sie:

   ```sh
   docker rm -f gateway-db
   ```

## Nächste Schritte

- Unter [Anbieter und Schlüssel](/de/guide/gateway/providers) erfahren Sie, wie Sie einen echten Anbieter anbinden.
- Unter [Eine Anwendung verbinden](/de/guide/gateway/applications) finden Sie die SDK-Einstellungen.
- [Coding-Agenten verbinden](/de/guide/gateway/applications#coding-agents) richtet Claude Code, Codex oder OpenCode ein.
- Unter [Richtlinien und Budgets](/de/guide/gateway/policies) erfahren Sie, wie Sie Limits festlegen, bevor Kosten entstehen.
