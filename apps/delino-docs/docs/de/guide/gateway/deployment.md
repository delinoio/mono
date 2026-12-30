# Bereitstellung

Diese Seite beschreibt, wie Sie einen Server für ein Team einrichten: TLS, Netzwerk, Dienstverwaltung, Replikate und Prozessüberwachung. Führen Sie zuerst die Schritte unter [Installation](/de/guide/gateway/installation) aus.

## Voraussetzungen

- Eine PostgreSQL-Datenbank, die ausschließlich das Gateway verwendet. Wenn die Datenbank auf einem anderen Host läuft, verwenden Sie TLS mit Zertifikatsprüfung: Fügen Sie `sslmode=verify-full` zu `DATABASE_URL` hinzu.
- Ein Reverse-Proxy oder ein Load Balancer, der TLS terminiert. Das Gateway selbst unterstützt nur HTTP.
- Ein Secret-Manager für `MASTER_KEY`, das Datenbankpasswort und die Tokens der Integrationen.

## TLS vor dem Gateway einrichten {#tls}

Das Gateway lauscht standardmäßig auf `127.0.0.1:8080`, sodass ein Proxy auf demselben Host es erreichen kann. Wenn der Proxy auf einem anderen Host läuft, setzen Sie `ADDR` beispielsweise auf `:8080` und lassen Sie in Ihrer Firewall nur den Proxy zu.

Geben Sie nur diese Pfade frei:

| Pfad                                    | Benutzer                                                                                  |
| --------------------------------------- | ----------------------------------------------------------------------------------------- |
| `/v1/`, `/v1beta/`, `/api/v1/`          | Anwendungen                                                                               |
| `/`, `/console/`                        | Personen, die die Konsole verwenden                                                       |
| `/delino.gateway.v1.ManagementService/` | Konsole, CLI und Dienstkonten                                                             |
| `/status`                               | Alle, wenn Sie einen [Status veröffentlichen](/de/guide/gateway/monitoring#public-status) |
| `/llms.txt`                             | KI-Agenten. Ein fester öffentlicher Text ohne Daten über Ihre Installation                |

Halten Sie `/metrics`, `/livez` und `/readyz` privat. Sie erfordern keine Authentifizierung.

Dieses Beispiel gilt für Caddy. Es bezieht ein Zertifikat und gibt die privaten Pfade nicht frei:

```text
gateway.example.org {
  @private path /metrics /livez /readyz
  respond @private 404
  reverse_proxy 127.0.0.1:8080
}
```

Konfigurieren Sie den Proxy nach diesen Regeln:

- Puffern Sie keine Antworten. Streams müssen den Client sofort erreichen. Lassen Sie WebSocket-Verbindungen zu, wenn Sie Realtime verwenden.
- Setzen Sie die Zeitlimits des Proxys höher als das [Zeitlimit des Gateways](/de/guide/gateway/inference-api#limits).
- Lassen Sie Anfragetexte mit einer Größe von bis zu 64 MiB zu, wenn Ihre Anwendungen Dateien oder Bilder senden.
- Schreiben Sie weder Anfrage- oder Antworttexte noch Abfragezeichenfolgen oder die Header `Authorization`, `X-Api-Key` und `X-Goog-Api-Key` ins Protokoll.
- Wenn Sie den Zugriff auf bestimmte Clientnetzwerke beschränken müssen, tun Sie dies im Proxy. Die IP-Regeln für Inferenz verwenden die [Adresse des Proxys](/de/guide/gateway/policies#access).

In Versionen nach 0.7.4 zählt das Gateway Versuche zur Anmeldung mit Passwort, zur Annahme von Einladungen und zur Passwortwiederherstellung sowohl nach E-Mail-Adresse oder Ticket als auch nach Client-IP. Standardmäßig entfällt bei Loopback-Verbindungen die Zählung nach IP-Adresse. Setzen Sie `TRUSTED_PROXY=true`, wenn sich der Proxy über eine Nicht-Loopback-Verbindung mit dem Gateway verbindet, etwa vom Host einer Docker-Compose-Installation. Sonst teilen sich alle Nutzer des Proxys dasselbe IP-Limit. Erlauben Sie nur dem vertrauenswürdigen Proxy den Zugriff auf die Listen-Adresse des Gateways. Konfigurieren Sie den Proxy so, dass der letzte Eintrag in `X-Forwarded-For` die geprüfte Client-IP enthält.

Die Verwaltungs-API und die Inferenz-API können unterschiedliche Hostnamen oder Netzwerke verwenden. Geben Sie beispielsweise die Inferenzpfade für Ihre Anwendungen und die anderen Pfade nur in Ihrem Büronetzwerk frei.

Das Gateway benötigt ausgehende HTTPS-Verbindungen zu den Anbietern sowie zu den von Ihnen konfigurierten Secret-Stores, Webhooks und dem Identitätsanbieter. Außerdem liest es den öffentlichen [Modellkatalog](/de/guide/gateway/providers#models) von `https://models.dev`, sofern Sie `MODELS_DEV_URL` nicht setzen.

## Als Dienst ausführen

Dieses Beispiel zeigt eine systemd-Unit. Erstellen Sie einen Systembenutzer `delino-gateway` und schreiben Sie die Einstellungen zeilenweise im Format `NAME=value` in die Datei `/etc/delino-gateway/env` mit den Zugriffsrechten `0600`. Setzen Sie JSON-Werte in einfache Anführungszeichen.

```ini
[Unit]
Description=Delino Gateway
After=network-online.target
Wants=network-online.target

[Service]
User=delino-gateway
EnvironmentFile=/etc/delino-gateway/env
ExecStart=/usr/local/bin/delino-gateway serve
Restart=on-failure
TimeoutStopSec=45

[Install]
WantedBy=multi-user.target
```

Bei Containern stellen Sie die Einstellungen über die Secret-Verwaltung Ihrer Plattform bereit. Der Container benötigt kein Volume.

## Gateway stoppen {#stop}

Nach SIGTERM oder SIGINT lehnt das Gateway neue Verbindungen ab und gibt laufenden Anfragen 15 Sekunden Zeit, sich zu beenden. Eine Anfrage, die noch keinen Anbieter erreicht hat, erhält den Status 503.

Nach 15 Sekunden bricht das Gateway die verbleibenden Anfragen ab, vermerkt sie als `uncertain` und beendet sich mit dem Status 1. [Rechnen Sie diese Anfragen ab](/de/guide/gateway/usage#settle). Wenn alle Anfragen rechtzeitig abgeschlossen wurden, ist der Exit-Status 0.

Geben Sie dem Prozess mindestens 35 Sekunden Zeit, bevor Ihre Dienstverwaltung ihn zwangsweise beendet:

- systemd: `TimeoutStopSec=45`.
- Docker: `docker stop -t 35 <container>`. Der Standardwert von 10 Sekunden ist zu kurz.
- Kubernetes: `terminationGracePeriodSeconds: 45`.

## Mehrere Prozesse ausführen {#replicas}

Sie können mehrere Gateway-Prozesse mit derselben Datenbank ausführen. Alle Prozesse teilen sich Budgets, Ratenlimits für Inferenz, Sitzungen und die Warteschlange. In Versionen nach 0.7.4 zählt jeder Prozess Passwortversuche separat und setzt den Zähler beim Neustart zurück. Pro E-Mail-Adresse oder Ticket und pro Client-IP erlaubt jeder Prozess insgesamt zehn Versuche. Dabei zählen die fehlgeschlagenen Versuche der letzten 15 Minuten und die noch laufenden. Lehnt das Gateway einen Versuch ab, antwortet es mit HTTP 429 und dem Header `Retry-After`.

- Verwenden Sie für alle Prozesse dieselbe Version, dieselben Werte für `DATABASE_URL` und `MASTER_KEY` und dieselben Einstellungen. Secret-Stores und Webhooks werden für jeden Prozess separat konfiguriert. Abweichungen führen daher zu Fehlern, die nur einen Teil der Anfragen betreffen.
- Der Load Balancer benötigt keine Sitzungsaffinität.
- Rufen Sie `/metrics` für jeden Prozess ab.

Mehr Prozesse verbessern die Verfügbarkeit. Sie erhöhen nicht die Anzahl der Schreibvorgänge pro Sekunde, da alle Prozesse in dieselbe Datenbankzeile schreiben. Jede Inferenzanfrage löst mehrere Schreibvorgänge aus. Je mehr Anfragen, Nutzungsdatensätze und Audit-Einträge gespeichert bleiben, desto länger dauert jeder einzelne Schreibvorgang. Wenn das Gateway langsam wird, verringern Sie die Werte für [`REQUEST_TTL`, `USAGE_TTL` und `AUDIT_TTL`](/de/guide/gateway/settings) und testen Sie unter realistischer Last.

## Prozesszustand prüfen {#health}

| Endpunkt      | Erfolg | Verwendung                                                                                                                                                                                              |
| ------------- | ------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /livez`  | 204    | Der Prozess läuft. Verwenden Sie diesen Endpunkt, um über einen Neustart zu entscheiden.                                                                                                                |
| `GET /readyz` | 204    | Das Gateway kann seine Datenbank lesen und verfügt bei Verwendung von Hybrid über eine gültige Richtlinie. Verwenden Sie diesen Endpunkt für den Load Balancer. Bei einem Fehler lautet der Status 503. |

Der Zustand der Anbieter hat keinen Einfluss auf diese Ergebnisse. Metriken, Traces und Warnmeldungen beschreibt [Anfragen und Monitoring](/de/guide/gateway/monitoring).

## Checkliste für den Produktivbetrieb

1. `MASTER_KEY` ist in einem Secret-Manager und getrennt von den Datenbanksicherungen gespeichert.
2. Die Datenbank wird täglich gesichert und Sie haben eine [Wiederherstellung](/de/guide/gateway/backup-upgrade#disaster) getestet.
3. TLS ist aktiv und `/metrics` ist nicht öffentlich zugänglich.
4. Der Arbeitsbereich hat ein [Budget](/de/guide/gateway/policies#budgets) und für jeden virtuellen Schlüssel gelten Limits.
5. Für Anbieter mit Modellliste sind [Zustandsprüfungen](/de/guide/gateway/routing#health) aktiviert. In Version 0.7.1 und früher haben Sie außerdem `Failures` für die anderen Anbieter festgelegt.
6. [Warnmeldungen](/de/guide/gateway/monitoring#alerts) zu Budgets und Vorfällen erreichen Ihr Team.
7. Anwendungen führen bei Anfragen mit ungewissem Ausgang keine automatischen [Wiederholungsversuche](/de/guide/gateway/applications#retries) durch.

## Gateway entfernen {#removal}

1. Stellen Sie Ihre Anwendungen auf einen anderen Endpunkt um und widerrufen Sie die virtuellen Schlüssel.
2. Widerrufen Sie die Anbieterschlüssel beim jeweiligen Anbieter.
3. Stoppen Sie das Gateway und entfernen Sie die ausführbare Datei oder das Container-Image.
4. Löschen Sie die Datenbank und ihre Sicherungen, wenn Sie die Nutzungs- und Audit-Datensätze nicht mehr benötigen. Löschen Sie anschließend den Installationsschlüssel.

## Nächste Schritte

- [Sicherung und Upgrade](/de/guide/gateway/backup-upgrade)
- [Einstellungsreferenz](/de/guide/gateway/settings)
