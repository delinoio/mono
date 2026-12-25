# Einführung

Delino entwickelt Werkzeuge für Teams, die KI-Workloads, Sandboxes und CI-Jobs auf eigener Hardware ausführen.

## Produkte

| Produkt                             | Zweck                                                                                                                             |
| ----------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/de/guide/gateway) | Bietet Anwendungen einen einzigen Endpunkt für Ihre Modellanbieter. Sie verwalten Routen, Schlüssel und Budgets.                  |
| [OwnSand](/de/guide/ownsand)        | Macht aus Ihren Linux-, macOS- und Windows-Geräten eine private Sandbox-Cloud.                                                    |
| [SandRun](/de/guide/sandrun)        | Führt GitHub-Actions-Jobs, Sitzungen von Coding-Agenten und Entwicklungssitzungen auf den Geräten Ihrer OwnSand-Organisation aus. |

## So arbeiten die Produkte zusammen

- Delino Gateway funktioniert eigenständig. Sie hosten es selbst und benötigen dafür kein Delino-Konto.
- OwnSand führt jede Sandbox als virtuelle Maschine auf einem Ihrer Geräte aus. Delino hostet die Steuerungsebene, die ein Gerät auswählt und den Zugriff verwaltet.
- SandRun verwendet OwnSand. Es führt eine einzige Warteschlange für alle Arbeiten, sodass ein CI-Job und eine Agentensitzung dieselben Geräte nutzen können.

## Wo Ihre Daten bleiben

- Ein selbst gehostetes Delino Gateway speichert seine Datenbank, Identitäten und Anbieter-Zugangsdaten in Ihrer Installation.
- Sandbox-Datenträger und lokale Snapshots bleiben auf Ihren Geräten. Ein Snapshot verlässt ein Gerät nur, wenn Sie ihn exportieren.
- OwnSand überträgt Befehlsausgaben und Dateiinhalte direkt zwischen Ihrem Computer und dem Gerät, wenn das Netzwerk dies zulässt. Andernfalls leitet ein Delino-Relay die Daten weiter und speichert sie nicht.

## Quellcode und Lizenzen

Der Quellcode befindet sich im Repository [delinoio/mono](https://github.com/delinoio/mono). Delino Gateway, die Befehlszeilentools und die SDKs stehen unter der Apache License 2.0. Die gehosteten Server, der OwnSand-Geräteagent und sein Gast-Hilfsprogramm stehen unter der Functional Source License (`FSL-1.1-ALv2`).

## Nächster Schritt

Wählen Sie unter [Erste Schritte](/de/guide/getting-started) ein Produkt aus.
