# Runner-Profile

Ein Runner-Profil beschreibt eine Art von Runner. SandRun verwendet es, um Sandboxes für Jobs und Sitzungen zu erstellen. Für jede Kombination aus Workload, Image und Größe benötigen Sie ein eigenes Profil.

Inhaber und Administratoren können Profile erstellen, ändern und löschen. Alle Mitglieder können sie einsehen.

## Profil erstellen

1. Öffnen Sie in der SandRun-Konsole **Runner-Profile** und wählen Sie **Runner-Profil erstellen**.
2. Füllen Sie die in der Tabelle erläuterten Felder aus.
3. Wählen Sie **Profil erstellen**.

| Feld                                                  | Standardwert                   | Regeln und Auswirkungen                                                                                                                                                                                                                           |
| ----------------------------------------------------- | ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Name**                                              | —                              | 1 bis 40 Zeichen aus Kleinbuchstaben, Ziffern und einzelnen Bindestrichen. Der Name muss innerhalb der Organisation eindeutig sein. Ein Profil für GitHub-Jobs erhält das Label `sandrun-<name>`.                                                 |
| **Workload-Typ**                                      | **GitHub-Job**                 | **GitHub-Job**, **Agentensitzung** oder **Entwicklungssitzung**. Der Typ lässt sich später nicht mehr ändern.                                                                                                                                     |
| **Agentenintegration**                                | —                              | Nur für Agentensitzungen: das Anbieterkonto, für das dieses Profil verwendet wird. Das Konto lässt sich später nicht mehr ändern.                                                                                                                 |
| **Gastbetriebssystem**                                | **Linux**                      | **Linux** oder **macOS**. Sie können kein Profil für Windows speichern.                                                                                                                                                                           |
| **Pfad zum Arbeitsbereich**                           | —                              | Nur für Entwicklungssitzungen: der absolute Pfad zum Verzeichnis im Gastsystem, in das Ihre Dateien übertragen werden, z. B. `/root/work`. Befehle werden in diesem Verzeichnis gestartet. SandRun erstellt es, wenn es noch nicht vorhanden ist. |
| **Quelle**                                            | OwnSand-Basis-Image            | **OwnSand-Basis-Image für das Gastbetriebssystem** oder **OwnSand-Vorlage**. Siehe [Runner-Images](/de/guide/sandrun/images).                                                                                                                     |
| **Vorlagen-ID**                                       | —                              | Die ID einer OwnSand-Vorlage mit demselben Gastbetriebssystem.                                                                                                                                                                                    |
| **vCPUs**                                             | `2`                            | 1 bis 1024                                                                                                                                                                                                                                        |
| **Arbeitsspeicher (MiB)**                             | `4096`                         | 1 bis 16777216                                                                                                                                                                                                                                    |
| **Festplattenspeicher (GiB)**                         | `32`                           | 1 bis 1048576, mindestens jedoch die Festplattengröße des Images oder der Vorlage                                                                                                                                                                 |
| **Maximale Leerlaufdauer (Minuten)**                  | `30`                           | Größer als null und nicht länger als die maximale TTL. Ohne maximale TTL höchstens 10080 Minuten (7 Tage)                                                                                                                                         |
| **Maximale Lebensdauer (Stunden)**                    | `6`                            | Größer als null, höchstens 168 Stunden (7 Tage). Lassen Sie das Feld leer, wenn Entwicklungssitzungen keine maximale Lebensdauer haben sollen                                                                                                     |
| **Maximale Wartezeit in der Warteschlange (Minuten)** | `60`                           | Größer als null, höchstens 1440 Minuten (24 Stunden)                                                                                                                                                                                              |
| **Priorität**                                         | Standardwert des Workload-Typs | **Hoch**, **Normal** oder **Niedrig**. Der Standardwert ist **Hoch** für GitHub-Jobs und **Normal** für Agenten- und Entwicklungssitzungen.                                                                                                       |
| **Anzahl vorgehaltener Sandboxes**                    | `0`                            | 0 bis 10 Runner, die auf Arbeit warten                                                                                                                                                                                                            |

Der Netzwerkmodus ist immer **Nur ausgehend**. Ein Runner kann eine Verbindung zum Internet herstellen, aber nicht zum Gerät oder zu dessen lokalem Netzwerk.

Die Ressourcenanforderungen müssen außerdem innerhalb der Grenzwerte mindestens eines Geräts liegen. Wenn kein Gerät das Profil überhaupt ausführen kann, enden die zugehörigen Anfragen mit dem Status **Kein geeignetes Gerät**.

## Zeitlimits

- **Maximale TTL** ist die maximale Lebensdauer einer Sandbox. Sie beginnt mit der Erstellung der Sandbox und umfasst auch die Vorbereitungszeit und die Wartezeit eines vorgewärmten Runners. Nach Ablauf löscht OwnSand die Sandbox und die darin ausgeführte Arbeit wird beendet. Wählen Sie einen Wert, der länger ist als Ihr längster Job oder Ihre längste Sitzung. Nur ein Profil für Entwicklungssitzungen kann ohne maximale TTL angelegt werden. Seine Sitzungen bestehen, bis jemand sie löscht, ihre Leerlauf-TTL abläuft oder sie fehlschlagen.
- **Leerlauf-TTL** legt fest, nach welcher Zeit eine Sandbox gelöscht wird, in der nichts ausgeführt wird. Ein laufender Job, Agent oder Befehl hält die Sandbox aktiv. Bei einer Entwicklungssitzung beginnt die Frist mit jedem Befehl und jeder Dateiübertragung von vorn. Während eine Entwicklungssitzung pausiert ist, läuft die Frist nicht weiter.
- **Maximale Wartezeit in der Warteschlange** ist die längste Zeit, die eine Anfrage auf einen Runner wartet. Danach endet die Anfrage mit dem Status **Abgelaufen**. Bei Claude Code beträgt die Wartezeit höchstens 15 Minuten, auch wenn im Profil ein höherer Wert festgelegt ist.

## Priorität

SandRun startet wartende Anfragen mit höherer Priorität zuerst. Anfragen mit derselben Priorität werden in der Reihenfolge ihres Eingangs gestartet. Eine Anfrage behält die Priorität bei, die das Profil zum Zeitpunkt ihres Eingangs hatte. SandRun unterbricht laufende Arbeit niemals zugunsten einer Anfrage mit höherer Priorität. Siehe [Warteschlange und Runner](/de/guide/sandrun/queue).

## Vorgewärmte Runner

Ein vorgewärmter Runner ist eine Sandbox, die bereits einsatzbereit ist, bevor Arbeit eintrifft. Bei der ersten Anfrage entfällt dadurch die Wartezeit für das Erstellen einer Sandbox und die Installation von Programmen.

- SandRun startet vorgewärmte Runner nur, wenn keine Anfrage auf freie Kapazität wartet.
- Wenn eine andere Anfrage die Kapazität benötigt, löscht SandRun einen vorgewärmten Runner des Profils mit der niedrigsten Priorität.
- Ein vorgewärmter Runner belegt während der Wartezeit seine vCPUs, seinen Arbeitsspeicher und seinen Festplattenspeicher auf dem Gerät.
- Bei einem Profil für GitHub-Jobs hält SandRun die Anzahl vorgehaltener Sandboxes für jede verbundene GitHub-Organisation bereit. Bei zwei Organisationen und einer Anzahl von 2 gibt es bis zu 4 vorgewärmte Runner.
- Wenn ein vorgewärmter Runner ein Zeitlimit erreicht, löscht OwnSand ihn und SandRun erstellt einen neuen. Ein Job, den ein vorgewärmter Runner kurz vor Ablauf seiner maximalen TTL übernimmt, erhält keine zusätzliche Zeit. Legen Sie für Profile mit vorgewärmten Runnern eine lange maximale TTL fest.
- Wenn eine Agenten-Integration mehrere Profile hat, erhält nur das älteste Profil Anfragen. Legen Sie für die anderen Profile keine vorgewärmten Runner fest.

Wenn ein vorgewärmter Runner nicht starten kann, wartet SandRun und versucht es erneut. Wenn OwnSand die Sandbox dreimal hintereinander ablehnt, etwa weil die Vorlage nicht existiert, stellt SandRun die Versuche ein. Korrigieren Sie das Profil und speichern Sie es erneut.

## Beispiele

| Verwendung                               | Workload-Typ        | Quelle                | Ressourcen                 | Leerlauf-TTL | Maximale TTL | Wartezeit in der Warteschlange | Priorität | Anzahl vorgehaltener Sandboxes |
| ---------------------------------------- | ------------------- | --------------------- | -------------------------- | ------------ | ------------ | ------------------------------ | --------- | ------------------------------ |
| Prüfungen für Pull Requests              | GitHub-Job          | Vorlage `linux-ci`    | 4 vCPUs, 8192 MiB, 40 GiB  | 30 Min.      | 12 Std.      | 60 Min.                        | Hoch      | 1                              |
| Nächtliche Builds, die warten können     | GitHub-Job          | Vorlage `linux-ci`    | 8 vCPUs, 16384 MiB, 80 GiB | 30 Min.      | 12 Std.      | 1440 Min.                      | Niedrig   | 0                              |
| Claude Code-Sitzungen                    | Agentensitzung      | Vorlage `linux-agent` | 4 vCPUs, 8192 MiB, 40 GiB  | 60 Min.      | 24 Std.      | 15 Min.                        | Normal    | 1                              |
| macOS-Builds von einem Linux-Rechner aus | Entwicklungssitzung | Vorlage `macos-dev`   | 4 vCPUs, 8192 MiB, 80 GiB  | 60 Min.      | 8 Std.       | 30 Min.                        | Normal    | 0                              |

## Profil ändern

Wählen Sie auf der Seite **Runner-Profile** die Option **Bearbeiten**. Änderungen gelten nur für Runner, die danach starten. Für laufende Arbeit bleiben die bisherigen Einstellungen erhalten, und wartende Anfragen behalten ihre Priorität.

Wenn Sie den Namen eines Profils für GitHub-Jobs ändern, ändert sich auch das zugehörige Label. Passen Sie gleichzeitig `runs-on` in Ihren Workflows an. SandRun entfernt die wartenden Runner mit dem alten Label. Solange ein alter Runner noch einen Job abschließt, können Sie den alten Namen nicht für ein anderes Profil verwenden.

## Profil löschen

Wählen Sie **Löschen** und bestätigen Sie den Vorgang. SandRun beendet die wartenden Anfragen des Profils mit dem Status **Abgebrochen** und dem Grund **Profil gelöscht** und löscht die vorgewärmten und wartenden Runner des Profils. Beschäftigte Runner schließen ihre Arbeit noch ab.
