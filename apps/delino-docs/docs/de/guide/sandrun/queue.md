# Warteschlange und Runner

SandRun hat für jede Organisation eine eigene Warteschlange. GitHub-Jobs und Entwicklungssitzungen warten dort gemeinsam. Auf dieser Seite erfahren Sie, wie die Reihenfolge in der Warteschlange festgelegt wird, welche Zustände Anfragen und Runner haben können und aus welchen Gründen sie enden.

## Wo Sie die Aufgaben sehen können

Sitzungen, die ein anderes Produkt in Ihrem Auftrag startet, finden Sie unter [SandCrew-Sitzungen](/de/guide/sandcrew/sessions) oder [SandFlow-Ausführungen](/de/guide/sandflow/runs). Diese Sitzungen nutzen dieselben Gerätekapazitäten, erscheinen aber weder in der Warteschlange von SandRun noch in der Liste der Entwicklungssitzungen.

| Seite in der Konsole      | Inhalt                                                                                                                                                                 |
| ------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Übersicht**             | Die wartenden Anfragen in der Reihenfolge der Warteschlange, die Runner nach Zustand und die Ressourcen der einzelnen Geräte. Die Seite wird automatisch aktualisiert. |
| **Anfragen**              | Alle Anfragen mit Filtern für Art, Runner-Profil und Zustand. Wählen Sie **Beendete Anfragen anzeigen**, um den Verlauf zu sehen.                                      |
| **Runner**                | Alle Runner mit dem jeweiligen Gerät. Wählen Sie **Beendete Runner anzeigen**, um den Verlauf zu sehen.                                                                |
| **Entwicklungssitzungen** | Die Entwicklungssitzungen aller Mitglieder                                                                                                                             |

SandRun bewahrt beendete Anfragen und Runner mindestens 30 Tage lang auf.

## Reihenfolge in der Warteschlange

1. SandRun startet zuerst die Anfrage mit der höchsten Priorität. Bei gleicher Priorität kommt die älteste Anfrage zuerst an die Reihe. Die Priorität ist im Runner-Profil festgelegt.
2. Wenn für das Profil ein vorgewärmter Runner bereitsteht, wird er der Anfrage zugewiesen.
3. Andernfalls fordert SandRun bei OwnSand eine neue Sandbox an. OwnSand wählt ein Gerät aus, das das Gastsystem unterstützt und über genügend freie vCPUs, Arbeitsspeicher und Festplattenspeicher verfügt.
4. Wenn kein Gerät über genügend freie Ressourcen verfügt, wartet die Anfrage. SandRun löscht einen vorgewärmten Runner eines anderen Profils, sofern einer vorhanden ist, um Kapazität freizugeben.
5. SandRun fährt dann mit der nächsten Anfrage fort. So kann eine kleine Anfrage vor einer großen starten, für die die verfügbaren Ressourcen nicht ausreichen.

SandRun hält laufende Aufgaben niemals zugunsten einer anderen Anfrage an. Sobald ein Runner endet, mindestens aber alle 15 Sekunden, versucht SandRun erneut, wartende Anfragen zu starten.

Eine große Anfrage kann lange warten, während kleine Anfragen die freie Kapazität nutzen. Um das zu vermeiden, geben Sie der großen Anfrage eine höhere Priorität oder reservieren Sie über die Limits in OwnSand ein Gerät für sie.

## Zustände einer Anfrage

| Zustand                    | Bedeutung                                                                                                                                                                                                                                            |
| -------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **In der Warteschlange**   | Die Anfrage wartet auf einen Runner. Ein GitHub-Job bleibt in diesem Zustand, bis GitHub den Job einem Runner zuweist.                                                                                                                               |
| **Wird gestartet**         | Eine Entwicklungssitzung hat eine Sandbox und SandRun bereitet sie vor.                                                                                                                                                                              |
| **Läuft**                  | Der Job oder die Sitzung läuft.                                                                                                                                                                                                                      |
| **Wird pausiert**          | SandRun pausiert eine Entwicklungssitzung.                                                                                                                                                                                                           |
| **Pausiert**               | Der Inhaber hat die Entwicklungssitzung pausiert. Sie befindet sich nicht in der Warteschlange.                                                                                                                                                      |
| **Wartet auf Fortsetzung** | Der Inhaber hat die Fortsetzung der Entwicklungssitzung angefordert. Sie wartet in der Warteschlange auf das Gerät, auf dem sich ihre Sandbox befindet.                                                                                              |
| **Wird fortgesetzt**       | Die Entwicklungssitzung wird fortgesetzt.                                                                                                                                                                                                            |
| **Beendet**                | Die Aufgabe ist beendet. SandRun zeigt nicht an, ob ein GitHub-Job erfolgreich war.                                                                                                                                                                  |
| **Abgebrochen**            | Die Anfrage wurde vor dem Start durch einen Benutzer, die Quelle der Aufgabe oder das Entfernen einer Einstellung beendet.                                                                                                                           |
| **Abgelaufen**             | Die Anfrage hat länger als die maximale Wartezeit in der Warteschlange gewartet. Eine Entwicklungssitzung, deren Fortsetzung angefordert wurde, läuft nicht ab. Nach Ablauf der maximalen Wartezeit wechselt sie wieder in den Zustand **Pausiert**. |
| **Fehlgeschlagen**         | Der Runner konnte nicht gestartet werden oder ging verloren.                                                                                                                                                                                         |

## Gründe für das Ende einer Anfrage

| Grund für das Ende                                   | Ursache                                                                                              | Was Sie tun können                                                                                                        |
| ---------------------------------------------------- | ---------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| **Abgeschlossen**                                    | Der Job oder die Sitzung wurde regulär beendet.                                                      | —                                                                                                                         |
| **Von der Quelle abgebrochen**                       | GitHub hat die Aufgabe vor dem Start abgebrochen.                                                    | —                                                                                                                         |
| **Vom Benutzer abgebrochen**                         | Ein Inhaber, ein Administrator oder der Inhaber der Entwicklungssitzung hat die Anfrage abgebrochen. | —                                                                                                                         |
| **Maximale Wartezeit in der Warteschlange erreicht** | Auf keinem Gerät war rechtzeitig Kapazität frei.                                                     | Erhöhen Sie die maximale Wartezeit in der Warteschlange oder die Priorität oder stellen Sie zusätzliche Kapazität bereit. |
| **Kein geeignetes Gerät**                            | Kein Gerät kann das Profil ausführen, selbst wenn es nicht ausgelastet ist.                          | Vergleichen Sie das Gastsystem, das Image und den Ressourcenbedarf des Profils mit Ihren Geräten und deren Limits.        |
| **Runner-Start fehlgeschlagen**                      | Drei Versuche, einen Runner zu starten, sind fehlgeschlagen.                                         | Testen Sie das Image. Siehe [Runner-Images](/de/guide/sandrun/images).                                                    |
| **Runner verloren**                                  | Die Sandbox wurde unerwartet beendet.                                                                | Prüfen Sie beim Runner den **Grund für das Ende**. Falls ein Zeitlimit erreicht wurde, erhöhen Sie die maximale TTL.      |
| **Profil gelöscht**                                  | Jemand hat das Runner-Profil gelöscht.                                                               | Erstellen Sie das Profil erneut und starten Sie die Aufgabe neu.                                                          |
| **Integration entfernt**                             | Die GitHub-Installation wurde entfernt oder ausgesetzt.                                              | Stellen Sie die Verbindung wieder her und starten Sie die Aufgabe neu.                                                    |
| **Sitzung gelöscht**                                 | Jemand hat die Entwicklungssitzung oder ihren Runner gelöscht.                                       | —                                                                                                                         |
| **Sitzungs-TTL abgelaufen**                          | Die Entwicklungssitzung hat ihre Inaktivitäts-TTL oder ihre maximale TTL erreicht.                   | Erhöhen Sie die Zeitlimits des Profils.                                                                                   |
| **Wiederherstellung fehlgeschlagen**                 | OwnSand konnte die pausierte Entwicklungssitzung nicht wiederherstellen.                             | Erstellen Sie eine neue Sitzung.                                                                                          |
| **Mitglied entfernt**                                | Der Inhaber der Entwicklungssitzung hat die Organisation verlassen.                                  | —                                                                                                                         |

Wenn der Start eines Runners fehlschlägt, löscht SandRun die Sandbox und stellt die Anfrage an ihrer bisherigen Position wieder in die Warteschlange. Nach dem dritten fehlgeschlagenen Versuch endet die Anfrage.

## Zustände eines Runners

| Zustand                | Bedeutung                                                                                                   |
| ---------------------- | ----------------------------------------------------------------------------------------------------------- |
| **Wird erstellt**      | OwnSand erstellt die Sandbox. SandRun wartet höchstens 30 Minuten.                                          |
| **Wird vorbereitet**   | SandRun installiert das Runner-Programm oder erstellt den Arbeitsbereich einer Entwicklungssitzung.         |
| **Vorgewärmt**         | Der Runner ist bereit und hat keine Aufgabe.                                                                |
| **Wartet auf Aufgabe** | Das Runner-Programm ist verbunden und wartet auf seinen Job oder seine Sitzung.                             |
| **Beschäftigt**        | Der Runner bearbeitet eine Anfrage.                                                                         |
| **Wird gelöscht**      | SandRun löscht die Sandbox. Wenn das Gerät offline ist, fährt SandRun fort, sobald es wieder verfügbar ist. |
| **Gelöscht**           | Die Sandbox wurde gelöscht.                                                                                 |
| **Fehlgeschlagen**     | Der Start ist fehlgeschlagen oder die Sandbox wurde beendet, ohne dass SandRun dies angefordert hat.        |

Gründe für das Ende eines Runners:

| Grund für das Ende                                     | Ursache                                                                                                                                                                                                                                                     |
| ------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Aufgabe beendet**                                    | Der Job oder die Sitzung wurde beendet.                                                                                                                                                                                                                     |
| **Überschüssig**                                       | Im Pool gab es mehr wartende Runner als wartende Jobs, beispielsweise nachdem Sie einen Workflow abgebrochen haben.                                                                                                                                         |
| **Kapazität des vorgewärmten Runners zurückgefordert** | SandRun benötigte die Kapazität eines vorgewärmten Runners.                                                                                                                                                                                                 |
| **Vom Benutzer gelöscht**                              | Ein Inhaber oder Administrator hat den Runner gelöscht oder ein Benutzer hat die Entwicklungssitzung gelöscht.                                                                                                                                              |
| **Start fehlgeschlagen**                               | Die Sandbox oder das Runner-Programm konnte nicht gestartet werden.                                                                                                                                                                                         |
| **Sandbox beendet**                                    | OwnSand hat die Sandbox beendet. Der Text in Klammern gibt den Grund aus OwnSand an: `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (die Sandbox befindet sich nicht mehr auf dem Gerät), `CREATE_FAILED` oder `RESTORE_FAILED`. |
| **Bereinigung**                                        | SandRun hat den Runner entfernt, weil sein Profil, seine Integration oder seine Anfrage nicht mehr existiert.                                                                                                                                               |

## Eine Anfrage abbrechen

Inhaber und Administratoren können eine Anfrage im Zustand **In der Warteschlange** abbrechen. Öffnen Sie **Anfragen**, wählen Sie in der Zeile der Anfrage **Abbrechen** und bestätigen Sie mit **Anfrage abbrechen**.

- **GitHub-Job:** Der Job bleibt in der Warteschlange von GitHub, bis GitHub ihn nach 24 Stunden beendet. Brechen Sie den Workflow auch in GitHub ab.
- **Entwicklungssitzung:** Die Sitzung endet. Ihr Inhaber kann sie auch mit `delino sandrun session delete` löschen.

Eine bereits gestartete Anfrage können Sie nicht abbrechen. Brechen Sie stattdessen den Job in GitHub ab, löschen Sie die Entwicklungssitzung oder löschen Sie den Runner.

## Einen Runner löschen

Inhaber und Administratoren können einen Runner auf der Seite **Runner** löschen. Die darin ausgeführte Aufgabe wird sofort gestoppt und alle Dateien des Runners gehen verloren. Nutzen Sie diese Möglichkeit, wenn ein Job nicht mehr reagiert. Wenn Sie einen vorgewärmten Runner löschen, erstellt SandRun einen neuen.

## Gerätepool

Der Bereich **Gerätepool** auf der Seite **Übersicht** zeigt für jedes Gerät die genutzte und die zulässige Anzahl an vCPUs, den genutzten und den zulässigen Arbeits- und Festplattenspeicher sowie die Anzahl der SandRun-Runner nach Zustand an. Die genutzten Ressourcen umfassen alle Sandboxes der OwnSand-Organisation. Wenn das vCPU-Limit über der Anzahl der vCPUs liegt, nutzt das Gerät eine Überbuchung. Ändern Sie die Limits in der [OwnSand-Konsole](https://console.delino.io/products/ownsand).

## Nächste Schritte

- [Runner-Profile](/de/guide/sandrun/profiles)
- [Fehlerbehebung](/de/guide/sandrun/troubleshooting)
