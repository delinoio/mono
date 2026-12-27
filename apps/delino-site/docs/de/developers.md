---
title: Für Entwickler
description: Betreiben Sie KI-Gateways, private VM-Sandboxes, CI-Warteschlangen und Desktop-Coding-Agenten auf Ihrer eigenen Hardware.
sidebar: false
outline: false
---

# KI-Workloads, Sandboxes und CI auf Ihrer eigenen Hardware ausführen

Nutzen Sie die Tools von Delino einzeln oder kombinieren Sie sie zu einer privaten Ausführungsumgebung, die Ihr Team selbst kontrolliert.

[Dokumentation lesen](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## Produkte

### Delino Gateway

Bieten Sie Ihren Anwendungen einen zentralen Endpunkt für Ihre Modellanbieter. Verwalten Sie Modellaliase, Arbeitsbereichsschlüssel, die Rotation von Zugangsdaten und Budgets und behalten Sie Anfragen im Blick, ohne Ihre Anwendungen ändern zu müssen. Verfügbar als selbst gehostete Entwicklungsvorschau unter der Apache-Lizenz 2.0 und als gehostete Vorschau (Gateway Cloud).

[Leitfaden zu Delino Gateway lesen](https://docs.delino.io/guide/gateway)

### OwnSand

Verwandeln Sie Ihre Linux-, macOS- und Windows-Rechner in eine private Sandbox-Cloud. Jede Sandbox läuft als isolierte virtuelle Maschine, deren virtuelle Festplatte auf Ihrem Gerät verbleibt. Verwalten Sie Geräte und Sandboxes über die Webkonsole, die Delino CLI oder die SDKs für TypeScript und Go.

[Leitfaden zu OwnSand lesen](https://docs.delino.io/guide/ownsand)

### SandRun

Führen Sie GitHub-Actions-Jobs und interaktive Entwicklungssitzungen über eine gemeinsame priorisierte Warteschlange auf Ihren OwnSand-Geräten aus. Jeder Job und jede Sitzung erhält eine neue VM-Sandbox, die nach Abschluss der Arbeit automatisch entfernt wird.

[Leitfaden zu SandRun lesen](https://docs.delino.io/guide/sandrun)

### BYOA by Delino

Betten Sie Coding-Agenten – darunter OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI und OpenCode – in Tauri-Desktop-Anwendungen ein. Jeder Benutzer führt den Agenten mit seinem eigenen Konto und Tarif über den Befehl `byoa`, das Tauri-Plugin und die React-Komponenten aus.

[Leitfaden zu BYOA lesen](https://docs.delino.io/guide/byoa)

## So arbeiten die Produkte zusammen

- **Delino Gateway** lässt sich eigenständig nutzen. Für ein selbst gehostetes Gateway ist kein Delino-Konto erforderlich.
- **OwnSand** lässt sich eigenständig mit Ihrem Delino-Konto, Ihrer Organisation, Ihrem Abrechnungskonto und mindestens einem registrierten Gerät nutzen.
- **SandRun** baut auf OwnSand auf, sodass CI-Jobs und Entwicklungssitzungen eine gemeinsame Warteschlange und dieselben Rechner nutzen.
- **BYOA by Delino** lässt sich eigenständig nutzen und erfordert kein Delino-Konto.

## Transparente Lizenzierung

Der gesamte Quellcode ist unter [delinoio/mono](https://github.com/delinoio/mono) verfügbar.

| Komponente                                                                      | Lizenz                                     |
| ------------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway, Delino CLI, SDKs, BYOA und Webkonsolen                          | Apache-Lizenz 2.0                          |
| Gehostete Steuerungsebenen sowie Geräteagent und Gast-Hilfsprogramm von OwnSand | Functional Source License (`FSL-1.1-ALv2`) |

Jede unter `FSL-1.1-ALv2` veröffentlichte Version wechselt zwei Jahre nach ihrer Veröffentlichung zur Apache-Lizenz 2.0.

Suchen Sie einen persönlichen KI-Assistenten für alltägliche Notizen, Links und Überwachungsaufgaben? [Lernen Sie Lino kennen](/de/lino) oder erfahren Sie unter [Datenschutz und Hardware](/de/privacy), wo Ihre Daten verbleiben.
