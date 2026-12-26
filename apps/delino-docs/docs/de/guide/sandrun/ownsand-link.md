# OwnSand-Verknüpfung

Eine SandRun-Organisation führt ihre Aufgaben auf den Geräten einer einzigen OwnSand-Organisation aus. Die OwnSand-Verknüpfung verbindet die beiden Organisationen über einen OwnSand-API-Schlüssel.

Eine OwnSand-Organisation kann nur mit einer SandRun-Organisation verknüpft sein. Die Mitgliedschaften in den beiden Organisationen sind voneinander unabhängig: Ein Mitglied von SandRun benötigt kein Konto bei OwnSand.

## Voraussetzungen

- Sie müssen Inhaber oder Administrator der SandRun-Organisation sein.
- Sie benötigen eine OwnSand-Organisation mit mindestens einem Gerät und einem Abrechnungskonto. Die [OwnSand-Schnellstartanleitung](/de/guide/ownsand/quickstart) erklärt beides.
- Ein Inhaber oder Administrator der OwnSand-Organisation muss den API-Schlüssel erstellen. Alle API-Schlüssel einer OwnSand-Organisation haben dieselben Berechtigungen, daher müssen Sie keine Berechtigungen auswählen.

Erstellen Sie einen separaten Schlüssel für SandRun. So können Sie ihn widerrufen, ohne andere Programme zu beeinträchtigen.

## Verknüpfung erstellen

1. Öffnen Sie in der [OwnSand-Konsole](https://ownsand.delino.io) den Bereich **API-Schlüssel** und wählen Sie **API-Schlüssel erstellen**. Kopieren Sie den Schlüssel.
2. Kopieren Sie die ID der OwnSand-Organisation. Das ist die UUID in der Adresse der OwnSand-Konsole nach `/orgs/`.
3. Öffnen Sie in der [SandRun-Konsole](https://sandrun.delino.io) den Bereich **Integrationen** und wählen Sie **OwnSand verknüpfen**.
4. Geben Sie die **OwnSand-Organisations-ID** und den **OwnSand-API-Schlüssel** ein und wählen Sie **Verknüpfen**.

SandRun prüft den Schlüssel zunächst mit einem Aufruf bei OwnSand. Wenn OwnSand den Schlüssel ablehnt oder der Schlüssel zu einer anderen Organisation gehört, zeigt SandRun den Fehler an und speichert nichts.

Sobald die Verknüpfung **Aktiv** ist, startet SandRun Runner für wartende Anfragen und die Seite **Übersicht** zeigt die Geräte an.

## Status der Verknüpfung

| Status       | Bedeutung                                                                                                       |
| ------------ | --------------------------------------------------------------------------------------------------------------- |
| **Aktiv**    | SandRun kann Sandboxes erstellen.                                                                               |
| **Ungültig** | OwnSand hat den gespeicherten Schlüssel abgelehnt, etwa weil er widerrufen wurde. SandRun startet keine Runner. |

Wenn die Verknüpfung **Ungültig** ist, wird auf allen Seiten die Meldung **Auftragsverteilung gestoppt** angezeigt. Neue und wartende Anfragen bleiben in der Warteschlange, bis ihre maximale Wartezeit abgelaufen ist. Ersetzen Sie den Schlüssel, um fortzufahren.

## API-Schlüssel ersetzen

Ersetzen Sie den Schlüssel, wenn er widerrufen wurde, wenn eine Person, die ihn kannte, die Organisation verlässt, oder in regelmäßigen Abständen.

1. Erstellen Sie in der OwnSand-Konsole einen neuen Schlüssel.
2. Öffnen Sie in der SandRun-Konsole den Bereich **Integrationen** und wählen Sie **API-Schlüssel ersetzen**. Geben Sie den neuen Schlüssel ein und wählen Sie **Schlüssel ersetzen**.
3. Prüfen Sie, ob die Verknüpfung **Aktiv** ist.
4. Widerrufen Sie den alten Schlüssel in der OwnSand-Konsole.

Führen Sie die Schritte in dieser Reihenfolge aus. Laufende Aufgaben werden beim Ersetzen des Schlüssels fortgesetzt. Wenn Sie den alten Schlüssel zuerst widerrufen, schlagen Befehle und Dateiübertragungen in Entwicklungssitzungen fehl, bis Sie den neuen Schlüssel eingeben.

Die OwnSand-Organisation einer Verknüpfung können Sie auf diese Weise nicht ändern. Um eine andere OwnSand-Organisation zu verwenden, entfernen Sie die Verknüpfung und erstellen Sie eine neue.

## Verknüpfung entfernen

**Warnung:** Dadurch werden alle Aufgaben der Organisation gestoppt. SandRun beendet alle Anfragen, die sich in der Warteschlange befinden, gerade gestartet werden oder bereits laufen, und löscht alle Runner sowie den gespeicherten API-Schlüssel.

1. Öffnen Sie den Bereich **Integrationen** und wählen Sie **Verknüpfung entfernen**. Bestätigen Sie den Vorgang.
2. Widerrufen Sie in der OwnSand-Konsole den API-Schlüssel, den SandRun verwendet hat.

SandRun löscht die Sandboxes, bevor die Verknüpfung entfernt wird. Wenn ein Gerät offline ist, kann das Entfernen mit einer Meldung fehlschlagen, dass die Löschung noch aussteht. Versuchen Sie es erneut, sobald das Gerät wieder online ist.

Ihre Runner-Profile, GitHub-Installationen und Agenten-Integrationen bleiben erhalten. Profile, die eine Vorlage verwenden, behalten die Vorlagen-ID der bisherigen OwnSand-Organisation. Passen Sie diese Profile daher an, bevor Sie eine neue Verknüpfung verwenden.

## So nutzt SandRun die Geräte

- OwnSand wählt für jeden Runner das Gerät aus. SandRun kann kein Gerät anhand seines Namens auswählen.
- SandRun berücksichtigt die Ressourcen aller Sandboxes in der OwnSand-Organisation, auch derjenigen, die von Personen oder anderen Programmen erstellt wurden. SandRun löscht niemals Sandboxes, die es nicht selbst erstellt hat.
- Die Gerätelimits und die vCPU-Überbuchung ändern Sie in der OwnSand-Konsole. SandRun zeigt sie auf der Seite **Übersicht** unter **Gerätepool** an.
- Die Sandboxes der Runner tragen in OwnSand die Labels `sandrun.organization-id`, `sandrun.runner-id` und `sandrun.runner-profile-id`.

**Warnung:** Mitglieder der OwnSand-Organisation können in jeder Sandbox Befehle ausführen, auch in den Sandboxes der SandRun-Runner. Gewähren Sie nur Personen Zugriff auf OwnSand, die alle Aufgaben einsehen dürfen.

## Nächste Schritte

- [Runner-Images](/de/guide/sandrun/images)
- [Runner-Profile](/de/guide/sandrun/profiles)
