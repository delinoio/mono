# Einstellungsreferenz

Der Server liest seine Einstellungen beim Start aus Umgebungsvariablen. Verwenden Sie für alle Prozesse einer Installation dieselben Werte und starten Sie die Prozesse nach einer Änderung neu. Die Variablen des Befehlszeilentools finden Sie in der [Befehlsreferenz](/de/guide/gateway/cli).

Die Einstellungen eines Arbeitsbereichs, etwa Aliasse und Budgets, sind keine Umgebungsvariablen. Siehe [Arbeitsbereichskonfiguration](/de/guide/gateway/configuration).

## Server

| Variable                                       | Standardwert                  | Bedeutung                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| ---------------------------------------------- | ----------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`                                 | Erforderlich                  | PostgreSQL-Verbindungs-URL. Fügen Sie bei einem Remoteserver `sslmode=verify-full` hinzu.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `MASTER_KEY`                                   | Erforderlich                  | [Installationsschlüssel](/de/guide/gateway/installation#master-key): 32 zufällige Bytes in Base64.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `ADDR`                                         | `127.0.0.1:8080`              | Adresse, an der der Server auf Verbindungen wartet. Das Container-Image setzt sie auf `:8080`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `TRUSTED_PROXY`                                | `false`                       | Verwendet für das Limit bei Passwortversuchen die letzte IP-Adresse im letzten `X-Forwarded-For`-Header. Setzen Sie die Einstellung nur hinter einem [vertrauenswürdigen Proxy](/de/guide/gateway/deployment#tls) auf `true`.                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `PUBLIC_ORIGIN`                                | Keine                         | Optionaler Ursprung, unter dem Clients das Gateway erreichen, beispielsweise `https://gateway.example.org`. Die Links `polling_url`, `urls` und `unsigned_urls` in Antworten für verwaltete [Videos](/de/guide/gateway/inference-api#operations) beginnen mit diesem Ursprung. Standardmäßig ist die Variable nicht gesetzt. Dann sind die Links Pfade relativ zur Wurzel, etwa `/api/v1/videos/<id>`. Verwenden Sie HTTPS. HTTP ist nur für `localhost` oder eine Loopback-Adresse zulässig. Der Ursprung darf keine Benutzerinformationen, keinen Pfad, keine Abfrage und kein Fragment enthalten. Bei einem ungültigen Wert startet der Server nicht. Erfordert eine Version nach 0.7.2. |
| `REQUEST_TTL`                                  | `720h`                        | Aufbewahrungsdauer für Anfragedetails und Lauf-Traces.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `USAGE_TTL`                                    | `8760h`                       | Aufbewahrungsdauer für Nutzungsdatensätze, Abrechnungen und Budgetwarnungen.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `AUDIT_TTL`                                    | `8760h`                       | Aufbewahrungsdauer für das Audit-Protokoll.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `IDEMPOTENCY_TTL`                              | `24h`                         | Aufbewahrungsdauer eines [`Idempotency-Key`](/de/guide/gateway/inference-api#idempotency) nach Abschluss der Anfrage.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`                | Aus                           | [Anmeldung mit OpenID Connect](/de/guide/gateway/access#oidc). Setzen Sie beide Variablen. Der Aussteller muss HTTPS verwenden und beim Start erreichbar sein.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `SECRET_STORES`                                | Keine                         | JSON-Array mit [Secret-Stores](#secret-stores).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `WEBHOOKS`                                     | Keine                         | JSON-Array mit [Webhook-Zielen](#webhooks).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `STOP_ATTEMPTS`                                | `1`                           | Anzahl der Zustellversuche für die Stoppbenachrichtigung eines [Agentenlaufs](/de/guide/gateway/agent-runs#stop), von 1 bis 20.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `OPENAI_BILLING`                               | Keine                         | JSON-Array für den [Import von OpenAI-Kosten](/de/guide/gateway/usage#openai-billing).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `MODELS_DEV_URL`                               | `https://models.dev/api.json` | Quelle des täglich aktualisierten [Modellkatalogs](/de/guide/gateway/providers#models). Geben Sie die HTTPS-URL eines Spiegelservers an oder `off`, um das Herunterladen abzuschalten.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `HYBRID`, `HYBRID_TOKEN`, `HYBRID_SIGNING_KEY` | Aus                           | Verbindung zu [Gateway Cloud](/de/guide/gateway/cloud#hybrid). Setzen Sie alle drei Variablen.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |

Die Aufbewahrungsdauer wird als Go-Zeitdauer mit den Einheiten `h`, `m` und `s` angegeben, etwa `720h`. Tage werden nicht unterstützt. Das Gateway bewahrt aktive und noch nicht abgerechnete Anfragen über diese Zeiträume hinaus auf.

`bootstrap` verwendet nur `DATABASE_URL` und `MASTER_KEY`.

## Telemetrie {#telemetry}

| Variable                             | Bedeutung                                                       |
| ------------------------------------ | --------------------------------------------------------------- |
| `OTEL_EXPORTER_OTLP_ENDPOINT`        | Basis-URL eines OTLP/HTTP-Collectors.                           |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | Vollständige URL für Traces. Sie hat Vorrang vor der Basis-URL. |

Das Gateway exportiert ausschließlich Traces und nur dann, wenn eine dieser Variablen gesetzt ist. Die URL darf weder einen Benutzernamen noch einen Abfrageteil oder ein Fragment enthalten. Rufen Sie Metriken über [`/metrics`](/de/guide/gateway/monitoring#metrics) ab.

## Secret-Stores {#secret-stores}

`SECRET_STORES` registriert Secrets, die das Gateway lesen oder schreiben kann. Die Verwaltungs-API akzeptiert nur den Namen eines Eintrags, niemals eine Adresse oder einen Pfad.

```json
[
  {
    "Workspace": "<workspace-id>",
    "Ref": "team-inference",
    "Purpose": "provider",
    "Origin": "https://api.openai.com",
    "Backend": "vault",
    "Endpoint": "https://vault.example.org",
    "Mount": "kv",
    "Secret": "team/inference",
    "Field": "value",
    "TokenEnv": "VAULT_TOKEN_INFERENCE"
  }
]
```

| Feld        | Bedeutung                                                                                                                                                                                                                |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `Workspace` | ID des Arbeitsbereichs, der den Eintrag verwenden kann.                                                                                                                                                                  |
| `Ref`       | Name des Eintrags. Er ist innerhalb des Arbeitsbereichs eindeutig.                                                                                                                                                       |
| `Purpose`   | `provider`: Das Gateway liest einen [Anbieterschlüssel](/de/guide/gateway/providers#secret-reference). `delivery`: Das Gateway schreibt einen [rotierten virtuellen Schlüssel](/de/guide/gateway/virtual-keys#schedule). |
| `Origin`    | Erforderlich für `provider`: der Anbieter-Ursprung, der den Schlüssel empfangen darf, zum Beispiel `https://api.openai.com`. Siehe [Genehmigte Ursprünge](#secret-origin).                                               |
| `Backend`   | `vault`, `infisical`, `aws`, `google` oder `azure`.                                                                                                                                                                      |
| `Secret`    | Name oder Pfad des Secrets im Secret-Store.                                                                                                                                                                              |
| `TokenEnv`  | Name der Umgebungsvariablen, die das Token für den Secret-Store enthält. Diese Angabe ist nur bei `aws` optional, wo es sich um das Sitzungstoken handelt.                                                               |

| Backend     | Zusätzliche Felder                                                                                                                        |
| ----------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| `vault`     | `Endpoint` (HTTPS-Ursprung), `Mount` einer KV-Engine der Version 2 und `Field`. Ein Schreibvorgang ersetzt den gesamten Inhalt des Pfads. |
| `infisical` | `Endpoint` (HTTPS-Ursprung), `Project`, `Environment` und optional `Path`, der mit `/` beginnt.                                           |
| `aws`       | `Region` sowie die Variablennamen `AccessKeyEnv` und `SecretKeyEnv`.                                                                      |
| `google`    | `Project`.                                                                                                                                |
| `azure`     | `Vault`, der Name des Key Vault.                                                                                                          |

- Das Gateway verwendet das Token unverändert und erneuert es nicht. Ist das Token nur kurz gültig, muss ein anderer Prozess ein neues bereitstellen und das Gateway neu starten.
- Verwenden Sie für `provider` eine Identität mit ausschließlich Leserechten und für `delivery` eine andere Identität mit ausschließlich Schreibrechten.
- Ein einziger fehlerhafter Eintrag macht alle Einträge unbrauchbar. Der Server startet trotzdem, aber jede Verwendung einer Referenz schlägt fehl.

### Genehmigte Ursprünge {#secret-origin}

Ein `provider`-Eintrag nennt den einen Anbieter-Ursprung, der seinen Schlüssel empfangen darf. Setzen Sie `Origin` auf Schema, Host und gegebenenfalls Port der Basis-URL des Anbieters, ohne Pfad. Für die Basis-URL `https://api.openai.com/v1` lautet der Ursprung `https://api.openai.com`. Geben Sie den Port nur an, wenn die Basis-URL ihn enthält. Unverschlüsseltes HTTP ist nur für `localhost` oder eine Loopback-Adresse gültig.

Sie können die Referenz nur für einen Anbieter mit diesem Ursprung verwenden. Das Gateway prüft den Ursprung, wenn Sie den Schlüssel speichern, und erneut, bevor es den Secret-Store liest. Ein `delivery`-Eintrag verwendet `Origin` nicht.

Wenn Sie von einer Version ohne `Origin` aktualisieren, ergänzen Sie das Feld in jedem `provider`-Eintrag und starten Sie das Gateway neu. Bis dahin liest das Gateway das Secret nicht. Sie müssen den Schlüssel nicht erneut speichern.

## Webhook-Ziele {#webhooks}

`WEBHOOKS` registriert die Ziele für [Warnmeldungen](/de/guide/gateway/monitoring#alerts) und Stoppbenachrichtigungen für [Agentenläufe](/de/guide/gateway/agent-runs).

```json
[
  {
    "Workspace": "<workspace-id>",
    "Name": "ops",
    "URL": "https://hooks.example.org/gateway",
    "Secret": "<at-least-32-characters>"
  }
]
```

- `URL` muss HTTPS verwenden. `Name` ist innerhalb des Arbeitsbereichs eindeutig.
- `Secret` signiert die Ereignisse. Es muss mindestens 32 Bytes lang sein. Erstellen Sie es mit `openssl rand -hex 32`.
- Diese Variable enthält Secrets, stellen Sie sie daher über einen Secret-Manager bereit.

Ein fehlerhafter Wert verhindert den Serverstart nicht. Der Fehler erscheint erst, wenn Sie eine Warnregel speichern, die das Ziel verwendet.

## Fehlerhafte Einstellungen

Bei einer fehlerhaften Einstellung wird `serve` mit der Meldung `gateway failed. Check the installation settings, database and listener` beendet. Die Meldung nennt die betroffene Einstellung nicht. [Fehlerbehebung](/de/guide/gateway/troubleshooting#start) zeigt, wie Sie sie finden.
