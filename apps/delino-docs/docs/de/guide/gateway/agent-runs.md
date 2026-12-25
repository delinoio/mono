# Agentenausführungen

Eine Ausführung fasst die Anfragen eines einzelnen Agentenlaufs zusammen. Sie können Limits für eine Ausführung festlegen, ihre Anfragen und Tool-Aufrufe in einem gemeinsamen Trace ansehen und sie zusammen mit ihren untergeordneten Ausführungen stoppen.

Das Gateway startet oder stoppt keine Agentenprozesse. Es steuert nur die Modellanfragen der Ausführung.

## Ausführung starten

Öffnen Sie in der Konsole **Agentenausführungen** und wählen Sie **+ Ausführung starten**. Mit der CLI:

```bash
run="$(printf '%s\n' '{"KeyID":"<virtual-key-id>","Requests":200,"MicroUSD":5000000}' |
  delino-gateway rpc run.start --input - --json)"
run_id="$(printf '%s\n' "$run" | jq -er '.ID')"
```

| Feld                             | Bedeutung                                                                                                                             |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| `KeyID`                          | Virtueller Schlüssel der Ausführung. Sie müssen den Schlüssel besitzen oder die Berechtigung `manage` haben.                          |
| `ParentID`                       | Die Ausführung, die diese Ausführung gestartet hat. Die Nutzung wird auch auf die Limits der übergeordneten Ausführungen angerechnet. |
| `Runtime`                        | Name eines registrierten [Webhooks](/de/guide/gateway/settings#webhooks), der beim Stoppen eine Benachrichtigung erhält.              |
| `Requests`, `Tokens`, `MicroUSD` | Limits der Ausführung. Der Wert null oder ein ausgelassenes Feld bedeutet, dass kein Limit gilt.                                      |

Sie benötigen die Berechtigung `use`.

## Anfragen im Rahmen der Ausführung senden

Senden Sie die Ausführungs-ID im Header `X-Delino-Gateway-Run` jeder Anfrage:

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H "X-Delino-Gateway-Run: $run_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

Eine Anfrage ohne diesen Header gehört nicht zur Ausführung. Damit ein Agent nur im Rahmen seiner Ausführung arbeiten kann, geben Sie ihm einen [kurzlebigen Schlüssel](/de/guide/gateway/virtual-keys#ephemeral) mit der `RunID`:

```bash
printf '%s\n' "{\"KeyID\":\"<virtual-key-id>\",\"RunID\":\"$run_id\",\"ExpiresAt\":\"2027-01-15T04:00:00Z\"}" |
  delino-gateway rpc key.derive --input - --json
```

Dieser Schlüssel funktioniert nur mit dem Header der zugehörigen Ausführung. Ohne den Header erhält die Anfrage den Statuscode 401.

## Tool-Aufrufe protokollieren

Das Gateway sieht die Tool-Aufrufe, die ein Modell vorschlägt, aber nicht deren Ausführung. Das Programm, das die Tools ausführt, kann das Ergebnis jedes Aufrufs melden:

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

- `RequestID` ist die `X-Request-ID` einer Anfrage innerhalb der Ausführung.
- `Outcome` ist `success`, `failed` oder `blocked`. Senden Sie bei `blocked` auch die Regel `Rule`, die den Aufruf blockiert hat.
- Sie können eine Aufruf-ID pro Anfrage nur einmal melden.
- Senden Sie keine Argumente oder Ergebnisse. Das Gateway hat dafür keine Felder.

## Trace ansehen

Wählen Sie unter **Agentenausführungen** eine Ausführung aus. Der Trace zeigt den Ausführungsbaum, den zeitlichen Verlauf der Anfragen, Versuche und Fallbacks sowie die gemeldeten Tool-Aufrufe. Verwenden Sie in der CLI `run.list` und `run.get` mit der `RunID`. Das Ergebnis enthält auch die Nutzungsdaten der Ausführung und ihrer untergeordneten Ausführungen.

## Ausführung stoppen {#stop}

1. Wählen Sie im Trace **Ausführung stoppen**. Für die CLI benötigen Sie die Berechtigung `manage`:

   ```bash
   printf '%s\n' '{"RunID":"<run-id>"}' | delino-gateway rpc run.stop --input -
   ```

2. Das Gateway stoppt die Ausführung und alle ihre untergeordneten Ausführungen. Es lehnt neue Anfragen mit dem Statuscode 401 ab, entfernt wartende Anfragen, bricht aktive Anfragen ab und widerruft die kurzlebigen Schlüssel der Ausführungen. Es sendet eine `run.stop`-Benachrichtigung an jede registrierte Laufzeitumgebung.
3. Vergewissern Sie sich, dass der Agentenprozess beendet wurde. Das Gateway kann dies nicht überprüfen.
4. Wählen Sie **Beendigung bestätigen** oder verwenden Sie `run.confirm`. Die Ausführung zeigt dann den Status **Beendigung bestätigt** an.

Sie können eine gestoppte Ausführung nicht erneut starten. Wenn `NotificationFailures` im Ergebnis eine Ausführung enthält, ist deren Webhook nicht registriert und Sie müssen die Laufzeitumgebung selbst stoppen. Auch bei einer abgebrochenen Anfrage können Kosten entstehen. Siehe [Eine Anfrage mit ungewissem Ausgang abrechnen](/de/guide/gateway/usage#settle).

## Nächste Schritte

- [Nutzung und Kosten](/de/guide/gateway/usage) gruppiert die Kosten nach Ausführung.
- [Anfragen und Überwachung](/de/guide/gateway/monitoring) beschreibt die Webhooks.
- [Mit einem KI-Agenten betreiben](/de/guide/gateway/ai-agents) lässt einen Agenten das Gateway selbst verwalten.
