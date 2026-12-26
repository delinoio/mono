# Runner-Profile

Ein Runner-Profil beschreibt eine Art von Runner. SandRun verwendet es, um Sandboxes für Jobs und Sitzungen zu erstellen. Sie benötigen für jede Kombination aus Workload, Image und Größe ein eigenes Profil.

Inhaber und Administratoren können Profile erstellen, ändern und löschen. Alle Mitglieder können sie einsehen.

## Profil erstellen

1. Öffnen Sie **Runner-Profile** in der SandRun-Konsole und wählen Sie **Runner-Profil erstellen**.
2. Füllen Sie die in der Tabelle erläuterten Felder aus.
3. Wählen Sie **Profil erstellen**.

| Feld                                                  | Standardwert                   | Regeln und Auswirkungen                                                                                                                                                                                                              |
| ----------------------------------------------------- | ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **Name**                                              | —                              | 1 bis 40 Zeichen aus Kleinbuchstaben, Ziffern und einzelnen Bindestrichen. Der Name ist innerhalb der Organisation eindeutig. Ein Profil für GitHub-Jobs erhält das Label `sandrun-<name>`.                                          |
| **Workload-Typ**                                      | **GitHub-Job**                 | **GitHub-Job**, **Agentensitzung** oder **Entwicklungssitzung**. Sie können den Typ später nicht mehr ändern.                                                                                                                        |
| **Agentenintegration**                                | —                              | Nur für Agentensitzungen: das Anbieterkonto, für das dieses Profil verwendet wird. Sie können es später nicht mehr ändern.                                                                                                           |
| **Gastbetriebssystem**                                | **Linux**                      | **Linux** oder **macOS**. Sie können kein Profil für Windows speichern.                                                                                                                                                              |
| **Arbeitsverzeichnispfad**                            | —                              | Nur für Entwicklungssitzungen: der absolute Pfad zum Verzeichnis im Gastsystem, in das Ihre Dateien übertragen werden, z. B. `/root/work`. Befehle starten in diesem Verzeichnis. SandRun erstellt es, falls es nicht vorhanden ist. |
| **Quelle**                                            | OwnSand-Basisimage             | **OwnSand-Basisimage des Gastbetriebssystems** oder **OwnSand-Vorlage**. Siehe [Runner-Images](/de/guide/sandrun/images).                                                                                                            |
| **Vorlagen-ID**                                       | —                              | Die ID einer OwnSand-Vorlage mit demselben Gastbetriebssystem.                                                                                                                                                                       |
| **vCPUs**                                             | `2`                            | 1 bis 1024                                                                                                                                                                                                                           |
| **Arbeitsspeicher (MiB)**                             | `4096`                         | 1 bis 16777216                                                                                                                                                                                                                       |
| **Festplattenspeicher (GiB)**                         | `32`                           | 1 bis 1048576, mindestens jedoch die Festplattengröße des Images oder der Vorlage                                                                                                                                                    |
| **Leerlauf-TTL (Minuten)**                            | `30`                           | Größer als null und nicht länger als die maximale TTL                                                                                                                                                                                |
| **Maximale TTL (Stunden)**                            | `6`                            | Größer als null, höchstens 168 Stunden (7 Tage)                                                                                                                                                                                      |
| **Maximale Wartezeit in der Warteschlange (Minuten)** | `60`                           | Größer als null, höchstens 1440 Minuten (24 Stunden)                                                                                                                                                                                 |
| **Priorität**                                         | Standardwert des Workload-Typs | **Hoch**, **Normal** oder **Niedrig**. Der Standardwert ist **Hoch** für GitHub-Jobs und **Normal** für Agenten- und Entwicklungssitzungen.                                                                                          |
| **Anzahl vorgehaltener Runner**                       | `0`                            | 0 bis 10 Runner, die auf Arbeit warten                                                                                                                                                                                               |

Der Netzwerkmodus ist immer **Nur ausgehend**. Ein Runner kann eine Verbindung zum Internet herstellen, aber nicht zum Gerät oder dessen lokalem Netzwerk.

Die Ressourcen müssen außerdem innerhalb der Grenzen mindestens eines Geräts liegen. Wenn kein Gerät das Profil jemals ausführen kann, enden die zugehörigen Anfragen mit **Kein geeignetes Gerät**.

## Zeitlimits

- Die **maximale TTL** ist die längstmögliche Lebensdauer einer Sandbox. Sie beginnt mit der Erstellung der Sandbox und umfasst sowohl die Vorbereitung als auch die Wartezeit eines vorgehaltenen Runners. Wenn sie abläuft, löscht OwnSand die Sandbox und die darin ausgeführte Arbeit wird beendet. Stellen Sie einen Wert ein, der länger ist als der längste Job oder die längste Sitzung.
- Die **Leerlauf-TTL** sorgt dafür, dass eine Sandbox gelöscht wird, in der nichts ausgeführt wird. Ein laufender Job, Agent oder Befehl hält die Sandbox aktiv. Bei einer Entwicklungssitzung beginnt die Frist mit jedem Befehl und jeder Dateiübertragung von neuem.
- Die **maximale Wartezeit in der Warteschlange** gibt an, wie lange eine Anfrage höchstens auf einen Runner wartet. Danach endet die Anfrage mit **Abgelaufen**.

## Priorität

SandRun startet wartende Anfragen mit höherer Priorität zuerst. Anfragen mit derselben Priorität starten in der Reihenfolge ihres Eingangs. Eine Anfrage behält die Priorität, die das Profil zum Zeitpunkt des Eingangs der Anfrage hatte. SandRun unterbricht niemals laufende Arbeit zugunsten einer Anfrage mit höherer Priorität. Siehe [Warteschlange und Runner](/de/guide/sandrun/queue).

## Vorgehaltene Runner

Ein vorgehaltener Runner ist eine Sandbox, die bereits einsatzbereit ist, bevor Arbeit eintrifft. Dadurch entfällt bei der ersten Anfrage die Wartezeit für das Erstellen einer Sandbox und das Installieren von Programmen.

- SandRun startet vorgehaltene Runner nur, wenn keine Anfrage auf freie Kapazitäten wartet.
- Wenn eine andere Anfrage die Kapazitäten benötigt, löscht SandRun einen vorgehaltenen Runner des Profils mit der niedrigsten Priorität.
- Ein vorgehaltener Runner belegt während der Wartezeit seine vCPUs, seinen Arbeitsspeicher und seinen Festplattenspeicher auf dem Gerät.
- Bei einem Profil für GitHub-Jobs hält SandRun die festgelegte Anzahl von Runnern für jede verbundene GitHub-Organisation vor. Bei zwei Organisationen und einer festgelegten Anzahl von 2 werden bis zu 4 Runner vorgehalten.
- Wenn ein vorgehaltener Runner ein Zeitlimit erreicht, löscht OwnSand ihn und SandRun erstellt einen neuen. Ein Job, den ein vorgehaltener Runner kurz vor Ablauf seiner maximalen TTL übernimmt, erhält keine zusätzliche Zeit. Wählen Sie für Profile mit vorgehaltenen Runnern eine lange maximale TTL.
- Wenn eine Agentenintegration mehrere Profile hat, erhält nur das älteste Profil Anfragen. Legen Sie für die anderen Profile keine vorgehaltenen Runner fest.

Wenn ein vorgehaltener Runner nicht starten kann, wartet SandRun und versucht es erneut. Wenn OwnSand die Sandbox dreimal hintereinander ablehnt, etwa weil die Vorlage nicht existiert, stellt SandRun die Versuche ein. Speichern Sie das Profil erneut, nachdem Sie es korrigiert haben.

## Beispiele

| Verwendungszweck                         | Workload-Typ        | Quelle                | Ressourcen                 | Leerlauf-TTL | Maximale TTL | Wartezeit in der Warteschlange | Priorität | Vorgehaltene Runner |
| ---------------------------------------- | ------------------- | --------------------- | -------------------------- | ------------ | ------------ | ------------------------------ | --------- | ------------------- |
| Prüfungen für Pull Requests              | GitHub-Job          | Vorlage `linux-ci`    | 4 vCPUs, 8192 MiB, 40 GiB  | 30 Min.      | 12 Std.      | 60 Min.                        | Hoch      | 1                   |
| Nächtliche Builds, die warten können     | GitHub-Job          | Vorlage `linux-ci`    | 8 vCPUs, 16384 MiB, 80 GiB | 30 Min.      | 12 Std.      | 1440 Min.                      | Niedrig   | 0                   |
| Cursor-Sitzungen                         | Agentensitzung      | Vorlage `linux-agent` | 4 vCPUs, 8192 MiB, 40 GiB  | 60 Min.      | 24 Std.      | 60 Min.                        | Normal    | 1                   |
| macOS-Builds von einem Linux-Rechner aus | Entwicklungssitzung | Vorlage `macos-dev`   | 4 vCPUs, 8192 MiB, 80 GiB  | 60 Min.      | 8 Std.       | 30 Min.                        | Normal    | 0                   |

## Profil ändern

Wählen Sie auf der Seite **Runner-Profile** die Option **Bearbeiten**. Änderungen gelten für Runner, die nach der Änderung starten. Laufende Arbeiten behalten ihre Einstellungen und wartende Anfragen ihre Priorität.

Wenn Sie den Namen eines Profils für GitHub-Jobs ändern, ändert sich auch dessen Label. Ändern Sie gleichzeitig `runs-on` in Ihren Workflows. SandRun entfernt die wartenden Runner mit dem alten Label. Solange ein alter Runner noch einen Job abschließt, können Sie den alten Namen nicht für ein anderes Profil verwenden.

## Profil löschen

Wählen Sie **Löschen** und bestätigen Sie die Auswahl. SandRun beendet die wartenden Anfragen des Profils mit **Abgebrochen** und **Profil gelöscht** und löscht die vorgehaltenen und wartenden Runner des Profils. Ausgelastete Runner schließen ihre Arbeit ab.
