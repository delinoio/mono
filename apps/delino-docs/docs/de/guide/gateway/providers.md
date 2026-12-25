# Anbieter und Schlüssel

Ein Anbieter ist ein vorgelagerter API-Endpunkt. Ein Anbieterschlüssel ist der Zugangsschlüssel für Ihr Konto bei diesem Anbieter. Anwendungen erhalten niemals einen Anbieterschlüssel.

Um Anbieter und Anbieterschlüssel zu ändern, benötigen Sie die Berechtigung `manage_keys` im Arbeitsbereich. Die [Rollen Inhaber und Administrator](/de/guide/gateway/access#roles) verfügen darüber.

**Warnung:** Ein Aufruf bei einem echten Anbieter kann Kosten bei diesem Anbieter verursachen. Legen Sie [Limits](/de/guide/gateway/policies) fest, bevor Sie Anfragen von Anwendungen an ihn weiterleiten.

## Anbieter in der Konsole hinzufügen

1. Öffnen Sie **Anbieter** und wählen Sie die Registerkarte **Vorlagenkatalog**.
2. Suchen Sie nach dem Anbieter. Bei einem Anbieter mit Standardwerten für die Einrichtung werden die Basis-URL und die Option **Vorlage verwenden** angezeigt. Wählen Sie bei den anderen Einträgen **Manuell einrichten**.
3. Prüfen Sie die Werte und ändern Sie sie bei Bedarf:

   | Feld                                           | Bedeutung                                                                                                                                          |
   | ---------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
   | **Name**                                       | Der Name, den Routen verwenden. Er darf kein `/` enthalten.                                                                                        |
   | **Basis-URL**                                  | Der API-Ursprung ohne den Operationspfad. Zum Beispiel `https://api.openai.com`.                                                                   |
   | **Selbst gehosteter Anbieter**                 | Kennzeichnet den Anbieter als lokal. Nur [rein lokale Aliase](/de/guide/gateway/routing#local-only) und Richtlinien verwenden diese Kennzeichnung. |
   | **Anbieterschlüssel erforderlich**             | Lehnt Routen ohne Anbieterschlüssel ab.                                                                                                            |
   | **Zulässige API-Pfade, durch Kommas getrennt** | Die Operationen, die das Gateway an diesen Anbieter senden darf.                                                                                   |

4. Wählen Sie **Anbieter hinzufügen**.

Eine Vorlage enthält lediglich Vorschläge für die Werte. Sie bestätigt nicht, dass Ihr Konto die API nutzen kann. Die Preise liefert der [Modellkatalog](#models).

Eine Vorlage der Art `subscription` ist für einen Tarif mit fester Gebühr gedacht. Lesen Sie für einen solchen Tarif zuerst die Regeln des Anbieters und folgen Sie dann [Pools aus eigenen Konten](/de/guide/gateway/account-pools). Diese Vorlagen setzen eine neuere Version als 0.3.0 voraus.

Über die Konsole können Sie nur Anbieter mit einem neuen Namen hinzufügen. Wenn der Name bereits vorhanden ist, wird `That provider already exists. Choose a new name.` angezeigt. Verwenden Sie die CLI, um einen Anbieter zu ändern.

## Anbieter über die CLI hinzufügen

1. Suchen Sie die Standardwerte für die Einrichtung:

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, Kind, BaseURL, RequiresKey, Operations, Auth, SessionHeader, ForwardUserAgent, KeyURL}'
   ```

   Wenn `Auth`, `SessionHeader` oder `ForwardUserAgent` einen Wert hat, übernehmen Sie ihn ebenfalls. `KeyURL` ist die Seite, auf der Sie einen Schlüssel erstellen.

2. Registrieren Sie den Anbieter:

   ```bash
   printf '%s\n' '{
     "Name": "openai",
     "BaseURL": "https://api.openai.com",
     "RequiresKey": true,
     "Operations": ["/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/models"],
     "CreateOnly": true
   }' | delino-gateway rpc provider.set --input -
   ```

`provider.set` ersetzt die gesamte Anbieterkonfiguration. Mit `"CreateOnly": true` lehnt der Befehl bereits vorhandene Namen ab. Wenn Sie einen Anbieter ändern, lassen Sie `CreateOnly` weg und senden Sie alle Felder erneut. Sie können die `BaseURL` nicht ändern, solange der Anbieter einen Anbieterschlüssel hat. Widerrufen Sie zuerst seine Schlüssel oder fügen Sie einen Anbieter mit einem neuen Namen hinzu.

### Anbieterfelder {#fields}

| Feld               | Standardwert                | Bedeutung                                                                                                                                       |
| ------------------ | --------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| `Name`             | Erforderlich                | Name mit bis zu 512 Byte, ohne `/`.                                                                                                             |
| `BaseURL`          | Erforderlich                | HTTPS-Ursprung mit optionalem Pfadpräfix. Er darf keinen Benutzernamen, keine Abfrage und kein Fragment enthalten.                              |
| `RequiresKey`      | `false`                     | Routen ohne Anbieterschlüssel ablehnen.                                                                                                         |
| `Operations`       | Nur Chatvervollständigungen | Zulässige [Operationspfade](/de/guide/gateway/inference-api#operations). Ohne dieses Feld funktioniert nur `/v1/chat/completions`.              |
| `Local`            | `false`                     | Anfragen bleiben auf Ihren eigenen Systemen. Aktivieren Sie diese Option erst, nachdem Sie geprüft haben, wo der Anbieter Anfragen verarbeitet. |
| `Limits`           | Keine                       | [Limits](/de/guide/gateway/policies#limits) für alle Anfragen des Arbeitsbereichs an diesen Anbieter.                                           |
| `Auth`             | Header der nativen API      | `bearer` sendet den Schlüssel bei jeder Operation als Bearer-Token.                                                                             |
| `SessionHeader`    | Keine                       | `x-opencode-session` sendet ein Pseudonym der [Sitzung](/de/guide/gateway/routing#sessions). OpenCode Go benötigt es.                           |
| `ForwardUserAgent` | `false`                     | Sendet den `User-Agent` des Clients an den Anbieter.                                                                                            |
| `Mock`             | `false`                     | Einen [Mock-Anbieter](#mock) erstellen. Er hat keine `BaseURL` und keinen Schlüssel.                                                            |
| `Steps`            | Keine                       | Vordefinierte Antworten eines Mock-Anbieters.                                                                                                   |

Unverschlüsseltes HTTP funktioniert nur für `localhost` und Loopback-IP-Adressen, etwa für Ollama, LM Studio oder vLLM auf dem Gateway-Host. In einem Container verweist eine Loopback-Adresse auf den Container selbst.

Schreiben Sie Gemini-Operationen mit dem wörtlichen Text `{model}`, zum Beispiel `/v1beta/models/{model}:generateContent`.

Das Gateway sendet den Anbieterschlüssel im Header der nativen API: `X-Api-Key` für `/v1/messages`, `X-Goog-Api-Key` für die Gemini-Pfade und `Authorization: Bearer` für alle anderen Pfade. Mit `"Auth": "bearer"` verwendet es `Authorization: Bearer` für alle Pfade. Andere Authentifizierungsverfahren wie signierte Anfragen werden nicht unterstützt.

## Anbieterschlüssel hinzufügen {#keys}

Öffnen Sie in der Konsole **Anbieterschlüssel** und wählen Sie **+ Anbieterschlüssel speichern**. Geben Sie den Anbieternamen, einen Schlüsselnamen und das Geheimnis ein und wählen Sie **Anbieterschlüssel speichern**.

Übergeben Sie das Geheimnis bei Verwendung der CLI über die Standardeingabe:

```bash
read -rs -p 'Provider key: ' secret
printf '%s' "$secret" |
  jq -Rs '{Name: "service", Provider: "openai", Secret: .}' |
  delino-gateway rpc credential.set --input -
unset secret
```

Das Gateway verschlüsselt das Geheimnis mit dem Installationsschlüssel. Kein Befehl und keine Seite zeigt es erneut an.

### Anbieterschlüssel einschränken {#restrict}

| Feld         | Bedeutung                                                                                                                                                                                          |
| ------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Account`    | Ein Name für das Konto beim Anbieter. Schlüssel mit demselben `Account` zählen in der Nutzungsstatistik als ein Konto. Sie können den Namen später nicht mehr ändern.                              |
| `QuotaGroup` | Ein Name für Schlüssel, die sich ein Kontingent beim Anbieter teilen.                                                                                                                              |
| `Users`      | IDs der Benutzer und Dienstkonten, deren virtuelle Schlüssel diesen Schlüssel verwenden dürfen.                                                                                                    |
| `Keys`       | IDs der virtuellen Schlüssel, die diesen Schlüssel verwenden dürfen.                                                                                                                               |
| `Models`     | Modelle beim Anbieter, die mit diesem Schlüssel aufgerufen werden dürfen.                                                                                                                          |
| `Limits`     | [Limits](/de/guide/gateway/policies#limits) für diesen Schlüssel.                                                                                                                                  |
| `OwnAccount` | `true` erklärt, dass das Konto Ihnen gehört. Danach können nur Ihre eigenen virtuellen Schlüssel diesen Schlüssel nutzen. Siehe [Pools aus eigenen Konten](/de/guide/gateway/account-pools#rules). |
| `Endpoints`  | Weitere Anbieter auf demselben Host, die diesen Schlüssel akzeptieren, zum Beispiel für ein anderes API-Format. Sie teilen sich ein Kontingent.                                                    |

Wenn Sie eine Liste weglassen, gelten dadurch keine zusätzlichen Einschränkungen. Eine leere Liste lässt nichts zu.

### Geheimnisspeicher verwenden {#secret-reference}

Das Gateway kann einen Anbieterschlüssel aus Vault, Infisical, AWS Secrets Manager, Google Secret Manager oder Azure Key Vault lesen. Der Betreiber registriert das Geheimnis in der [Einstellung `SECRET_STORES`](/de/guide/gateway/settings#secret-stores). Senden Sie anschließend den Referenznamen anstelle des Geheimnisses:

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

Das Gateway liest den Speicher bei jeder Anfrage aus. Wenn der Speicher nicht antwortet, verwendet das Gateway keinen alten Wert. Es überspringt die Routen dieses Schlüssels für 30 Sekunden und versucht eine andere Route, sofern der Alias über eine solche verfügt.

### Anbieterschlüssel rotieren {#rotate}

1. Erstellen Sie beim Anbieter einen neuen Schlüssel.
2. Speichern Sie ihn unter demselben Namen und für denselben Anbieter. Wählen Sie in der Konsole in der Zeile des Schlüssels **Rotieren**. Die Einschränkungen bleiben erhalten und neue Anfragen verwenden sofort das neue Geheimnis.
3. Widerrufen Sie den alten Schlüssel beim Anbieter.

### Anbieterschlüssel widerrufen {#revoke}

Wählen Sie in der Konsole **Widerrufen**. Über die CLI:

```bash
printf '%s\n' '{"Name":"service"}' |
  delino-gateway rpc credential.revoke --input -
```

**Warnung:** Dieser Befehl entfernt auch alle Routen, die den Schlüssel verwenden. Ein Alias ohne weitere Route wird gelöscht. Wenn Sie später einen Schlüssel mit demselben Namen speichern, müssen Sie die Routen erneut binden.

## Modellkatalog und Preise {#models}

Der Katalog eines Arbeitsbereichs enthält die Kontextgröße, die Preise, die Funktionen und das Außerbetriebnahmedatum der Modelle. Das Gateway verwendet diese Werte für Routen, bei denen sie nicht angegeben sind.

Für jeden Wert verwendet das Gateway die erste dieser Quellen, die ihn enthält:

1. **Ihr Wert:** Sie legen ihn in der Konsole oder mit `model.set` fest.
2. **Der Anbieter:** Das Gateway liest die Modellliste des Anbieters einmal täglich und außerdem kurz nachdem Sie einen neuen Anbieterschlüssel gespeichert haben. Die `Operations` des Anbieters müssen `/v1/models` enthalten.
3. **models.dev:** Der öffentliche Katalog von [models.dev](https://models.dev) enthält Preise, Kontextgrößen und Funktionen. Das Gateway verwendet ihn für einen Anbieter, dessen Basis-URL mit der einer Vorlage übereinstimmt.

Das Gateway lädt den Katalog von models.dev höchstens einmal täglich herunter. Die Anfrage enthält keine Daten über Ihre Installation. Ohne Internetzugang verwendet das Gateway die Kopie in seinem Release. Mit der [Einstellung `MODELS_DEV_URL`](/de/guide/gateway/settings) können Sie einen Spiegelserver wählen oder das Herunterladen abschalten. Die täglichen Aktualisierungen setzen eine neuere Version als 0.3.0 voraus.

Um die Modellliste eines Anbieters sofort abzurufen, öffnen Sie **Modelle** und wählen Sie **Modelle synchronisieren** oder verwenden Sie die CLI:

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- Die Synchronisierung ruft `<BaseURL>/v1/models` mit einem Bearer-Token ab und erwartet eine Liste im OpenAI-Format. Mit den nativen Modelllisten von Anthropic und Gemini funktioniert sie nicht.
- Die meisten Anbieter geben nur Modell-IDs zurück. OpenRouter liefert zusätzlich Preise, Kontextgrößen und Funktionen. Ist ein Anbieter in models.dev enthalten, ergänzt das Gateway diese Werte. Bei den anderen Anbietern fügen Sie sie dem Modell oder der Route hinzu.
- Wenn eine von Ihnen gestartete Synchronisierung fehlschlägt, kennzeichnet das Gateway alle Modelle dieses Anbieters als veraltet und lehnt Routen zu ihnen mit der Begründung `stale_model` ab. Beheben Sie das Problem und synchronisieren Sie erneut. Modelle, die nicht im Katalog enthalten sind, sind davon nicht betroffen. Schlägt die tägliche Synchronisierung fehl, bleibt die letzte Liste in Gebrauch.
- Die tägliche Synchronisierung verwendet nie einen gemeinsam genutzten Anbieterschlüssel mit einer Einschränkung durch `Users` oder `Keys`. Hat ein Anbieter nur solche Schlüssel, starten Sie die Synchronisierung selbst.

Um Werte hinzuzufügen oder zu korrigieren, wählen Sie **+ Modell aktualisieren** oder verwenden Sie die CLI. Preise werden in USD pro Token als Dezimalzahlen in Zeichenketten angegeben. Beispielsweise entsprechen 2,50 USD pro Million Token dem Wert `0.0000025`.

```bash
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "InputUSD": "<usd-per-input-token>",
  "OutputUSD": "<usd-per-output-token>",
  "Context": 128000,
  "Features": ["streaming", "tools", "structured_outputs"]
}' | delino-gateway rpc model.set --input -
```

Sie können auch `CachedUSD`, `CacheWriteUSD` und [`Tiers`](/de/guide/gateway/routing#price-tiers) festlegen. Wenn Sie `InputUSD` festlegen, legen Sie auch die Cachepreise fest, da die Cachepreise der anderen Quellen dann nicht mehr gelten. Ein von Ihnen festgelegter Wert bleibt erhalten, wenn eine spätere Synchronisierung einen anderen Wert liefert. Um zum Wert der nächsten Quelle zurückzukehren, geben Sie das Feld in `Clear` an:

```bash
printf '%s\n' '{"Provider":"openai","ID":"<upstream-model>","Clear":["InputUSD"]}' |
  delino-gateway rpc model.set --input -
```

`model.list` zeigt in `Fields` die Quelle jedes Werts und in `Hidden` die nicht verwendeten Werte an. Dieses Verhalten setzt eine neuere Version als 0.3.0 voraus.

### Große Preisänderungen prüfen {#price-review}

Eine Synchronisierung übernimmt den ersten Preis eines Modells und kleine Preisänderungen sofort. Eine Änderung wartet auf Ihre Entscheidung, wenn sie einen Preis auf null setzt, auf mehr als das Vierfache erhöht oder auf weniger als ein Viertel senkt. Bis dahin gilt der aktuelle Preis weiter.

Öffnen Sie in der Konsole **Modelle**. Wartet eine Änderung, zeigt die Tabelle **Price changes to review** den aktuellen und den neuen Preis für eine Million Token. Vergleichen Sie den neuen Preis mit der Preisseite des Anbieters und wählen Sie **Accept** oder **Keep current**.

Mit der CLI:

```bash
delino-gateway rpc model.review --json |
  jq '.[] | {Provider, Model, Current, Proposed, Source, Proposal}'
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "Proposal": "<proposal>",
  "Decision": "accept"
}' | delino-gateway rpc model.resolve --input -
```

- Bei der Entscheidung `keep` fragt das Gateway erst wieder, wenn sich der neue Preis ändert.
- Hat sich der neue Preis geändert, nachdem Sie ihn gelesen haben, schlägt der Befehl mit dem Code `already_exists` fehl. Lesen Sie die Liste erneut.
- Ein Preis, den Sie selbst festlegen, gilt sofort und beendet die Prüfung.

### Preise von null {#zero-prices}

Das Gateway kennzeichnet eine Route nie als kostenlos, weil ein Preis im Katalog null ist.

- Bei einer Vorlage der Art `subscription` ist ein Nullpreis von models.dev ein bekannter Preis. Die Anfragen funktionieren und zählen für die Token- und Anfragelimits, aber nicht für ein Budget.
- Bei einer Vorlage der Art `metered` kann ein erster Nullpreis von models.dev auch bedeuten, dass der Preis fehlt. Der Preis bleibt dann unbekannt und das Gateway lehnt die Route ab. Ist das Modell kostenlos, setzen Sie `Free` in der Route.

### Außerbetriebnahme von Modellen {#retirement}

Für ein Modell können ein Außerbetriebnahmedatum und ein Ersatzmodell angegeben sein. Ab diesem Datum lehnt das Gateway das Modell mit der Begründung `retired_model` ab.

Öffnen Sie die Registerkarte **Bevorstehende Außerbetriebnahmen** oder verwenden Sie `model.retirements` mit `{"Days":90}`. Das Ergebnis zeigt für jedes Modell die Aliase, die es verwenden, die Schlüssel, mit denen es aufgerufen werden kann, und die Anfragen der letzten 30 Tage. Eine [Alarmregel](/de/guide/gateway/monitoring#alerts) kann vor diesem Datum einen Webhook senden.

## Mock-Anbieter verwenden {#mock}

Ein Mock-Anbieter gibt vordefinierte Antworten zurück. Verwenden Sie ihn für Tests, für Demonstrationen und zum Prüfen des Fallback-Verhaltens.

Ohne Schritte gibt er eine Chatvervollständigung mit dem Inhalt `Mock` oder denselben Inhalt als Stream zurück. Für die Formate von Anthropic und Gemini geben Sie einen Antworttext im jeweiligen Format an.

Dieser Anbieter schlägt einmal fehl und ist danach erfolgreich:

```bash
printf '%s\n' '{
  "Name": "flaky",
  "Mock": true,
  "Steps": [
    {"Status": 503},
    {"Status": 200, "Body": "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"Hello!\"}}]}"}
  ]
}' | delino-gateway rpc provider.set --input -
```

Jede Anfrage verwendet den nächsten Schritt. Nach dem letzten Schritt wiederholt der Anbieter diesen. Wenn Sie den Anbieter erneut speichern, beginnt er wieder mit dem ersten Schritt.

| Schrittfeld   | Bedeutung                                                                                                  |
| ------------- | ---------------------------------------------------------------------------------------------------------- |
| `Status`      | HTTP-Status von 200 bis 599. Der Standardwert ist 200.                                                     |
| `Body`        | Antworttext.                                                                                               |
| `ContentType` | Der Standardwert ist `application/json`.                                                                   |
| `Chunks`      | Liste unverarbeiteter Server-Sent Events für einen Stream. Jeder Abschnitt muss mit einer Leerzeile enden. |
| `Delay`       | Zeit bis zur Antwort in Nanosekunden.                                                                      |
| `Ambiguous`   | Simuliert eine Verbindung, die nach der Anfrage abbricht. Das Ergebnis ist `uncertain`.                    |

Ein Alias kann nicht gleichzeitig Mock-Routen und echte Routen haben.

## Anbieter löschen

Ein Anbieter mit einer Route oder einem Anbieterschlüssel kann nicht gelöscht werden. Löschen Sie seine Aliase oder Routen, widerrufen Sie seine Schlüssel und löschen Sie ihn anschließend unter **Anbieter** oder mit `provider.delete` und `{"Name":"<provider>"}`.

## Nächste Schritte

- Unter [Aliase und Routing](/de/guide/gateway/routing) erfahren Sie, wie Sie den Anbieter für Anwendungen verfügbar machen.
- Unter [Pools aus eigenen Konten](/de/guide/gateway/account-pools) erfahren Sie, wie Sie mehrere Abonnements mit einem Befehl verbinden.
