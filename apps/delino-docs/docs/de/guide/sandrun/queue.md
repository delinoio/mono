# Warteschlange und Runner

SandRun hat für jede Organisation eine eigene Warteschlange. GitHub-Jobs, Agentensitzungen und Entwicklungssitzungen warten darin gemeinsam. Diese Seite erklärt die Reihenfolge in der Warteschlange, die Zustände von Anfragen und Runnern und die Gründe, aus denen sie enden.

## Wo Sie die Aufgaben sehen

| Seite in der Konsole      | Inhalt                                                                                                                                                                 |
| ------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Übersicht**             | Die wartenden Anfragen in der Reihenfolge der Warteschlange, die Runner nach Zustand und die Ressourcen der einzelnen Geräte. Die Seite wird automatisch aktualisiert. |
| **Anfragen**              | Alle Anfragen mit Filtern für Typ, Runner-Profil und Zustand. Wählen Sie **Beendete Anfragen anzeigen**, um den Verlauf zu sehen.                                      |
| **Runner**                | Alle Runner mit dem jeweiligen Gerät. Wählen Sie **Beendete Runner anzeigen**, um den Verlauf zu sehen.                                                                |
| **Entwicklungssitzungen** | Die Entwicklungssitzungen aller Mitglieder                                                                                                                             |

SandRun bewahrt beendete Anfragen und Runner mindestens 30 Tage lang auf.

## Reihenfolge in der Warteschlange

1. SandRun startet zuerst die Anfrage mit der höchsten Priorität. Bei gleicher Priorität kommt die älteste Anfrage zuerst. Die Priorität ergibt sich aus dem Runner-Profil.
2. Wenn das Profil einen einsatzbereiten vorgewärmten Runner hat, erhält ihn die Anfrage.
3. Andernfalls fordert SandRun bei OwnSand eine neue Sandbox an. OwnSand wählt ein Gerät aus, das das Gastsystem unterstützt und über genügend freie vCPUs, Arbeitsspeicher und Festplattenspeicher verfügt.
4. Wenn kein Gerät genügend freie Ressourcen hat, wartet die Anfrage. SandRun löscht einen vorgewärmten Runner eines anderen Profils, sofern einer vorhanden ist, um Kapazität freizugeben.
5. SandRun fährt dann mit der nächsten Anfrage fort. Eine kleine Anfrage kann daher vor einer großen starten, für die die freien Ressourcen nicht ausreichen.

SandRun beendet niemals laufende Aufgaben zugunsten einer anderen Anfrage. Es versucht wartende Anfragen erneut, sobald ein Runner endet, mindestens jedoch alle 15 Sekunden.

Eine große Anfrage kann lange warten, während kleine Anfragen die freie Kapazität nutzen. Um das zu vermeiden, geben Sie ihr eine höhere Priorität oder reservieren Sie über die Limits in OwnSand ein Gerät für sie.

## Zustände einer Anfrage

| Zustand                    | Bedeutung                                                                                                                                                                                                          |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **In der Warteschlange**   | Die Anfrage wartet auf einen Runner. Ein GitHub-Job bleibt in diesem Zustand, bis GitHub den Job einem Runner zuweist.                                                                                             |
| **Wird gestartet**         | Eine Agenten- oder Entwicklungssitzung hat eine Sandbox, die SandRun gerade vorbereitet.                                                                                                                           |
| **Läuft**                  | Der Job oder die Sitzung läuft.                                                                                                                                                                                    |
| **Wird pausiert**          | SandRun pausiert eine Entwicklungssitzung.                                                                                                                                                                         |
| **Pausiert**               | Der Inhaber hat die Entwicklungssitzung pausiert. Sie ist nicht in der Warteschlange.                                                                                                                              |
| **Wartet auf Fortsetzung** | Der Inhaber hat die Entwicklungssitzung fortgesetzt, und sie wartet in der Warteschlange auf das Gerät mit ihrer Sandbox.                                                                                          |
| **Wird fortgesetzt**       | Die Entwicklungssitzung wird fortgesetzt.                                                                                                                                                                          |
| **Beendet**                | Die Aufgabe ist beendet. SandRun zeigt nicht an, ob ein GitHub-Job erfolgreich war.                                                                                                                                |
| **Abgebrochen**            | Die Anfrage wurde vor dem Start abgebrochen, entweder durch einen Benutzer, durch die Quelle der Aufgabe oder weil eine Einstellung entfernt wurde.                                                                |
| **Abgelaufen**             | Die Anfrage hat länger als die maximal zulässige Wartezeit in der Warteschlange gewartet. Eine fortgesetzte Entwicklungssitzung läuft nicht ab. Nach Ablauf ihrer maximalen Wartezeit ist sie wieder **Pausiert**. |
| **Fehlgeschlagen**         | Der Runner konnte nicht starten oder ging verloren.                                                                                                                                                                |

## Gründe für das Ende einer Anfrage

| Beendigungsgrund                                     | Ursache                                                                                                                                                | Was Sie tun können                                                                                                 |
| ---------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------ |
| **Abgeschlossen**                                    | Der Job oder die Sitzung wurde regulär beendet.                                                                                                        | —                                                                                                                  |
| **Von der Quelle abgebrochen**                       | GitHub oder der Anbieter hat die Aufgabe vor dem Start abgebrochen.                                                                                    | —                                                                                                                  |
| **Vom Benutzer abgebrochen**                         | Ein Organisationsinhaber, ein Administrator oder der Inhaber der Entwicklungssitzung hat die Anfrage abgebrochen.                                      | —                                                                                                                  |
| **Maximale Wartezeit in der Warteschlange erreicht** | Kein Gerät hatte rechtzeitig freie Kapazität.                                                                                                          | Erhöhen Sie die maximale Wartezeit in der Warteschlange oder die Priorität oder stellen Sie mehr Kapazität bereit. |
| **Kein geeignetes Gerät**                            | Kein Gerät kann das Profil ausführen, selbst wenn es im Leerlauf ist.                                                                                  | Vergleichen Sie das Gastsystem, das Image und die Ressourcen des Profils mit Ihren Geräten und deren Limits.       |
| **Runner-Start fehlgeschlagen**                      | Drei Versuche, einen Runner zu starten, sind fehlgeschlagen.                                                                                           | Testen Sie das Image. Siehe [Runner-Images](/de/guide/sandrun/images).                                             |
| **Runner verloren**                                  | Die Sandbox wurde beendet oder das Agentenprogramm wurde mit einem Fehler abgebrochen. Dazu zählen auch Agentensitzungen, die ein Zeitlimit erreichen. | Prüfen Sie den **Beendigungsgrund** des Runners. Wenn es ein Zeitlimit ist, erhöhen Sie die maximale TTL.          |
| **Profil gelöscht**                                  | Jemand hat das Runner-Profil gelöscht.                                                                                                                 | Erstellen Sie das Profil erneut und starten Sie die Aufgabe noch einmal.                                           |
| **Integration entfernt**                             | Jemand hat die OwnSand-Verknüpfung oder die GitHub-Installation entfernt oder GitHub hat die App ausgesetzt.                                           | Stellen Sie die Verbindung wieder her und starten Sie die Aufgabe erneut.                                          |
| **Sitzung gelöscht**                                 | Jemand hat die Entwicklungssitzung oder ihren Runner gelöscht.                                                                                         | —                                                                                                                  |
| **Sitzungslebensdauer abgelaufen**                   | Die Entwicklungssitzung hat ihre Leerlauf-TTL oder ihre maximale TTL erreicht.                                                                         | Erhöhen Sie die Zeitlimits des Profils.                                                                            |
| **Wiederherstellung fehlgeschlagen**                 | OwnSand konnte die pausierte Entwicklungssitzung nicht wiederherstellen.                                                                               | Erstellen Sie eine neue Sitzung.                                                                                   |
| **Mitglied entfernt**                                | Der Inhaber der Entwicklungssitzung hat die Organisation verlassen.                                                                                    | —                                                                                                                  |

Wenn der Start eines Runners fehlschlägt, löscht SandRun die Sandbox und stellt die Anfrage an ihrer ursprünglichen Position wieder in die Warteschlange. Nach dem dritten fehlgeschlagenen Versuch endet die Anfrage.

## Zustände eines Runners

| Zustand                 | Bedeutung                                                                                                                      |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| **Wird erstellt**       | OwnSand erstellt die Sandbox. SandRun wartet höchstens 30 Minuten.                                                             |
| **Wird vorbereitet**    | SandRun installiert das Runner-Programm oder erstellt den Arbeitsbereich einer Entwicklungssitzung.                            |
| **Vorgewärmt**          | Der Runner ist einsatzbereit und hat keine Aufgabe.                                                                            |
| **Wartet auf Aufträge** | Das Runner-Programm ist verbunden und wartet auf seinen Job oder seine Sitzung.                                                |
| **Beschäftigt**         | Der Runner bearbeitet eine Anfrage.                                                                                            |
| **Wird gelöscht**       | SandRun löscht gerade die Sandbox. Wenn das Gerät offline ist, setzt SandRun den Vorgang fort, sobald es wieder verfügbar ist. |
| **Gelöscht**            | Die Sandbox wurde gelöscht.                                                                                                    |
| **Fehlgeschlagen**      | Der Start ist fehlgeschlagen oder die Sandbox wurde beendet, ohne dass SandRun dies angefordert hat.                           |

Gründe für das Ende eines Runners:

| Beendigungsgrund                    | Ursache                                                                                                                                                                                                                                                    |
| ----------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Auftrag abgeschlossen**           | Der Job oder die Sitzung wurde beendet.                                                                                                                                                                                                                    |
| **Nicht benötigt**                  | Im Pool gab es mehr wartende Runner als wartende Jobs, beispielsweise nachdem Sie einen Workflow abgebrochen haben.                                                                                                                                        |
| **Vorgewärmter Runner freigegeben** | SandRun benötigte die Kapazität eines vorgewärmten Runners.                                                                                                                                                                                                |
| **Vom Benutzer gelöscht**           | Ein Organisationsinhaber oder Administrator hat den Runner gelöscht oder ein Benutzer hat die Entwicklungssitzung gelöscht.                                                                                                                                |
| **Start fehlgeschlagen**            | Die Sandbox oder das Runner-Programm konnte nicht starten.                                                                                                                                                                                                 |
| **Sandbox beendet**                 | OwnSand hat die Sandbox beendet. Der Text in Klammern gibt den Grund in OwnSand an: `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (die Sandbox ist auf dem Gerät nicht mehr vorhanden), `CREATE_FAILED` oder `RESTORE_FAILED`. |
| **Bereinigung**                     | SandRun hat den Runner entfernt, weil das zugehörige Profil, die Integration, die Verknüpfung oder die Anfrage nicht mehr existiert.                                                                                                                       |

## Anfrage abbrechen

Organisationsinhaber und Administratoren können eine Anfrage im Zustand **In der Warteschlange** abbrechen. Öffnen Sie **Anfragen**, wählen Sie in der Zeile der Anfrage **Abbrechen** und bestätigen Sie mit **Anfrage abbrechen**.

- **GitHub-Job:** Der Job bleibt bei GitHub in der Warteschlange, bis GitHub ihn nach 24 Stunden beendet. Brechen Sie den Workflow auch bei GitHub ab.
- **Agentensitzung:** SandRun gibt die Sitzung an den Anbieter zurück und nimmt dieselbe Anfrage nicht erneut an.
- **Entwicklungssitzung:** Die Sitzung endet. Ihr Inhaber kann sie auch mit `sandrun session delete` löschen.

Eine bereits gestartete Anfrage können Sie nicht abbrechen. Brechen Sie stattdessen den Job bei GitHub ab, beenden Sie die Sitzung beim Anbieter, löschen Sie die Entwicklungssitzung oder löschen Sie den Runner.

## Runner löschen

Organisationsinhaber und Administratoren können auf der Seite **Runner** einen Runner löschen. Die darauf laufende Aufgabe wird sofort beendet und alle Dateien des Runners gehen verloren. Nutzen Sie diese Möglichkeit, wenn ein Job nicht reagiert. Wenn Sie einen vorgewärmten Runner löschen, erstellt SandRun einen neuen.

## Gerätepool

Der Bereich **Gerätepool** auf der Seite **Übersicht** zeigt für jedes Gerät die genutzten und zulässigen Ressourcen (vCPUs, Arbeitsspeicher und Festplattenspeicher) sowie die Anzahl der SandRun-Runner nach Zustand an. Die genutzten Ressourcen umfassen alle Sandboxes der OwnSand-Organisation. Wenn das vCPU-Limit die Anzahl der vCPUs übersteigt, nutzt das Gerät Overcommit. Die Limits ändern Sie in der [OwnSand-Konsole](https://ownsand.delino.io).

## Nächste Schritte

- [Runner-Profile](/de/guide/sandrun/profiles)
- [Fehlerbehebung](/de/guide/sandrun/troubleshooting)
