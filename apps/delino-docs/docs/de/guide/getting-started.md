# Erste Schritte

Wählen Sie das passende Produkt für Ihre Aufgabe und bereiten Sie dann Ihr Konto und Ihre Hardware vor.

## Produkt auswählen

| Aufgabe                                                                  | Produkt                                                                  |
| ------------------------------------------------------------------------ | ------------------------------------------------------------------------ |
| Modellanfragen über einen einzigen Endpunkt senden                       | [Delino Gateway](/de/guide/gateway)                                      |
| Isolierte Sandboxes auf Ihren Geräten erstellen                          | [OwnSand](/de/guide/ownsand)                                             |
| CI-Jobs, Coding-Agenten oder Entwicklungssitzungen auf Geräten ausführen | Zuerst [OwnSand](/de/guide/ownsand), danach [SandRun](/de/guide/sandrun) |

## Voraussetzungen prüfen

| Produkt        | Delino-Konto | Abrechnungskonto | Weitere Voraussetzungen                              |
| -------------- | ------------ | ---------------- | ---------------------------------------------------- |
| Delino Gateway | Nein         | Nein             | Ein Linux-Host und eine PostgreSQL-Datenbank         |
| OwnSand        | Ja           | Ja               | Ein Gerät, das Hardwarevirtualisierung unterstützt   |
| SandRun        | Ja           | Über OwnSand     | Eine OwnSand-Organisation mit mindestens einem Gerät |

[Konten und Abrechnung](/de/guide/accounts-billing) beschreibt das Abrechnungskonto und die Preise.

## Anmelden

1. Öffnen Sie die [OwnSand-Konsole](https://ownsand.delino.io) oder die [SandRun-Konsole](https://sandrun.delino.io).
2. Wählen Sie **Mit Delino anmelden**. Dasselbe Konto funktioniert in beiden Konsolen.
3. Erstellen Sie eine Organisation. Wenn ein Admin Sie eingeladen hat, öffnen Sie stattdessen den Einladungslink.

## Befehlszeilentools herunterladen

Jedes Tool hat eigene Releases auf GitHub:

- [Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)
- [OwnSand-CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)
- [OwnSand-Geräteagent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)
- [SandRun-CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)

Laden Sie die Datei für Ihr Betriebssystem und `SHA256SUMS` aus demselben Release herunter. Prüfen Sie den Download unter Linux, bevor Sie ihn verwenden:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

## Hilfe erhalten

Um ein Problem zu melden, [erstellen Sie ein GitHub-Issue](https://github.com/delinoio/mono/issues/new). Geben Sie die Version, das erwartete Ergebnis und das tatsächliche Ergebnis an. Fügen Sie keine Zugangsdaten oder privaten Daten hinzu.
