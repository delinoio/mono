# Geräteagent

Auf dieser Seite finden Sie die Befehle, Einstellungen, Dateien und Exitcodes von `ownsand-agent`. Führen Sie die Befehle unter Linux und macOS als root und unter Windows in einer Eingabeaufforderung mit Administratorrechten aus.

## Befehle

| Befehl                          | Zweck                                                                                                |
| ------------------------------- | ---------------------------------------------------------------------------------------------------- |
| `ownsand-agent enroll`          | Gerät per Bestätigung im Browser oder mit einem Einmaltoken hinzufügen                               |
| `ownsand-agent run`             | Den Agenten ausführen. Der Dienst verwendet diesen Befehl                                            |
| `ownsand-agent status`          | Registrierung, Verbindung, Prüfungen, Sandboxes, Snapshots und Aktualisierungsstatus anzeigen        |
| `ownsand-agent impact`          | Die von einer Entfernung betroffenen Sandboxes und lokalen Daten im JSON-Format auflisten            |
| `ownsand-agent image install`   | Das signierte Linux-Image herunterladen oder ein bereits vorhandenes vollständiges Image beibehalten |
| `ownsand-agent image build`     | Das Basis-Image für macOS oder Windows erstellen                                                     |
| `ownsand-agent reset --yes`     | Alle lokalen Daten und den Geräteschlüssel löschen                                                   |
| `ownsand-agent service print`   | Die Dienstdefinition ausgeben, ohne Änderungen vorzunehmen                                           |
| `ownsand-agent service install` | Die Dienstdefinition installieren                                                                    |
| `ownsand-agent version`         | Die Version ausgeben                                                                                 |

Alle Befehle akzeptieren `--state-dir <directory>` und `--no-color`. Auch die Variable `NO_COLOR` deaktiviert die Farbausgabe.

### enroll

Führen Sie `ownsand-agent enroll` in einem Terminal aus. Ohne Token-Option startet eine Terminalsitzung die Bestätigung im Browser, während bei umgeleiteter Eingabe eine Zeile als Registrierungstoken eingelesen wird. Öffnen Sie den Link auf einem vertrauenswürdigen Gerät, melden Sie sich an und wählen Sie die Organisation aus. Überprüfen Sie den Gerätenamen und die Plattform. Geben Sie den Code aus dem Terminal ein und bestätigen Sie die Anfrage innerhalb von 10 Minuten. Bestätigen Sie nur Anfragen, die Sie selbst initiiert haben. Nur der Inhaber und OwnSand-[Administratoren](/de/guide/ownsand/organizations#roles) können ein Gerät bestätigen. Wenn der Link abläuft, führen Sie den Befehl erneut aus.

Verwenden Sie bei SSH-Verbindungen ohne Terminal `--browser`, um den Link auszugeben. Erstellen Sie für die Automatisierung unter **Registrierungstoken** ein Einmaltoken und übergeben Sie es über eine Pipe an den Befehl oder verwenden Sie `--token-file`. Verwenden Sie `--token-stdin`, um ein Token in einem Terminal einzufügen.

| Option          | Standardwert                          | Bedeutung                                              |
| --------------- | ------------------------------------- | ------------------------------------------------------ |
| `--browser`     | aus                                   | Bestätigung im Browser erzwingen und den Link ausgeben |
| `--token-stdin` | aus                                   | Registrierungstoken von der Standardeingabe einlesen   |
| `--token-file`  | keiner                                | Datei, die das Token enthält                           |
| `--name`        | Hostname des Computers                | Name des Geräts in OwnSand                             |
| `--api-url`     | `https://ownsand-relay.api.delino.io` | Adresse der Steuerungsebene                            |

Sie können das Token nicht als Argument übergeben, da andere lokale Benutzer die Argumente eines Prozesses lesen können. Wenn während der Registrierung die Netzwerkverbindung ausfällt, führen Sie den Befehl erneut mit demselben Token aus. Mit einem Token können Sie ein Gerät hinzufügen.

Nach der Registrierung können Sie den Namen eines Geräts nicht mehr ändern.

### image build

Die Optionen sind unter [macOS-Geräte](/de/guide/ownsand/macos-devices#macos-base-image) und [Windows-Geräte](/de/guide/ownsand/windows-devices#windows-base-image) aufgeführt.

### status

`status` liest lokale Dateien und funktioniert daher auch, wenn der Dienst nicht läuft. Die Zeile `Connection` zeigt an, wann die darin enthaltenen Daten erfasst wurden. Auf einem Linux-Gerät sieht die Ausgabe so aus:

```text
Enrollment: enrolled (device <device-id>, organization <organization-id>)
Control plane: https://ownsand-relay.api.delino.io
Connection: connected (as of 2026-01-15 09:30:12)
Agent: 0.4.0, runtime firecracker
Update: up to date
Capabilities: guest OSes linux; base images linux (reported 2026-01-15 09:30:10)
  kvm-access: passed (/dev/kvm is readable and writable)
  firecracker-binary: passed (Firecracker v1.17.0)
  firecracker-jail: passed (Linux capabilities for per-VM chroot, namespaces and identity are present)
  linux-base-image: passed (kernel and root file system are present)
  outbound-network: passed (CAP_NET_ADMIN, ip and nft for tap devices and nftables)
Sandboxes: 2 records
Snapshots: 1
```

Unter [Fehlerbehebung](/de/guide/ownsand/troubleshooting#device-checks) finden Sie Erläuterungen zu den einzelnen Prüfungen.

## Umgebungsvariablen {#environment-variables}

Setzen Sie die Variablen, wenn Sie `service install` ausführen. Der Befehl übernimmt jede Variable, der ein Wert zugewiesen ist, in die Dienstdefinition. Wenn Sie später eine Variable ändern, führen Sie `service install` erneut aus und starten Sie den Dienst neu. Unter Windows verhindert ein bereits installierter Dienst die erneute Ausführung von `service install`. Entfernen Sie daher zuerst den Dienst.

| Variable                             | Standardwert                                                                    | Bedeutung                                                                                                                          |
| ------------------------------------ | ------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| `OWNSAND_AGENT_STATE_DIR`            | Siehe [Dateien](#files)                                                         | Verzeichnis für alle Daten des Agenten                                                                                             |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                          | `debug`, `info`, `warn` oder `error`                                                                                               |
| `OWNSAND_AGENT_MEMORY_STATE_PAUSE`   | `false`                                                                         | Versuchen, [beim Pausieren den Arbeitsspeicher auf der Festplatte zu speichern](/de/guide/ownsand/sandboxes#pause) (experimentell) |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `firecracker` im `PATH`                                                         | Ausführbare Firecracker-Datei (Linux)                                                                                              |
| `OWNSAND_AGENT_LINUX_KERNEL`         | `images/linux/vmlinux` im Zustandsverzeichnis                                   | Kernel des Linux-Images                                                                                                            |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | `images/linux/rootfs.ext4` im Zustandsverzeichnis                               | Root-Dateisystem des Linux-Images                                                                                                  |
| `OWNSAND_AGENT_API_URL`              | Die bei der Registrierung verwendete Adresse                                    | Adresse der Steuerungsebene                                                                                                        |
| `OWNSAND_AGENT_RUNTIME`              | `firecracker` unter Linux, `virtualization` unter macOS, `hyperv` unter Windows | Programm, das die virtuellen Maschinen ausführt                                                                                    |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`                        | Liste der veröffentlichten Versionen für Aktualisierungen                                                                          |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | Keine                                                                           | Zusätzliche öffentliche Schlüssel für Aktualisierungen, durch Kommas getrennt                                                      |

Die letzten vier Variablen müssen Sie nicht ändern. Der Wert `process` für `OWNSAND_AGENT_RUNTIME` ist für Tests von OwnSand selbst vorgesehen. Nur Entwicklungs-Builds des Agenten akzeptieren ihn, weil er Befehle ohne Isolation direkt auf dem Host ausführt. Ein veröffentlichter Agent startet mit diesem Wert nicht.

## Dateien {#files}

| Inhalt           | Linux                                       | macOS                                                  | Windows                          |
| ---------------- | ------------------------------------------- | ------------------------------------------------------ | -------------------------------- |
| Agentendaten     | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent`   |
| Agentenprotokoll | systemd-Journal                             | `/Library/Logs/ownsand-agent.log`                      | `agent.log` bei den Agentendaten |
| Dienst           | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | Dienst `ownsand-agent`           |

Die Agentendaten umfassen den Geräteschlüssel, die virtuellen Festplatten der Sandboxes, Snapshots und Basis-Images. Nur root bzw. unter Windows `SYSTEM` und Administratoren können diese Daten lesen. Erstellen Sie keine Sicherungskopie von `identity.json`, um sie auf einem anderen Computer wiederherzustellen, da zwei Computer nicht dieselbe Geräteidentität verwenden können.

Das Protokoll liegt im JSON-Format vor. Es enthält keine Befehle, Befehlsausgaben, Dateiinhalte oder Zugangsdaten.

## Exitcodes

| Code | Bedeutung                                                                      |
| ---- | ------------------------------------------------------------------------------ |
| `0`  | Erfolg                                                                         |
| `1`  | Fehler                                                                         |
| `2`  | Ungültiger Befehl, ungültige Option oder ungültige Einstellung                 |
| `3`  | Das Gerät ist nicht registriert. Nach diesem Code startet der Dienst nicht neu |
