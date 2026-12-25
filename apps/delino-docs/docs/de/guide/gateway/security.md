# Sicherheit und Daten

Diese Seite beschreibt, welche Daten das Gateway speichert, welche Daten es verlassen und wie Sie die einzelnen Zugangsdaten ersetzen.

## Daten, die das Gateway speichert

Der Zustand befindet sich in der PostgreSQL-Tabelle `delino_gateway_state`. Die Tabelle `delino_gateway_documents` enthält eine Kopie des öffentlichen Katalogs von models.dev. Das Gateway verschlüsselt den Inhalt mit AES-256-GCM und dem Installationsschlüssel, bevor es ihn in die Datenbank schreibt. Ein Datenbankadministrator ohne `MASTER_KEY` kann ihn nicht lesen.

| Daten                                                                         | Speicherform                                           | Aufbewahrungsdauer                          |
| ----------------------------------------------------------------------------- | ------------------------------------------------------ | ------------------------------------------- |
| Konfiguration, Organisationen, E-Mail-Adressen und Rollen                     | Zusammen mit dem Zustand verschlüsselt                 | Bis Sie sie ändern                          |
| Passwörter                                                                    | PBKDF2-SHA256-Hash mit 600.000 Iterationen             | Bis zum Zurücksetzen                        |
| Anbieterschlüssel                                                             | Ein zweites Mal für einen Arbeitsbereich verschlüsselt | Bis Sie sie widerrufen                      |
| Eigene Konten: Tarif, Nutzung und Ihre Erklärung, dass das Konto Ihnen gehört | Verschlüsselt mit dem Zustand                          | Bis Sie das Konto entfernen                 |
| Virtuelle Schlüssel, Sitzungen, Diensttoken und Einmaltoken                   | Nur SHA-256-Hashwert                                   | Schlüssel: dauerhaft. Sitzungen: 12 Stunden |
| Anfragedetails: Route, Status, Zeitangaben, Token und Kosten                  | Zusammen mit dem Zustand verschlüsselt                 | 30 Tage                                     |
| Nutzungsdaten mit Labels und Kunden-IDs                                       | Zusammen mit dem Zustand verschlüsselt                 | 365 Tage                                    |
| Audit-Protokoll                                                               | Zusammen mit dem Zustand verschlüsselt                 | 365 Tage                                    |
| IDs von Dateien, Batches, Videos und gespeicherten Antworten                  | Zusammen mit dem Zustand verschlüsselt                 | Bis sie ablaufen oder gelöscht werden       |

In den [Einstellungen](/de/guide/gateway/settings) können Sie die Aufbewahrungszeiten ändern.

## Daten, die das Gateway nicht speichert

- Das Gateway speichert keine Prompts, Antworten, Dateien oder Tool-Argumente. Die einzige Ausnahme ist der [Ergebnis-Cache](/de/guide/gateway/configuration#cache), der standardmäßig deaktiviert ist und Antworten verschlüsselt speichert.
- Protokolle, Metriken und Traces enthalten Anfrage-IDs, Codes und Zeitdauern. Sie enthalten weder Inhalte noch Token oder Fehlermeldungen der Anbieter.
- Das Gateway sendet keine Telemetriedaten an Delino.

Die Labels, Kunden-IDs und Sitzungs-IDs stammen aus Ihren Anwendungen. Nehmen Sie darin keine personenbezogenen Daten oder Geheimnisse auf. Eine Sitzungs-ID wird nur als Hashwert gespeichert.

## Daten, die das Gateway verlassen

| Ziel                                            | Daten                                                                                                                                                                  |
| ----------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Modellanbieter                                  | Der Anfrageinhalt, einige [Protokoll-Header](/de/guide/gateway/inference-api#request-headers) und der Anbieterschlüssel.                                               |
| Zweiter Modellanbieter                          | Eine Kopie einiger Anfragen, nur wenn [Shadow Traffic](/de/guide/gateway/configuration#shadow) aktiviert ist.                                                          |
| Geheimspeicher                                  | Anfragen nach den registrierten Geheimnissen sowie rotierte virtuelle Schlüssel.                                                                                       |
| models.dev                                      | Einmal täglich eine Anfrage nach dem öffentlichen Modellkatalog ohne Daten über Ihre Installation. [`MODELS_DEV_URL`](/de/guide/gateway/settings) kann sie abschalten. |
| Nutzungs-API von OpenCode Go und MiniMax M Plan | Anfragen mit Ihrem Anbieterschlüssel zur Nutzung des Tarifs, nur für Ihre [eigenen Konten](/de/guide/gateway/account-pools#windows).                                   |
| Webhooks                                        | Ereignisdaten: Arbeitsbereichs-ID, Geltungsbereich, Regel und Zahlenwerte.                                                                                             |
| OTLP-Collector                                  | Ein Span mit der Anfrage-ID für jede Anfrage.                                                                                                                          |
| Gateway Cloud, Hybrid                           | Die veröffentlichte Richtlinie, der Status und die stündlichen Gesamtwerte. Siehe [Liste](/de/guide/gateway/cloud#hybrid-data).                                        |

Der Anbieter verarbeitet die Eingaben gemäß seinen eigenen Bedingungen und Aufbewahrungsfristen. Prüfen Sie diese, bevor Sie Kundendaten senden. Eine Zugriffsregel für [Regionen und Aufbewahrung](/de/guide/gateway/policies#access) vergleicht nur die von Ihnen eingegebenen Werte.

Bei der [gehosteten Inferenz](/de/guide/gateway/cloud#hosted) laufen Anfragen über Server von Delino. Dort gelten dieselben Speicherregeln, und Delino verwahrt den Installationsschlüssel.

## Schutz des Gateways

- Virtuelle Schlüssel und Verwaltungstoken sind voneinander getrennt. Eine Anwendung mit einem virtuellen Schlüssel kann die Konfiguration weder lesen noch ändern.
- Bei einem unbekannten Preis, einer unbekannten Funktion, einem veralteten Modell oder einer fehlenden Berechtigung lehnt das Gateway die Anfrage ab, statt einen Aufruf auszuführen.
- Das Gateway sendet einen Anbieterschlüssel nur an die registrierte Basis-URL und folgt keinen Weiterleitungen.
- Ein [eigenes Konto](/de/guide/gateway/account-pools#rules) antwortet nur auf die virtuellen Schlüssel seines Inhabers. Ein Administrator kann es nicht nutzen.
- Ein KI-Agent, der den [MCP-Server](/de/guide/gateway/ai-agents) verwendet, erhält nie einen Anbieterschlüssel.
- Die Konsole speichert die Sitzung in einem Cookie, das Skripte nicht lesen können (`HttpOnly`, `SameSite=Strict` und bei HTTPS `Secure`). Sie verwendet keine externen Server.
- Das Blockieren oder Zulassen eines Tool-Aufrufs ist lediglich eine Entscheidung über die Modellanfrage. Das Programm, das das Tool ausführt, muss die Berechtigung erneut prüfen.

Sie sind für TLS, die Zugriffsbeschränkung für `/metrics`, den Datenbankzugriff und die Geheimnisverwaltung verantwortlich. Siehe [Bereitstellung](/de/guide/gateway/deployment).

## Zugangsdaten ersetzen {#rotate}

| Zugangsdaten                            | Präfix       | Vorgehensweise                                                                                                                                       |
| --------------------------------------- | ------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| Virtueller Schlüssel                    | `dgv_`       | [Rotieren Sie den Schlüssel](/de/guide/gateway/virtual-keys#rotate), bei Bedarf mit einer Übergangszeit.                                             |
| Kurzlebiger Schlüssel                   | `dge_`       | Widerrufen Sie ihn und stellen Sie einen neuen aus.                                                                                                  |
| Anbieterschlüssel                       | Vom Anbieter | [Speichern Sie ein neues Geheimnis](/de/guide/gateway/providers#rotate) unter demselben Namen.                                                       |
| Anbieterschlüssel eines eigenen Kontos  | Vom Anbieter | `delino-gateway account reconnect`. Siehe [Pools aus eigenen Konten](/de/guide/gateway/account-pools#manage).                                        |
| Dienstkontotoken                        | `dgsa_`      | Erstellen Sie ein neues Dienstkonto und widerrufen Sie das alte.                                                                                     |
| Persönliche Sitzung                     | `dgs_`       | Widerrufen Sie sie unter **Meine Sitzungen** und melden Sie sich erneut an.                                                                          |
| Passwort                                | Keines       | Der Inhaber der Installation [erstellt ein Wiederherstellungstoken](/de/guide/gateway/access).                                                       |
| Hybrid-Token und Signaturschlüssel      | `dgh_`       | `delino-gateway cloud rotate`. Siehe [Gateway Cloud](/de/guide/gateway/cloud#hybrid).                                                                |
| Webhook-Geheimnis, Geheimspeicher-Token | Keines       | Ändern Sie die Einstellung für jeden Prozess und starten Sie das Gateway neu.                                                                        |
| Datenbankpasswort                       | Keines       | Ändern Sie es in PostgreSQL und in `DATABASE_URL` und starten Sie das Gateway neu.                                                                   |
| Installationsschlüssel `MASTER_KEY`     | Keines       | Er kann nicht ersetzt werden. Erstellen Sie eine neue Installation und [verschieben Sie die Arbeitsbereiche](/de/guide/gateway/backup-upgrade#move). |

## Wenn Zugangsdaten offengelegt wurden

1. Widerrufen Sie die Zugangsdaten sofort. Einen Anbieterschlüssel widerrufen Sie zuerst beim Anbieter.
2. Öffnen Sie **Systemzustand** und dann **Audit-Protokoll** und suchen Sie nach Vorgängen, die Sie nicht kennen. Prüfen Sie bei einem virtuellen Schlüssel die zugehörigen Anfragen und Kosten.
3. Wenn bei einem Agentenlauf diese Zugangsdaten verwendet wurden, [stoppen Sie den Lauf](/de/guide/gateway/agent-runs#stop) und den zugehörigen Prozess.
4. Stellen Sie neue Zugangsdaten aus und vergeben Sie nur die notwendigen Berechtigungen und Limits.

Wenn `MASTER_KEY` und eine Kopie der Datenbank zusammen offengelegt werden, können Dritte alle Anbieterschlüssel und den gesamten Zustand lesen. Widerrufen Sie alle Anbieterschlüssel und erstellen Sie eine neue Installation.

## Ein Sicherheitsproblem melden

Erstellen Sie kein öffentliches Issue. [Senden Sie einen privaten Bericht auf GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Nächste Schritte

- [Benutzer und Zugriff](/de/guide/gateway/access) beschreibt Rollen und Dienstkonten.
- [Bereitstellung](/de/guide/gateway/deployment) enthält eine Checkliste für den Produktivbetrieb.
