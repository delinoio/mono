# OwnSand-Geräte verwenden

SandRun nutzt die OwnSand-Geräte derselben Organisation. Sie müssen keinen OwnSand-API-Schlüssel an SandRun weitergeben.

Melden Sie sich bei [Delino Console](https://console.delino.io) an. Ihre persönliche Organisation wird automatisch erstellt. Wählen Sie die Organisation aus, der die Geräte gehören.

Der Inhaber hat Administratorzugriff auf alle Produkte. Unter **Einstellungen** → **Berechtigungen** gewährt er allen anderen Mitgliedern, auch Administratoren der Organisation, Zugriff auf jedes einzelne Produkt.

1. [OwnSand](/de/guide/ownsand/quickstart) → [Abrechnung](/de/guide/accounts-billing)
2. **SandRun** → **Übersicht**. Gerätepool prüfen.

## So nutzt SandRun die Geräte

- OwnSand wählt für jeden Runner das Gerät aus. SandRun kann kein Gerät anhand seines Namens auswählen.
- SandRun berücksichtigt die Ressourcen aller Sandboxes in der OwnSand-Organisation, auch derjenigen, die von Personen oder anderen Programmen erstellt wurden. SandRun löscht niemals Sandboxes, die es nicht selbst erstellt hat.
- Die Gerätelimits und die vCPU-Überbuchung ändern Sie in der OwnSand-Konsole. SandRun zeigt sie auf der Seite **Übersicht** unter **Gerätepool** an.
- Die Sandboxes der Runner tragen in OwnSand die Labels `sandrun.organization-id`, `sandrun.runner-id` und `sandrun.runner-profile-id`.

**Warnung:** Mitglieder der OwnSand-Organisation können in jeder Sandbox Befehle ausführen, auch in den Sandboxes der SandRun-Runner. Gewähren Sie nur Personen Zugriff auf OwnSand, die alle Aufgaben einsehen dürfen.

## Nächste Schritte

- [Runner-Images](/de/guide/sandrun/images)
- [Runner-Profile](/de/guide/sandrun/profiles)
