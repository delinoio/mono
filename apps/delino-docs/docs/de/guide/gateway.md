# Delino Gateway

Delino Gateway ist ein selbst gehostetes KI-Gateway. Ihre Anwendungen senden Modellanfragen an einen einzigen Endpunkt und verwenden dabei einen Schlüssel und einen Modellnamen, die Sie festlegen. Das Gateway wählt den Anbieter aus, fügt dessen Zugangsdaten hinzu, wendet Ihre Limits an und erfasst die Kosten.

**Delino Gateway ist eine Entwicklungsvorschau.** Schnittstellen können sich von Version zu Version ändern. Beginnen Sie mit einem Mock-Anbieter und legen Sie Limits fest, bevor Sie einen kostenpflichtigen Anbieter nutzen.

## Für wen ist das Gateway gedacht?

- **Anwendungsentwickler** rufen mit dem SDK von OpenAI, Anthropic oder Gemini einen einzigen Endpunkt auf. Sie müssen sich nicht um die Zugangsdaten der Anbieter kümmern.
- **Plattformteams** ändern das Modell, den Anbieter oder die Zugangsdaten hinter einem Namen, ohne die Anwendungen zu ändern.
- **Budgetverantwortliche** legen Limits für einen Arbeitsbereich, einen Kunden, einen Schlüssel oder einen Agentenlauf fest und sehen die Kosten jeder Anfrage.
- **Abonnenten** nutzen mehrere ihrer eigenen KI-Abonnements über einen einzigen Modellnamen und sehen, wie viel in jedem noch übrig ist.

## Funktionsweise

Eine einzige ausführbare Datei, `delino-gateway`, enthält den Server, die Webkonsole und das Befehlszeilenwerkzeug. Das Gateway speichert seinen Zustand in PostgreSQL.

1. Eine Anwendung sendet eine Anfrage mit einem virtuellen Schlüssel und dem Namen eines Alias.
2. Das Gateway prüft den Schlüssel, die Richtlinien und die Budgets.
3. Es wählt eine Route des Alias aus und sendet die Anfrage im ursprünglichen Format an den Anbieter.
4. Wenn der Anbieter ausfällt, bevor die Antwort beginnt, kann das Gateway die nächste Route ausprobieren.
5. Das Gateway gibt die Antwort zurück und erfasst die Versuche, die Tokens und die Kosten. Es speichert weder den Prompt noch die Antwort, es sei denn, Sie aktivieren den Ergebnis-Cache.

Das Gateway leitet Anfragen im nativen Format des Anbieters weiter. Es wandelt eine OpenAI-Anfrage nicht in eine Anthropic- oder Gemini-Anfrage um.

## Konzepte

| Konzept                  | Bedeutung                                                                                                                               |
| ------------------------ | --------------------------------------------------------------------------------------------------------------------------------------- |
| **Installation**         | Eine Datenbank mit ihrem Installationsschlüssel. Ein oder mehrere Gateway-Prozesse nutzen sie.                                          |
| **Organisation**         | Die oberste Ebene der Zugriffsverwaltung. Sie enthält Teams.                                                                            |
| **Team**                 | Eine Gruppe von Personen mit Rollen. Sie enthält Arbeitsbereiche.                                                                       |
| **Arbeitsbereich**       | Die Konfigurationseinheit. Anbieter, Aliasse, Schlüssel, Richtlinien und Nutzungsdaten gehören jeweils zu einem Arbeitsbereich.         |
| **Anbieter**             | Ein vorgelagerter API-Endpunkt und die API-Pfade, die Sie zulassen. Ein Mock-Anbieter erfordert kein Konto und verursacht keine Kosten. |
| **Anbieterschlüssel**    | Die Zugangsdaten eines Kontos beim vorgelagerten Anbieter. Sie verbleiben im Gateway.                                                   |
| **Alias**                | Der Modellname, den Anwendungen senden. Er hat eine oder mehrere Routen.                                                                |
| **Route**                | Ein Anbieter, ein Anbieterschlüssel und ein vorgelagertes Modell mit seinem Preis und seinen Funktionen.                                |
| **Pool**                 | Mehrere Anbieterkonten einer Person. Eine Route kann statt eines einzelnen Anbieterschlüssels einen Pool verwenden.                     |
| **Virtueller Schlüssel** | Das Token, das eine Anwendung für die Inferenz verwendet. Es gilt in einem Arbeitsbereich.                                              |
| **Richtlinie**           | Zugriffsregeln, Limits und Inhaltsregeln für einen Arbeitsbereich, einen virtuellen Schlüssel oder einen Kunden.                        |
| **Lauf**                 | Eine einzelne Ausführung eines Agenten. Für Anfragen mit der ID des Laufs gelten gemeinsame Limits. Sie können den Lauf stoppen.        |

Inferenz- und Verwaltungstokens sind unterschiedliche Tokens. Mit einem virtuellen Schlüssel lässt sich die Konfiguration nicht ändern. Mit einer persönlichen Sitzung oder einem Dienstkonto lassen sich keine Inferenzanfragen senden.

## Unterstützte Plattformen

- Die Releases enthalten ausführbare Linux-Dateien für `amd64` und `arm64` sowie ein Container-Image für beide Architekturen.
- Für andere Systeme [kompilieren Sie das Gateway aus dem Quellcode](/de/guide/gateway/installation#build).
- Das Gateway benötigt eine PostgreSQL-Datenbank.

## Aktuelle Einschränkungen

- Die Installation speichert ihren Zustand in einer einzigen verschlüsselten Datenbankzeile. Alle Schreibvorgänge müssen aufeinander warten. Die Dauer jedes Vorgangs nimmt mit der Menge der aufbewahrten Daten zu. Testen Sie das Gateway mit Ihrer eigenen Last und Ihren Aufbewahrungseinstellungen, bevor Sie es in der Produktion einsetzen.
- `GET /v1/models` gibt die Modellliste eines einzelnen Anbieters zurück, nicht die Liste Ihrer Aliasse.
- Ein Mock-Anbieter unterstützt keine Realtime-Verbindungen.
- Nach drei aufeinanderfolgenden Fehlern verwendet das Gateway ein Modell nicht mehr. Es verwendet das Modell erst nach einer erfolgreichen Zustandsprüfung wieder. Diese Prüfungen sind standardmäßig deaktiviert. Siehe [Zustand und Wiederherstellung](/de/guide/gateway/routing#health).
- Es gibt keine Garantie für die Kompatibilität mit früheren Versionen.

## Die passende Seite für Ihre Aufgabe finden

Gateway einrichten:

- [Gateway installieren](/de/guide/gateway/installation) oder [Docker Compose](/de/guide/gateway/docker-compose) verwenden
- [Schnellstart](/de/guide/gateway/quickstart): von einer leeren Datenbank zur ersten Anfrage, ohne Konto bei einem Anbieter
- [Anbieter und Schlüssel](/de/guide/gateway/providers): einen echten Anbieter anbinden
- [Aliasse und Routing](/de/guide/gateway/routing): Preise, Fallback, Zustandsprüfungen und Routingregeln
- [Pools aus eigenen Konten](/de/guide/gateway/account-pools): mehrere Abonnements hinter einem Alias

Zugriff gewähren und Limits festlegen:

- [Virtuelle Schlüssel](/de/guide/gateway/virtual-keys)
- [Richtlinien und Budgets](/de/guide/gateway/policies)
- [Benutzer und Zugriff](/de/guide/gateway/access)
- [Agentenläufe](/de/guide/gateway/agent-runs)

Gateway nutzen und untersuchen:

- [Eine Anwendung anbinden](/de/guide/gateway/applications) oder einen Coding-Agenten wie Claude Code, Codex oder OpenCode
- [Inferenz-API](/de/guide/gateway/inference-api)
- [Nutzung und Kosten](/de/guide/gateway/usage)
- [Anfragen und Überwachung](/de/guide/gateway/monitoring)

Gateway betreiben:

- [Mit einem KI-Agenten betreiben](/de/guide/gateway/ai-agents): MCP-Server, Berechtigungen und Genehmigungen
- [Arbeitsbereichskonfiguration](/de/guide/gateway/configuration): YAML, Rollback, Cache und Shadow Traffic
- [Bereitstellung](/de/guide/gateway/deployment)
- [Sicherung und Upgrade](/de/guide/gateway/backup-upgrade)
- [Sicherheit und Daten](/de/guide/gateway/security)
- [Fehlerbehebung](/de/guide/gateway/troubleshooting)

Details nachschlagen:

- [Befehlsreferenz](/de/guide/gateway/cli)
- [Einstellungsreferenz](/de/guide/gateway/settings)

## Gateway Cloud

[Gateway Cloud](/de/guide/gateway/cloud) ist eine gehostete Vorschauversion. Delino kann das Gateway für Sie betreiben, oder Sie können die Richtlinie Ihrer eigenen Installation über die Cloud verwalten.

## Lizenz

Delino Gateway steht unter der Apache-Lizenz 2.0. Der [Quellcode](https://github.com/delinoio/mono/tree/main/oss/gateway) ist öffentlich zugänglich.
