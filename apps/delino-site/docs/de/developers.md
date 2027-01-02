---
title: Entwickler
description: Wählen Sie ein Modell-Gateway, führen Sie CI und Coding-Agenten in privaten Sandboxes aus oder automatisieren Sie einen Workflow mit SandFlow.
sidebar: false
outline: false
---

# KI-Workloads, Sandboxes und CI auf eigener Hardware ausführen

Beginnen Sie mit einem Computer, den Sie selbst verwalten. Registrieren Sie ihn einmal und nutzen Sie ihn dann für einen CI-Job, ein Gespräch mit einem Coding-Agenten oder einen zeitgesteuerten Workflow. Delino Gateway und BYOA können Sie auch ohne Registrierung eines Computers nutzen.

[Delino Console öffnen](https://console.delino.io) · [Dokumentation lesen](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## Produkte

### Delino Gateway

Stellen Sie Ihren Anwendungen einen gemeinsamen Endpunkt für Ihre Modellanbieter bereit. Verwalten Sie Modellaliase, virtuelle Schlüssel, die Rotation von Zugangsdaten, Budgets und Anfrageprotokolle, ohne Anwendungscode zu ändern. Verfügbar als selbst gehostete Entwicklervorschau unter der Apache-Lizenz 2.0 und als gehostete Vorschau (Gateway Cloud).

[Leitfaden zu Delino Gateway lesen](https://docs.delino.io/guide/gateway) · [Gateway Cloud öffnen](https://console.delino.io/products/gateway)

### OwnSand

Verwandeln Sie Ihre Linux-, macOS- und Windows-Computer in eine private Sandbox-Cloud. Jede Sandbox läuft als isolierte virtuelle Maschine, deren virtuelle Festplatte auf Ihrem Gerät bleibt. Verwalten Sie Geräte in der Webkonsole und arbeiten Sie über die Konsole, die Delino CLI oder das Go SDK mit Sandboxes.

[Leitfaden zu OwnSand lesen](https://docs.delino.io/guide/ownsand) · [OwnSand öffnen](https://console.delino.io/products/ownsand)

### SandRun

Führen Sie GitHub-Actions-Jobs über eine priorisierte Warteschlange auf Ihren OwnSand-Geräten aus. Jeder Job erhält eine neue Sandbox in Form einer virtuellen Maschine, die nach Abschluss der Arbeit automatisch gelöscht wird.

[Leitfaden zu SandRun lesen](https://docs.delino.io/guide/sandrun) · [SandRun öffnen](https://console.delino.io/products/sandrun)

### SandCrew

Starten Sie eine Coding-Sitzung mit Claude Code oder OpenAI Codex und verwenden Sie dafür Ihre eigenen Zugangsdaten beim Anbieter oder die Ihrer Organisation. Bitten Sie den Agenten, einen fehlgeschlagenen Test zu untersuchen, prüfen Sie den Diff und beantworten Sie Berechtigungsanfragen im Chat. Pausieren Sie die Sitzung und setzen Sie sie später fort, ohne einen Pull Request zu öffnen.

[SandCrew öffnen](https://console.delino.io/products/sandcrew)

### SandFlow

Beschreiben Sie ein Ziel und die zugehörigen Rahmenbedingungen in natürlicher Sprache oder schreiben Sie einen TypeScript-Workflow. Starten Sie den Workflow manuell, nach einem Zeitplan oder als Reaktion auf ein Ereignis. Lassen Sie beispielsweise einen Testbefehl ausführen, bitten Sie einen Agenten, Fehler zu untersuchen, und warten Sie auf eine Genehmigung, bevor Sie fortfahren. Der Ausführungsverlauf zeigt für jeden Schritt das Gerät, die Versuche und das Ergebnis.

[SandFlow öffnen](https://console.delino.io/products/sandflow)

### DeliDev

Mit einer einzigen nativen Desktop-App können Sie ein SandCrew-Gespräch fortsetzen, eine Berechtigungsanfrage beantworten, einen SandFlow-Schritt genehmigen, SandRun-Jobs in der Warteschlange prüfen oder eine OwnSand-Sandbox steuern. Über BYOA kann sie außerdem Coding-Agenten ausführen, die auf Ihrem Computer installiert sind. Wenn Sie die Weboberfläche benötigen, öffnen Sie dasselbe Produkt in derselben Organisation in Delino Console. Die mobilen Versionen befinden sich im internen Test.

[DeliDev für Linux, macOS oder Windows herunterladen](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)

### Delino CLI

Veröffentlichte CLI-Binärdateien enthalten keine integrierte Logto-Konfiguration, daher erfordert `delino login` Ihre eigenen Logto-CLI-Einstellungen. Verwenden Sie für jeden Dienst einen eigenen API-Schlüssel:

- Erstellen Sie in Delino Console einen persönlichen oder organisationsweiten OwnSand-API-Schlüssel (`OWNSAND_API_KEY`), um mit `delino ownsand` Geräte aufzulisten und Sandboxes zu verwalten (und erstellen Sie in der Konsole einen persönlichen `SANDRUN_API_KEY` für SandRun-Entwicklungssitzungen).
- Verwenden Sie `delino sandcrew` (`SANDCREW_API_KEY`) zum Verwalten von Coding-Agenten-Sitzungen und `delino sandflow` (`SANDFLOW_API_KEY`) zum Verwalten von Workflows mit Schlüsseln, die über eine konfigurierte `delino login`-Sitzung erstellt wurden. Ohne eine solche Sitzung nutzen Sie SandCrew und SandFlow in [Delino Console](https://console.delino.io).
- Verwenden Sie `delino mcp`, um den gemeinsamen MCP-Server für alle konfigurierten Dienste auszuführen. Prüfen Sie SandRun-Jobs für GitHub Actions in [Delino Console](https://console.delino.io/products/sandrun).

[Delino CLI installieren](https://docs.delino.io/guide/getting-started/downloads) · [API-Schlüssel einrichten](https://docs.delino.io/guide/getting-started/downloads#access)

### BYOA by Delino

Betten Sie Coding-Agenten wie OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI und OpenCode in Tauri-Desktop-Anwendungen ein. Jeder Benutzer führt den Agenten mit seinem eigenen Konto und Tarif über den Befehl `byoa`, das Tauri-Plugin und die React-Komponenten aus.

[Leitfaden zu BYOA lesen](https://docs.delino.io/guide/byoa)

## So greifen die Produkte ineinander

Wählen Sie in [Delino Console](https://console.delino.io) eine Organisation aus und wechseln Sie zwischen Produkten, ohne die Organisation zu verlassen. Die Produktlinks auf dieser Seite öffnen Ihre persönliche Organisation. Wenn Sie in einem Team arbeiten, wählen Sie zuerst das Team in der Konsole aus und öffnen Sie dort das Produkt. Inhaber gewähren den Zugriff für jedes Produkt separat.

- **Delino Gateway** funktioniert eigenständig. Für ein selbst gehostetes Gateway benötigen Sie kein Delino-Konto.
- **OwnSand** funktioniert eigenständig mit Ihrem Delino-Konto, Ihrer Organisation, Ihrem Abrechnungskonto und mindestens einem registrierten Gerät.
- **SandRun** baut auf OwnSand auf, um GitHub-Actions-CI-Jobs über eine priorisierte Warteschlange auf denselben Computern einzuplanen.
- **SandCrew** führt Coding-Agenten-Sitzungen direkt in OwnSand-Sandboxes aus oder, sofern konfiguriert, in älteren SandRun-Runner-Profilen. Ein Administrator legt fest, welche Profile das Team verwenden kann.
- **SandFlow** führt Sandbox-Befehle auf OwnSand oder SandRun aus und sendet Aufgaben für Agenten an SandCrew. Öffnen Sie die in einer Ausführung verknüpfte Sitzung, um zu sehen, was der Agent getan hat.
- **DeliDev** und die **Delino CLI** sind Clients. Sie müssen den Computer, mit dem Sie eine Verbindung zu einer Sandbox herstellen, nicht registrieren.
- **BYOA by Delino** funktioniert eigenständig und erfordert kein Delino-Konto.

[Organisation und Abrechnung einrichten](https://docs.delino.io/guide/getting-started) · [Konto verwalten](https://accounts.delino.io)

## Lizenzierung

Der veröffentlichte Quellcode befindet sich in [delinoio/mono](https://github.com/delinoio/mono).

| Komponente                                                                        | Lizenz                                     |
| --------------------------------------------------------------------------------- | ------------------------------------------ |
| Selbst gehostetes Delino Gateway, DeliDev, Delino CLI, SDKs, BYOA und Webkonsolen | Apache-Lizenz 2.0                          |
| Geräte-Agent und Gast-Hilfsprogramm von OwnSand                                   | Functional Source License (`FSL-1.1-ALv2`) |

Für jede unter `FSL-1.1-ALv2` veröffentlichte Version gilt zwei Jahre nach der Veröffentlichung die Apache-Lizenz 2.0.

Suchen Sie einen persönlichen KI-Assistenten für Notizen, Links und Überwachungsaufgaben im Alltag? [Lernen Sie Lino kennen](/de/lino) oder erfahren Sie unter [Datenschutz und Hardware](/de/privacy), wo Ihre Daten verbleiben.

Möchten Sie ein Problem melden oder Hilfe anfordern? Senden Sie eine E-Mail an [support@delino.io](mailto:support@delino.io).
