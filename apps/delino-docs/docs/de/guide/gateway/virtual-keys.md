# Virtuelle Schlüssel

Ein virtueller Schlüssel ist das Token, mit dem eine Anwendung Inferenzanfragen sendet. Er gilt in einem Arbeitsbereich. Sie können ihn begrenzen, rotieren und widerrufen, ohne den Anbieterschlüssel zu ändern.

Um einen Schlüssel auszustellen, zu rotieren oder abzuleiten, benötigen Sie im Arbeitsbereich die Berechtigungen `manage` und `use`. Um einen Schlüssel zu ändern oder zu widerrufen, genügt `manage`.

## Schlüssel ausstellen

Öffnen Sie in der Konsole **Virtuelle Schlüssel** und wählen Sie **Virtuellen Schlüssel ausstellen**. Geben Sie einen Namen und bei Bedarf Limits ein und wählen Sie **Virtuellen Schlüssel ausstellen**.

Mit der CLI:

```bash
printf '%s\n' '{
  "Name": "checkout-service",
  "Models": ["<upstream-model>"],
  "MicroUSD": 50000000,
  "ExpiresAt": "2027-06-30T00:00:00Z"
}' | delino-gateway rpc key.issue --input - --json
```

Das Ergebnis enthält `KeyID`, `VersionID` und `Token`. Das Gateway speichert nur einen Hashwert des Tokens, kopieren Sie es daher jetzt. Es beginnt mit `dgv_`.

| Feld        | Bezeichnung in der Konsole                                  | Bedeutung                                                                                              |
| ----------- | ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `Name`      | **Name**                                                    | Ein Name, an dem Menschen den Schlüssel erkennen.                                                      |
| `Owner`     | **Dienstkonto-ID**                                          | Benutzer oder Dienstkonto, dem der Schlüssel gehört. Standardmäßig sind Sie das.                       |
| `ExpiresAt` | **Ablauf**                                                  | Ablaufzeitpunkt des Schlüssels im Format RFC 3339. Standardmäßig läuft er nicht ab.                    |
| `Models`    | **Modelle, kommagetrennt, oder [] für keine Berechtigung**  | Zulässige Modelle.                                                                                     |
| `Providers` | **Anbieter, kommagetrennt, oder [] für keine Berechtigung** | Zulässige Anbieter.                                                                                    |
| `Requests`  | **Anfrage-Obergrenze**                                      | Maximale Anzahl der Anfragen während der gesamten Lebensdauer des Schlüssels.                          |
| `Tokens`    | **Token-Obergrenze**                                        | Maximale Anzahl der Tokens während der gesamten Lebensdauer des Schlüssels.                            |
| `MicroUSD`  | **Budget in micro-USD**                                     | Maximale Kosten während der gesamten Lebensdauer des Schlüssels. 1 USD entspricht 1.000.000 Mikro-USD. |

- `Models` prüft die Modell-ID beim Anbieter, nicht den Namen des Alias. Steht der Aliasname in dieser Liste, kann der Schlüssel den Alias nicht verwenden.
- Wenn Sie `Models` oder `Providers` weglassen, fügt der Schlüssel keine Einschränkung hinzu. Eine leere Liste lässt nichts zu.
- Ein Limit von null bedeutet, dass es kein Limit gibt. Die Limits werden nie zurückgesetzt. Für ein tägliches, wöchentliches oder monatliches Budget verwenden Sie eine [Richtlinie](/de/guide/gateway/policies#budgets).

Ein Schlüssel funktioniert nur, solange sein Inhaber im Arbeitsbereich die Berechtigung `use` hat. Verlässt der Inhaber das Team, erhalten Anfragen mit diesem Schlüssel den Status 403. Verwenden Sie für Anwendungen ein [Dienstkonto](/de/guide/gateway/access#service-accounts) als Inhaber. Das Dienstkonto benötigt die Berechtigung `use`.

Um Ihre [eigenen Konten](/de/guide/gateway/account-pools) zu nutzen, stellen Sie den Schlüssel selbst aus und rotieren Sie ihn selbst. Hat eine andere Person den Schlüssel für Sie ausgestellt, rotiert oder abgeleitet, kann er sie nicht nutzen.

## Schlüssel ändern

Wählen Sie in der Zeile des Schlüssels **Bearbeiten**. Über die CLI senden Sie die `KeyID` und die zu ändernden Felder:

```bash
printf '%s\n' '{"KeyID":"<key-id>","MicroUSD":80000000}' |
  delino-gateway rpc key.update --input -
```

Weggelassene Felder behalten ihren Wert. Die neuen Werte gelten ab der nächsten Anfrage. Widerrufene, abgelaufene oder kurzlebige Schlüssel können Sie nicht ändern.

Um Ratenlimits, Zugriffsregeln und Inhaltsregeln für einen einzelnen Schlüssel festzulegen, erstellen Sie eine [Schlüsselrichtlinie](/de/guide/gateway/policies).

## Schlüssel rotieren {#rotate}

Eine Rotation erstellt ein neues Token für denselben Schlüssel. Die Schlüssel-ID, die Limits und die erfasste Nutzung bleiben erhalten.

1. Wählen Sie in der Zeile des Schlüssels **Rotieren**. Geben Sie eine Überschneidungsdauer in Sekunden ein, während der auch das alte Token noch funktioniert. Mit der CLI:

   ```bash
   printf '%s\n' '{"KeyID":"<key-id>","OverlapSeconds":3600}' |
     delino-gateway rpc key.rotate --input - --json
   ```

2. Kopieren Sie das neue Token in die Anwendung.
3. Prüfen Sie unter **Virtuelle Schlüssel** oder mit `key.list`, ob für die neue Version ein Zeitstempel für `LastUsed` vorliegt.

**Warnung:** Ohne Überschneidung wird das alte Token sofort ungültig.

Um eine Überschneidung vorzeitig zu beenden, widerrufen Sie nur die alte Version:

```bash
printf '%s\n' '{"KeyID":"<key-id>","VersionID":"<old-version-id>"}' |
  delino-gateway rpc key.revoke --input -
```

### Rotation planen {#schedule}

Das Gateway kann einen Schlüssel zu einem bestimmten Zeitpunkt rotieren und das neue Token in einen Secret-Store schreiben. Der Betreiber registriert das Ziel in der [Einstellung `SECRET_STORES`](/de/guide/gateway/settings#secret-stores) mit dem Verwendungszweck `delivery`.

Wählen Sie in der Konsole in der Zeile des Schlüssels **Prüfen** und dann **Rotation planen**. Mit der CLI:

```bash
printf '%s\n' '{
  "KeyID": "<key-id>",
  "At": "2027-01-15T03:00:00Z",
  "Destination": "<store-ref>",
  "OverlapSeconds": 86400
}' | delino-gateway rpc key.schedule --input -
```

`key.list` zeigt den Status der Rotation an:

| Status        | Bedeutung                                                                                                                 |
| ------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `scheduled`   | Der geplante Zeitpunkt ist noch nicht erreicht.                                                                           |
| `unconfirmed` | Das Gateway hat die Übermittlung gestartet, aber noch keine Bestätigung erhalten. Das neue Token funktioniert nicht.      |
| `delivered`   | Der Secret-Store hat das neue Token bestätigt. Es ist aktiv und die Überschneidungsdauer für das alte Token hat begonnen. |
| `failed`      | Die Übermittlung ist fehlgeschlagen. Das alte Token funktioniert weiterhin, das neue nicht.                               |
| `cancelled`   | Jemand hat die Rotation abgebrochen oder der Schlüssel war nicht mehr aktiv.                                              |

Das Gateway sendet dasselbe Token nie ein zweites Mal. Beheben Sie bei `failed` das Problem mit dem Secret-Store und planen Sie eine neue Rotation. Bleibt der Status auf `unconfirmed`, brechen Sie die Rotation zunächst mit **Rotation abbrechen** oder `key.cancel` ab. Der Wert im Secret-Store ist dann ungültig, rotieren Sie daher den Schlüssel und speichern Sie das neue Token.

## Schlüssel widerrufen

Wählen Sie in der Zeile des Schlüssels **Widerrufen**. Mit der CLI:

```bash
printf '%s\n' '{"KeyID":"<key-id>"}' | delino-gateway rpc key.revoke --input -
```

Alle Tokens und kurzlebigen Schlüssel des Schlüssels funktionieren sofort nicht mehr und erhalten den Status 401. Ein Widerruf lässt sich nicht rückgängig machen. Der Schlüssel bleibt in der Liste und seine Nutzungsdaten bleiben verfügbar.

## Kurzlebige Schlüssel {#ephemeral}

Ein kurzlebiger Schlüssel ist einem virtuellen Schlüssel untergeordnet. Geben Sie ihn einer kurzen Aufgabe anstelle des übergeordneten Schlüssels. Sein Token beginnt mit `dge_`.

Wählen Sie in der Konsole in der Zeile des Schlüssels **Prüfen** und dann **Kurzlebigen Schlüssel ausstellen**. Mit der CLI:

```bash
printf '%s\n' '{
  "KeyID": "<parent-key-id>",
  "ExpiresAt": "2027-01-15T04:00:00Z",
  "Requests": 100
}' | delino-gateway rpc key.derive --input - --json
```

- `ExpiresAt` ist erforderlich und darf nicht nach dem Ablaufzeitpunkt des übergeordneten Schlüssels liegen.
- Der untergeordnete Schlüssel darf nicht mehr Modelle oder Anbieter zulassen als der übergeordnete Schlüssel.
- Die Nutzung des untergeordneten Schlüssels wird auch auf die Limits des übergeordneten Schlüssels angerechnet.
- Mit einer `RunID` funktioniert der Schlüssel nur für einen einzigen [Agentenlauf](/de/guide/gateway/agent-runs).
- Sie können einen kurzlebigen Schlüssel weder ändern noch rotieren oder weitere Schlüssel davon ableiten. Sie können ihn widerrufen.

## Nächste Schritte

- [Eine Anwendung verbinden](/de/guide/gateway/applications) zeigt, wo Sie das Token eintragen.
- [Richtlinien und Budgets](/de/guide/gateway/policies) erklärt, wie Sie Ratenlimits und Budgets hinzufügen.
