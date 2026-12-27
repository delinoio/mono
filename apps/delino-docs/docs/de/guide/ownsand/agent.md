# Geräteagent

Auf dieser Seite finden Sie die Befehle, Einstellungen, Dateien und Exitcodes von `ownsand-agent`. Führen Sie die Befehle unter Linux und macOS als root und unter Windows in einer Eingabeaufforderung mit Administratorrechten aus.

## Befehle

| Befehl                          | Zweck                                                                                             |
| ------------------------------- | ------------------------------------------------------------------------------------------------- |
| `ownsand-agent enroll`          | Das Gerät mit einem einmaligen Registrierungstoken zu einer Organisation hinzufügen               |
| `ownsand-agent run`             | Den Agenten ausführen. Der Dienst verwendet diesen Befehl                                         |
| `ownsand-agent status`          | Registrierung, Verbindung, Prüfungen, Sandboxes, Snapshots und Update anzeigen                    |
| `ownsand-agent impact`          | Die von einer Entfernung betroffenen Sandboxes und lokalen Daten als JSON auflisten               |
| `ownsand-agent image install`   | Das signierte Linux-Image herunterladen oder ein bereits vorhandenes vollständiges Image behalten |
| `ownsand-agent image build`     | Das Basis-Image für macOS oder Windows erstellen                                                  |
| `ownsand-agent reset --yes`     | Alle lokalen Daten und den Geräteschlüssel löschen                                                |
| `ownsand-agent service print`   | Die Dienstdefinition ausgeben, ohne Änderungen vorzunehmen                                        |
| `ownsand-agent service install` | Die Dienstdefinition installieren                                                                 |
| `ownsand-agent service migrate` | Nur Windows: Einen Dienst einer älteren Agentenversion auf das aktuelle Format umstellen          |
| `ownsand-agent version`         | Die Version ausgeben                                                                              |

Alle Befehle akzeptieren `--state-dir <directory>` und `--no-color`. Die Variable `NO_COLOR` deaktiviert ebenfalls die Farbausgabe.

### enroll

| Option         | Standardwert                             | Bedeutung                    |
| -------------- | ---------------------------------------- | ---------------------------- |
| `--token-file` | Eine Zeile von der Standardeingabe lesen | Datei, die das Token enthält |
| `--name`       | Hostname des Rechners                    | Name des Geräts in OwnSand   |
| `--api-url`    | `https://ownsand-relay.api.delino.io`    | Adresse der Steuerungsebene  |

Sie können das Token nicht als Argument übergeben, da andere lokale Benutzer die Argumente eines Prozesses lesen können. Wenn die Netzwerkverbindung während der Registrierung ausfällt, führen Sie den Befehl mit demselben Token erneut aus. Mit einem Token können Sie ein Gerät hinzufügen.

Nach der Registrierung können Sie den Namen eines Geräts nicht mehr ändern.

### image build

Die Optionen finden Sie unter [macOS-Geräte](/de/guide/ownsand/macos-devices#macos-base-image) und [Windows-Geräte](/de/guide/ownsand/windows-devices#windows-base-image).

### status

`status` liest lokale Dateien und funktioniert daher auch, wenn der Dienst nicht läuft. Die Zeile `Connection` zeigt, wann ihre Daten erfasst wurden. Auf einem Linux-Gerät sieht die Ausgabe so aus:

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

Unter [Fehlerbehebung](/de/guide/ownsand/troubleshooting#device-checks) werden die einzelnen Prüfungen erläutert.

## Umgebungsvariablen {#environment-variables}

Legen Sie die Variablen fest, wenn Sie `service install` ausführen. Der Befehl übernimmt alle Variablen, denen ein Wert zugewiesen ist, in die Dienstdefinition. Wenn Sie später einen Wert ändern, führen Sie `service install` erneut aus und starten Sie den Dienst neu. Unter Windows verhindert ein bereits installierter Dienst die erneute Ausführung von `service install`. Entfernen Sie daher zuerst den Dienst.

| Variable                             | Standardwert                                                                    | Bedeutung                                                            |
| ------------------------------------ | ------------------------------------------------------------------------------- | -------------------------------------------------------------------- |
| `OWNSAND_AGENT_STATE_DIR`            | Siehe [Dateien](#files)                                                         | Verzeichnis für alle Agentendaten                                    |
| `OWNSAND_AGENT_LOG_LEVEL`            | `info`                                                                          | `debug`, `info`, `warn` oder `error`                                 |
| `OWNSAND_AGENT_FIRECRACKER_BINARY`   | `firecracker` im `PATH`                                                         | Ausführbare Firecracker-Datei (Linux)                                |
| `OWNSAND_AGENT_LINUX_KERNEL`         | `images/linux/vmlinux` im Zustandsverzeichnis                                   | Kernel des Linux-Images                                              |
| `OWNSAND_AGENT_LINUX_ROOTFS`         | `images/linux/rootfs.ext4` im Zustandsverzeichnis                               | Root-Dateisystem des Linux-Images                                    |
| `OWNSAND_AGENT_API_URL`              | Die bei der Registrierung verwendete Adresse                                    | Adresse der Steuerungsebene                                          |
| `OWNSAND_AGENT_RUNTIME`              | `firecracker` unter Linux, `virtualization` unter macOS, `hyperv` unter Windows | Programm zum Ausführen der virtuellen Maschinen                      |
| `OWNSAND_AGENT_RELEASE_MANIFEST_URL` | `https://releases.delino.io/ownsand-agent/manifest.json`                        | Liste der verfügbaren Versionen für Updates                          |
| `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS`  | keine                                                                           | Zusätzliche öffentliche Schlüssel für Updates, durch Kommas getrennt |

Die letzten vier Variablen müssen Sie nicht ändern. Der Wert `process` für `OWNSAND_AGENT_RUNTIME` ist für Tests von OwnSand selbst vorgesehen.

**Warnung:** Verwenden Sie die Laufzeitumgebung `process` niemals auf einem echten Gerät. Sie führt Befehle direkt auf dem Host aus, ohne Isolierung.

## Dateien {#files}

| Inhalt           | Linux                                       | macOS                                                  | Windows                                     |
| ---------------- | ------------------------------------------- | ------------------------------------------------------ | ------------------------------------------- |
| Agentendaten     | `/var/lib/ownsand-agent`                    | `/Library/Application Support/ownsand-agent`           | `C:\ProgramData\ownsand-agent`              |
| Agentenprotokoll | systemd-Journal                             | `/Library/Logs/ownsand-agent.log`                      | `agent.log` im Verzeichnis der Agentendaten |
| Dienst           | `/etc/systemd/system/ownsand-agent.service` | `/Library/LaunchDaemons/io.delino.ownsand-agent.plist` | Dienst `ownsand-agent`                      |

Die Agentendaten enthalten den Geräteschlüssel, die Sandbox-Datenträger, Snapshots und Basis-Images. Nur root bzw. unter Windows `SYSTEM` und Administratoren können diese Daten lesen. Sichern Sie `identity.json` nicht, um die Datei auf einem anderen Rechner wiederherzustellen, denn zwei Rechner können sich keine Geräteidentität teilen.

Das Protokoll liegt im JSON-Format vor. Es enthält weder Befehle noch Befehlsausgaben, Dateiinhalte oder Zugangsdaten.

## Exitcodes

| Code | Bedeutung                                                                            |
| ---- | ------------------------------------------------------------------------------------ |
| `0`  | Erfolg                                                                               |
| `1`  | Fehler                                                                               |
| `2`  | Ungültiger Befehl, ungültige Option oder ungültige Einstellung                       |
| `3`  | Das Gerät ist nicht registriert. Bei diesem Code wird der Dienst nicht neu gestartet |
