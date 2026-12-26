# Runner-Images

Ein Runner startet mit einem OwnSand-Image. Das Image muss die für die jeweilige Aufgabe benötigten Tools enthalten, da jeder Runner als neue Sandbox startet und SandRun diese nach Abschluss der Aufgabe löscht.

Für ein Runner-Profil gibt es zwei mögliche Quellen:

- **OwnSand-Basisimage des Gastbetriebssystems:** das Image, das Sie auf den Geräten installiert haben.
- **OwnSand-Vorlage:** der gespeicherte Datenträger einer Sandbox, in der Sie Ihre Tools installiert haben.

Das Linux-Basisimage, das Sie für OwnSand erstellen, enthält nur BusyBox. Es reicht zum Testen von Entwicklungssitzungen aus, nicht aber für GitHub Actions-Jobs, Agentensitzungen oder übliche Builds. [Stellen Sie zunächst ein umfangreicheres Linux-Image bereit](/de/guide/ownsand/larger-linux-image), beispielsweise eines von Debian oder Ubuntu. Fügen Sie dann Ihre Tools mithilfe einer Vorlage hinzu.

## Anforderungen nach Aufgabentyp

Alle Runner benötigen Internetzugriff. SandRun erstellt jede Sandbox mit ausgehendem Netzwerkzugriff.

| Aufgabe               | Das Image muss Folgendes enthalten                                                                                                                                      | SandRun installiert bei Bedarf                 |
| --------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------- |
| GitHub Actions-Jobs   | `/bin/sh`, `curl` oder `wget`, `tar` mit gzip, `sha256sum` oder `shasum`. Unter Linux: eine vom GitHub Actions-Runner unterstützte Distribution mit ihrem Paketmanager. | GitHub Actions-Runner in `/opt/actions-runner` |
| Cursor                | `/bin/sh`, `curl`, `bash`                                                                                                                                               | Cursor CLI (`agent`)                           |
| Devin                 | `/bin/sh`, `git`, `curl`, `bash`                                                                                                                                        | Devin CLI (`devin`)                            |
| Entwicklungssitzungen | `/bin/sh`, `tar`, `xargs` und die Tools Ihres Projekts                                                                                                                  | Nichts                                         |

- Wenn das Image den GitHub Actions-Runner bereits in `/opt/actions-runner` enthält, verwendet SandRun ihn. Dasselbe gilt für `agent` und `devin`, wenn sie über den `PATH` oder in `~/.local/bin` verfügbar sind.
- SandRun installiert diese Programme bei jedem Start eines Runners. Wenn Ihr Image sie bereits enthält, starten die Runner schneller und sind nicht auf den Download angewiesen.
- `curl` und `bash` sind für einen Agenten nur erforderlich, wenn SandRun das zugehörige Programm installieren muss. Die Installationsprogramme der Anbieter verwenden außerdem gängige Befehle wie `tar`, `mktemp` und `sha256sum`.
- Cursor benötigt zum Starten kein `git`, aber der Agent benötigt `git`, um ein Repository zu klonen.
- Für GitHub Actions unterstützt GitHub unter anderem die folgenden Linux-Distributionen: Debian 10, Ubuntu 20.04, Fedora 29 und Red Hat Enterprise Linux 8 oder jeweils neuere Versionen. Alpine Linux steht nicht auf der Liste.

## Eigenschaften eines Runners

- Befehle, Jobs und Sitzungen werden in Linux- und macOS-Gastsystemen als `root` ausgeführt. Einige Tools, etwa Homebrew, lassen sich nicht als `root` ausführen. Verwenden Sie für diese Tools in Ihren Skripten einen anderen Benutzer.
- Ein Linux-Gastsystem hat keinen Dienstmanager wie `systemd`. Ein Dienst, den Sie installieren, startet nicht automatisch. Starten Sie ihn im Job oder in der Sitzung.
- SandRun installiert oder startet Docker nicht. Container-Jobs, Dienstcontainer und Docker-Aktionen von GitHub Actions erfordern Docker. Verwenden Sie diese daher nur, wenn Sie sie mit Ihrem Image getestet haben.
- Die Architektur des Images muss mit der des Geräts übereinstimmen. Eine `amd64`-Vorlage läuft nicht auf einem `arm64`-Gerät.

## Vorlage erstellen

Sie benötigen die [OwnSand CLI](/de/guide/ownsand) oder die OwnSand-Konsole sowie einen OwnSand-API-Schlüssel. Die Befehle verwenden ein Debian- oder Ubuntu-Basisimage.

1. Erstellen Sie eine Sandbox. Wählen Sie die kleinstmögliche ausreichende Datenträgergröße, da ein Runner-Profil keinen kleineren Datenträger als den der Vorlage verwenden kann.

   ```sh
   ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. Installieren Sie die Tools. In diesem Beispiel werden die Tools für Agenten und für C- oder C++-Builds hinzugefügt.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. Optional: Installieren Sie ein Agentenprogramm, damit die Runner schneller starten. In diesem Beispiel wird die Cursor CLI installiert.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- bash -c 'curl -fsS https://cursor.com/install | bash'
   ```

4. Speichern Sie einen Snapshot und kopieren Sie seine ID. Wiederholen Sie den zweiten Befehl, bis der Status `SNAPSHOT_STATE_READY` lautet.

   ```sh
   ownsand snapshot create <sandbox-id>
   ownsand snapshot get <snapshot-id>
   ```

5. Wenn Sie für diese Aufgabe mehr als ein Gerät haben, exportieren Sie den Snapshot. Ohne Export kann nur das Gerät, auf dem sich der Snapshot befindet, Runner daraus starten.

   ```sh
   ownsand snapshot export <snapshot-id>
   ```

   OwnSand berechnet Gebühren für die Speicherung exportierter Snapshots. Ein exportierter Snapshot funktioniert auf Geräten mit demselben Betriebssystem und derselben Architektur.

6. Erstellen Sie die Vorlage und kopieren Sie ihre ID aus der Ausgabe:

   ```sh
   ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

7. Löschen Sie die Sandbox:

   ```sh
   ownsand sandbox delete <sandbox-id>
   ```

8. Erstellen oder bearbeiten Sie in der SandRun-Konsole ein Runner-Profil. Wählen Sie unter **Quelle** die Option **OwnSand-Vorlage** aus und geben Sie die **Vorlagen-ID** ein.

Wenn die Verknüpfung aktiv ist, prüft SandRun die Vorlage beim Speichern des Profils. SandRun lehnt Vorlagen ab, die nicht existieren oder ein anderes Gastbetriebssystem haben.

**Warnung:** Der gesamte Inhalt der Vorlage steht jedem Job und jeder Sitzung zur Verfügung, die sie verwenden. Speichern Sie darin keine langlebigen Anmeldedaten. Wenn ein Tool Anmeldedaten benötigt, verwenden Sie solche mit möglichst wenigen Zugriffsrechten.

## macOS-Vorlagen

- Erstellen Sie zunächst das macOS-Basisimage auf dem Mac. Die [OwnSand-Anleitung](/de/guide/ownsand) erklärt, wie das geht.
- Auf einem Mac können höchstens zwei macOS-Sandboxes gleichzeitig ausgeführt werden. Diese Beschränkung stammt von Apple und gilt auch für Sandboxes, die nicht von SandRun erstellt wurden.
- OwnSand führt jeweils höchstens eine Sandbox desselben macOS-Ursprungs aus. Alle Sandboxes und Vorlagen, die Sie aus derselben macOS-Sandbox erstellt haben, haben denselben Ursprung. Ein Profil mit einer macOS-Vorlage kann daher jeweils nur einen Runner ausführen, auch wenn Sie mehrere Macs haben.
- Löschen Sie die Quell-Sandbox, nachdem Sie die Vorlage erstellt haben. Solange sie existiert, kann kein Runner aus der Vorlage starten.

Um zwei macOS-Runner gleichzeitig auszuführen, verwenden Sie das Basisimage als Quelle oder erstellen Sie eine zweite Vorlage aus einer anderen Sandbox und verwenden Sie diese in einem zweiten Profil.

## Image aktualisieren

1. Erstellen Sie mit `ownsand sandbox create --template <template-id>` eine Sandbox aus der aktuellen Vorlage.
2. Aktualisieren Sie die Tools, speichern Sie einen neuen Snapshot und erstellen Sie eine neue Vorlage.
3. Ändern Sie die **Vorlagen-ID** im Runner-Profil.

Bereits gestartete Runner behalten das alte Image. Neue Runner verwenden das neue Image. Nachdem der letzte Runner mit dem alten Image beendet wurde, löschen Sie die alte Vorlage und den zugehörigen Snapshot in OwnSand.

## Image testen

SandRun löscht einen Runner, wenn sein Start fehlschlägt. Daher können Sie ihn nicht untersuchen. Testen Sie das Image stattdessen in OwnSand. Erstellen Sie aus der Vorlage eine Sandbox mit denselben Ressourcen wie im Profil und führen Sie die für Ihre Aufgabe erforderlichen Befehle aus:

```sh
ownsand sandbox exec <sandbox-id> -- sh -c 'command -v curl bash git tar sha256sum && uname -m && curl -fsSI https://github.com | head -n 1'
```

Der Befehl gibt den Pfad jedes Tools, die Architektur und den HTTP-Status von GitHub aus. Ein fehlender Pfad zeigt an, welches Tool Sie installieren müssen.
