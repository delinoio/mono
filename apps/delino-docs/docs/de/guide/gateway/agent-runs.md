# Agentenläufe

Ein Lauf fasst die Anfragen einer einzelnen Agentenausführung zusammen. Sie können einen Lauf begrenzen, seine Anfragen und Tool-Aufrufe in einem Trace ansehen und ihn zusammen mit seinen untergeordneten Läufen stoppen.

Das Gateway startet und stoppt keine Agentenprozesse. Es steuert nur die Modellanfragen des Laufs.

## Lauf starten

Öffnen Sie in der Konsole **Agentenläufe** und wählen Sie **+ Lauf starten**. Mit der CLI:

```bash
run="$(printf '%s\n' '{"KeyID":"<virtual-key-id>","Requests":200,"MicroUSD":5000000}' |
  delino-gateway rpc run.start --input - --json)"
run_id="$(printf '%s\n' "$run" | jq -er '.ID')"
```

| Feld                             | Bedeutung                                                                                                                |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| `KeyID`                          | Virtueller Schlüssel des Laufs. Sie müssen den Schlüssel besitzen oder die Berechtigung `manage` haben.                  |
| `ParentID`                       | Der Lauf, der diesen Lauf gestartet hat. Die Nutzung wird auch auf die Limits der übergeordneten Läufe angerechnet.      |
| `Runtime`                        | Name eines registrierten [Webhooks](/de/guide/gateway/settings#webhooks), der beim Stoppen eine Benachrichtigung erhält. |
| `Requests`, `Tokens`, `MicroUSD` | Limits des Laufs. Null oder ein ausgelassenes Feld bedeutet, dass kein Limit gilt.                                       |

Sie benötigen die Berechtigung `use`.

## Anfragen im Lauf senden

Senden Sie die Lauf-ID im Header `X-Delino-Gateway-Run` jeder Anfrage:

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H "X-Delino-Gateway-Run: $run_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

Eine Anfrage ohne diesen Header gehört nicht zum Lauf. Damit ein Agent nur in seinem Lauf arbeiten kann, geben Sie ihm einen [kurzlebigen Schlüssel](/de/guide/gateway/virtual-keys#ephemeral) mit der `RunID`:

```bash
printf '%s\n' "{\"KeyID\":\"<virtual-key-id>\",\"RunID\":\"$run_id\",\"ExpiresAt\":\"2027-01-15T04:00:00Z\"}" |
  delino-gateway rpc key.derive --input - --json
```

Dieser Schlüssel funktioniert nur mit dem Header des zugehörigen Laufs. Ohne den Header erhält die Anfrage den Statuscode 401.

## Tool-Aufrufe protokollieren

Das Gateway sieht die Tool-Aufrufe, die ein Modell vorschlägt, aber nicht, ob sie ausgeführt werden. Das Programm, das die Tools ausführt, kann das Ergebnis jedes Aufrufs melden:

```bash
printf '%s\n' '{
  "RunID": "<run-id>",
  "RequestID": "<request-id>",
  "CallID": "call-1",
  "Name": "read_file",
  "DurationMS": 12,
  "Outcome": "success"
}' | delino-gateway rpc tool.record --input -
```

- `RequestID` ist die `X-Request-ID` einer Anfrage innerhalb des Laufs.
- `Outcome` ist `success`, `failed` oder `blocked`. Senden Sie bei `blocked` auch die Regel `Rule`, die den Aufruf blockiert hat.
- Sie können jede Aufruf-ID pro Anfrage nur einmal melden.
- Senden Sie keine Argumente oder Ergebnisse. Das Gateway hat dafür keine Felder.

## Trace ansehen

Wählen Sie unter **Agentenläufe** einen Lauf aus. Der Trace zeigt den Laufbaum, den zeitlichen Verlauf der Anfragen, Versuche und Fallbacks sowie die gemeldeten Tool-Aufrufe. Verwenden Sie in der CLI `run.list` und `run.get` mit der `RunID`. Das Ergebnis enthält auch die Nutzungsdaten des Laufs und seiner untergeordneten Läufe.

## Lauf stoppen {#stop}

1. Wählen Sie im Trace **Lauf stoppen**. Für die CLI benötigen Sie die Berechtigung `manage`:

   ```bash
   printf '%s\n' '{"RunID":"<run-id>"}' | delino-gateway rpc run.stop --input -
   ```

2. Das Gateway stoppt den Lauf und alle seine untergeordneten Läufe. Es lehnt neue Anfragen mit dem Statuscode 401 ab, entfernt wartende Anfragen, bricht aktive Anfragen ab und widerruft die kurzlebigen Schlüssel der Läufe. Es sendet eine `run.stop`-Benachrichtigung an jede registrierte Runtime.
3. Vergewissern Sie sich, dass der Agentenprozess beendet wurde. Das Gateway kann dies nicht überprüfen.
4. Wählen Sie **Beendigung bestätigen** oder verwenden Sie `run.confirm`. Der Lauf zeigt dann **Beendigung bestätigt** an.

Einen gestoppten Lauf können Sie nicht erneut starten. Wenn `NotificationFailures` im Ergebnis einen Lauf enthält, ist dessen Webhook nicht registriert, und Sie müssen die Runtime selbst stoppen. Auch bei einer abgebrochenen Anfrage können Kosten entstehen. Siehe [Eine Anfrage mit ungewissen Kosten abrechnen](/de/guide/gateway/usage#settle).

## Nächste Schritte

- [Nutzung und Kosten](/de/guide/gateway/usage) zeigt, wie Sie die Kosten nach Lauf gruppieren.
- [Anfragen und Monitoring](/de/guide/gateway/monitoring) beschreibt die Webhooks.
- [Mit einem KI-Agenten betreiben](/de/guide/gateway/ai-agents) zeigt, wie ein Agent das Gateway selbst verwaltet.
