# Fehlerbehebung

Suchen Sie nach der Meldung oder dem Symptom und wenden Sie die entsprechende Lösung an. Beginnen Sie mit diesen Befehlen:

- Auf dem Gerät: Führen Sie `ownsand-agent status` als Root oder Administrator aus. Lesen Sie anschließend das [Protokoll des Agenten](/de/guide/ownsand/agent#files).
- Auf Ihrem Computer: Führen Sie den CLI-Befehl erneut mit `--verbose` aus.

## Registrierung {#enrollment}

| Meldung                                                             | Ursache und Lösung                                                                                                                                                                                            |
| ------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid enrollment token`                                          | Das Token ist falsch, abgelaufen, widerrufen oder bereits verwendet worden. Erstellen Sie ein neues                                                                                                           |
| `the enrollment token is empty`                                     | Sie haben die Eingabetaste gedrückt, ohne ein Token einzugeben, oder die Token-Datei ist leer                                                                                                                 |
| `enrollment link expired or closed. Run ownsand-agent enroll again` | Der Link wurde nicht innerhalb von 10 Minuten bestätigt oder ist nicht mehr verfügbar. Führen Sie den Befehl erneut aus und bestätigen Sie den neuen Link                                                     |
| `this device is already enrolled; run ... reset first`              | Das Gerät gehört zu einer Organisation. Entfernen Sie es dort und [setzen Sie das Gerät zurück](/de/guide/ownsand/manage-devices#reset)                                                                       |
| `billing account required` oder `billing blocked`                   | Die Organisation kann derzeit keine Geräte hinzufügen. Siehe [Abrechnung](#billing)                                                                                                                           |
| `enrollment timed out`, `connection refused` oder `no such host`    | Das Gerät kann `ownsand-relay.api.delino.io` über TCP-Port 443 nicht erreichen. Überprüfen Sie die [Firewall](/de/guide/ownsand/networking#firewall) und führen Sie den Befehl erneut mit demselben Token aus |
| `permission denied` für das Zustandsverzeichnis                     | Führen Sie den Befehl als Root oder Administrator aus                                                                                                                                                         |

## Gerät ist offline {#offline}

1. Überprüfen Sie, ob der Dienst läuft. Verwenden Sie die Befehle für [Linux](/de/guide/ownsand/linux-devices#service), [macOS](/de/guide/ownsand/macos-devices#service) oder [Windows](/de/guide/ownsand/windows-devices#service).
2. Lesen Sie die letzten Einträge im Protokoll.

| Protokollmeldung oder Symptom                                          | Ursache und Lösung                                                                                                                                                                                      |
| ---------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is not enrolled`                                           | Das Gerät ist nicht registriert oder wurde entfernt. Der Dienst wird mit Code 3 beendet. Registrieren Sie das Gerät und starten Sie den Dienst                                                          |
| `open state directory failed`                                          | Der Agent kann sein Datenverzeichnis nicht verwenden. Überprüfen Sie, ob es sich auf einem verfügbaren Datenträger befindet und nur Root oder Administratoren Inhaber sind                              |
| `sandbox runtime unavailable`                                          | Lesen Sie das Feld `error` der Meldung. Wenn Sie `OWNSAND_AGENT_RUNTIME` gesetzt haben, entfernen Sie die Variable und installieren Sie den Dienst erneut                                               |
| `invalid OWNSAND_AGENT_LOG_LEVEL`                                      | Verwenden Sie `debug`, `info`, `warn` oder `error` und installieren Sie den Dienst erneut                                                                                                               |
| Wiederkehrende Verbindungsfehler                                       | Eine Firewall blockiert TCP-Port 443 oder ein Proxy unterstützt HTTP/2 nicht durchgängig                                                                                                                |
| Das Gerät stellt wiederholt eine Verbindung her und trennt sie wieder  | Zwei Geräte können dieselbe Identität haben, etwa wenn Sie einen Datenträger kopiert haben. [Setzen Sie eines der Geräte zurück](/de/guide/ownsand/manage-devices#reset) und registrieren Sie es erneut |
| Das Gerät ist ein Laptop oder ein Mac, der in den Ruhezustand wechselt | Deaktivieren Sie den Ruhezustand                                                                                                                                                                        |

## Geräteprüfungen {#device-checks}

`ownsand-agent status` listet die Geräteprüfungen auf. Eine Prüfung mit dem Status `failed` schränkt ein, welche Sandboxes das Gerät ausführen kann.

| Prüfung                      | Gerät   | Lösung                                                                                                                                                                                                                    |
| ---------------------------- | ------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `kvm-access`                 | Linux   | `/dev/kvm` ist nicht vorhanden oder nicht zugänglich. Aktivieren Sie die Virtualisierung in der Firmware oder in einer Cloud die verschachtelte Virtualisierung. Stellen Sie sicher, dass das KVM-Kernelmodul geladen ist |
| `firecracker-binary`         | Linux   | Installieren Sie Firecracker `v1.17.0` in einem Verzeichnis im `PATH` des Dienstes, z. B. `/usr/local/bin`                                                                                                                |
| `firecracker-jail`           | Linux   | Der Agent kann Firecracker nicht isolieren. Führen Sie den Dienst als Root mit allen Capabilities aus, wie es die [mitgelieferte Dienstdefinition](/de/guide/ownsand/linux-devices#service) tut                           |
| `outbound-network`           | Linux   | Installieren Sie die in den Details genannten Programme (`ip` oder `nft`) und führen Sie den Dienst als Root aus. Sandboxes mit dem Netzwerkmodus `none` funktionieren weiterhin                                          |
| `linux-base-image`           | Alle    | Führen Sie `ownsand-agent image install` aus oder kopieren Sie Ihre eigenen Dateien `vmlinux` und `rootfs.ext4` in das [Image-Verzeichnis](/de/guide/ownsand/base-images#linux-image)                                     |
| `virtualization-framework`   | macOS   | Der Mac kann keine virtuellen Maschinen starten, etwa weil er selbst eine virtuelle Maschine ist                                                                                                                          |
| `virtualization-entitlement` | macOS   | Die Signatur des Agenten fehlt oder wurde verändert. Installieren Sie die Originaldatei aus dem Release erneut                                                                                                            |
| `macos-base-image`           | macOS   | Nur für macOS-Sandboxes erforderlich. [Erstellen Sie das Image](/de/guide/ownsand/macos-devices#macos-base-image)                                                                                                         |
| `hyper-v`                    | Windows | Aktivieren Sie Hyper-V und starten Sie den Computer neu. Führen Sie den Agenten als Dienst oder in einer Eingabeaufforderung mit erhöhten Rechten aus                                                                     |
| `windows-base-image`         | Windows | Nur für Windows-Sandboxes erforderlich. [Erstellen Sie das Image](/de/guide/ownsand/windows-devices#windows-base-image)                                                                                                   |

Wenn der Status `Capabilities: unknown` anzeigt, hat der laufende Agent noch keine Verbindung hergestellt.

## Kein Gerät kann die Sandbox ausführen {#placement-errors}

Die Meldung beginnt mit `no device can run the sandbox:` und endet mit einer Begründung. Auch wenn Sie mehrere Geräte haben, zeigt die Meldung nur einen Grund an.

Die folgenden Gründe haben den Code `failed_precondition`. Ändern Sie die Anfrage oder das Gerät:

| Grund                                                                                                                                                               | Lösung                                                                                                                                            |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| `no enrolled device`                                                                                                                                                | Fügen Sie ein Gerät hinzu                                                                                                                         |
| `the request has more vCPUs than the device vCPU limit`, `the request needs more memory than the device limit`, `the request needs more disk than the device limit` | Fordern Sie weniger Ressourcen an oder erhöhen Sie die [Limits](/de/guide/ownsand/manage-devices#limits). Bei einem neuen Gerät sind die Limits 0 |
| `the device has not built the base image`                                                                                                                           | Installieren Sie das Basis-Image auf dem Gerät                                                                                                    |
| `the device does not support the guest OS`, `the device does not support macOS guests`                                                                              | Verwenden Sie ein Gerät aus der [Liste der unterstützten Geräte](/de/guide/ownsand) oder beheben Sie die Ursache einer fehlgeschlagenen Prüfung   |
| `the request needs more disk than a Hyper-V Linux guest supports`, `the request needs more disk than a Hyper-V Windows guest supports`                              | Fordern Sie eine kleinere Festplatte an. Auf einem Windows-Gerät kann die Festplatte einer Linux-Sandbox höchstens 2040 GiB groß sein             |
| `the device cannot provide outbound networking`                                                                                                                     | Beheben Sie das Problem bei der Prüfung `outbound-network` oder verwenden Sie `--network none`                                                    |
| `Windows guests require NONE networking`                                                                                                                            | Verwenden Sie `--network none`                                                                                                                    |
| `macOS guests need an Apple silicon Mac`                                                                                                                            | Verwenden Sie einen Mac                                                                                                                           |
| `host OS does not match`, `architecture does not match`                                                                                                             | Ändern Sie `--os` oder `--arch`                                                                                                                   |
| `the snapshot is not on this device and is not exported`                                                                                                            | Exportieren Sie den Snapshot oder entfernen Sie `--device`                                                                                        |
| `the snapshot needs a device with the same OS and architecture`                                                                                                     | Verwenden Sie ein Gerät wie das ursprüngliche                                                                                                     |
| `the device does not support the snapshot's macOS hardware model`                                                                                                   | Verwenden Sie den ursprünglichen Mac oder erstellen Sie den Snapshot auf dem anderen Mac                                                          |
| `the device lacks the virtualization entitlement`                                                                                                                   | Installieren Sie den ursprünglichen Agenten für macOS erneut                                                                                      |

Die folgenden Gründe haben den Code `unavailable`. Versuchen Sie es später erneut:

| Grund                                                                                                                                | Lösung                                                                                                                                                                                                  |
| ------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is offline`                                                                                                              | Siehe [Gerät ist offline](#offline)                                                                                                                                                                     |
| `the device paused new work`                                                                                                         | Neue Aufträge wurden lokal auf dem Gerät pausiert (zum Beispiel über eine lokale Desktop-App wie Lino). Setzen Sie den Betrieb auf diesem Gerät fort, sobald es wieder bereit ist, Sandboxes anzunehmen |
| `running sandboxes hold the vCPU capacity`, `running sandboxes hold the memory capacity`, `running sandboxes hold the disk capacity` | Warten Sie oder löschen Sie Sandboxes. Auch pausierte Sandboxes belegen Kapazität                                                                                                                       |
| `the device does not have enough free disk space`                                                                                    | Löschen Sie Snapshots oder geben Sie Speicherplatz auf dem Datenträger des Geräts frei                                                                                                                  |
| `the host has insufficient available memory`                                                                                         | Der Computer hat weniger freien Arbeitsspeicher, als die Sandbox benötigt. Schließen Sie Programme auf dem Gerät oder fordern Sie weniger Arbeitsspeicher an                                            |
| `the device already runs two macOS guests`                                                                                           | Warten Sie oder löschen Sie eine macOS-Sandbox                                                                                                                                                          |
| `a running sandbox uses the macOS machine identifier of the snapshot`                                                                | Es kann jeweils nur eine macOS-Sandbox mit demselben Ursprung laufen. Warten Sie oder löschen Sie die andere Sandbox                                                                                    |
| `the device has not reported its capabilities`                                                                                       | Der Agent hat erst vor Kurzem eine Verbindung hergestellt. Versuchen Sie es in einer Minute erneut                                                                                                      |
| `the device is draining for an agent update`, `the device is installing an agent update`, `the device runs a revoked agent version`  | Warten Sie, bis die aktuellen Sandboxes beendet sind und das [Update](/de/guide/ownsand/manage-devices#updates) installiert ist                                                                         |

Der Fehler `device not found` bedeutet, dass `--device` ein Gerät angibt, das in dieser Organisation nicht vorhanden ist.

## Sandbox endet mit „Erstellung fehlgeschlagen“ {#create-failed}

OwnSand übermittelt die Ursache weder an die Konsole noch an die CLI. Suchen Sie im Protokoll des Agenten nach `sandbox create failed` und der ID der Sandbox. Auf einem Linux-Gerät:

```sh
sudo journalctl -u ownsand-agent | grep 'sandbox create failed' | tail
```

Häufige Ursachen:

- **Der Datenträger ist zu klein.** Das Protokoll enthält `the Linux base image needs at least` oder `the snapshot disk needs at least` sowie die Größe. Fordern Sie einen größeren Datenträger an. Vergleichen Sie bei einer macOS- oder Windows-Sandbox die Datenträgergröße mit der Größe des Images.
- **Das Gastsystem antwortet nicht.** Die Sandbox bleibt eine Weile im Zustand „Wird erstellt“ und schlägt dann fehl. Überprüfen Sie bei einem eigenen Linux-Image, ob `/sbin/init` das Hilfsprogramm für das Gastsystem ist, ob dieses Hilfsprogramm eine statisch gelinkte ausführbare Datei für die Architektur des Geräts ist und ob das Image keine Partitionstabelle enthält.
- **Das Jail kann nicht eingerichtet werden.** Unter Linux liegt das Zustandsverzeichnis auf einem Dateisystem, das mit `noexec` oder `nodev` eingebunden ist, oder Firecracker ist keine statisch gelinkte ausführbare Datei. Siehe [Firecracker-Jail](/de/guide/ownsand/linux-devices#jail).
- **Das Netzwerk kann nicht gestartet werden.** Unter Linux verwendet eine Schnittstelle des Geräts eine Adresse aus dem Bereich `172.30.0.0/16` oder `nft` hat einen Fehler gemeldet. Testen Sie es mit `--network none`.
- **Auf dem Gerät ist kein Speicherplatz mehr frei oder ein Limit wurde geändert.** Prüfen Sie den freien Festplattenspeicher und die Gerätelimits.
- **Der Download eines exportierten Snapshots ist fehlgeschlagen.** Überprüfen Sie, ob das Gerät `*.r2.cloudflarestorage.com` erreichen kann.

## Sandbox endet unerwartet {#ended}

| Grund                       | Ursache und Lösung                                                                                                                                                              |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Leerlauf-TTL abgelaufen** | Es wurde kein Befehl ausgeführt und keine Datei kopiert. Ein Hintergrundprozess zählt nicht. Verwenden Sie eine längere Leerlauf-TTL oder lassen Sie einen Befehl weiterlaufen  |
| **Maximale TTL abgelaufen** | Die Sandbox hat ihre maximale Lebensdauer erreicht. Pausenzeiten zählen mit                                                                                                     |
| **Auf dem Gerät verloren**  | Der Agent oder das Gerät wurde neu gestartet, ein Betriebssystemupdate hat den Computer neu gestartet oder das System in der Sandbox ist abgestürzt oder wurde heruntergefahren |
| **Gerät entfernt**          | Ein Administrator hat das Gerät entfernt                                                                                                                                        |

## Befehle und Dateien {#operations}

| Meldung                                                                                                       | Ursache und Lösung                                                                                                                                                                                   |
| ------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the command could not start (program-not-found)`                                                             | Das Programm ist in der Sandbox nicht vorhanden oder befindet sich nicht im `PATH`. Das kleine Linux-Image enthält nur BusyBox                                                                       |
| `program interpreter is not available`                                                                        | Das Programm benötigt gemeinsam genutzte Bibliotheken oder einen Interpreter, die bzw. der im Image fehlt. Verwenden Sie ein [größeres Image](/de/guide/ownsand/larger-linux-image)                  |
| `the command could not start (permission-denied)`                                                             | Die Datei ist nicht ausführbar. Legen Sie den Modus mit `file write --mode 0755` fest                                                                                                                |
| `sandbox is not in a state that allows this request`                                                          | Die Sandbox ist pausiert oder wird beendet. Wenn sie pausiert ist, setzen Sie sie fort                                                                                                               |
| `Sandbox <id> is paused; waiting until it resumes. ...`                                                       | `sandbox exec` wartet auf eine pausierte Sandbox. Setzen Sie die Sandbox fort, oder drücken Sie Strg+C                                                                                               |
| `operation expired, or the caller's clock may be behind`, `operation ID is more than 5 minutes in the future` | Die Uhren Ihres Computers und des Geräts weichen voneinander ab. Die Uhr Ihres Computers darf höchstens 15 Minuten nachgehen oder 5 Minuten vorgehen. Korrigieren Sie die Uhrzeit auf beiden Geräten |
| `write: parent directory does not exist`                                                                      | Erstellen Sie zuerst das Verzeichnis mit einem Befehl                                                                                                                                                |
| `write: target is a directory`                                                                                | Geben Sie den vollständigen Pfad der Datei an, nicht den des Verzeichnisses                                                                                                                          |
| `read: path is not a regular file`                                                                            | Packen Sie das Verzeichnis mit `tar` und lesen Sie das Archiv                                                                                                                                        |
| `no space left on the guest disk`                                                                             | Löschen Sie Dateien oder erstellen Sie eine Sandbox mit einem größeren Datenträger. Auch ein Lesevorgang benötigt Platz für eine Kopie                                                               |
| `warning: output was lost`                                                                                    | Der Befehl hat mehr Ausgaben erzeugt, als über die Verbindung übertragen werden konnten. Schreiben Sie die Ausgabe in eine Datei                                                                     |
| `data path: ...` und Exit-Status 255                                                                          | Die Verbindung ist fehlgeschlagen. Überprüfen Sie in der Sandbox, ob der Befehl bereits ausgeführt wurde, bevor Sie ihn erneut ausführen                                                             |
| Jeder Befehl startet erst nach etwa 10 Sekunden                                                               | Das Relay wird erst verwendet, nachdem die direkte Verbindung fehlgeschlagen ist. Lassen Sie UDP zu oder setzen Sie `OWNSAND_TRANSPORT=relay`                                                        |

## Pausieren, Fortsetzen, Snapshots und Vorlagen {#snapshots}

| Meldung                                                                                                  | Ursache und Lösung                                                                                                        |
| -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `the agent did not confirm the sandbox command`, `the agent did not confirm the requested sandbox state` | Das Gerät hat nicht innerhalb von 60 Sekunden geantwortet. Prüfen Sie den Zustand der Sandbox und versuchen Sie es erneut |
| `the sandbox's device is offline`, `the sandbox's device has no live agent channel`                      | Siehe [Gerät ist offline](#offline)                                                                                       |
| `PauseSandbox is not allowed in state ...` und ähnliche Meldungen                                        | Die Sandbox läuft nicht und ist auch nicht pausiert                                                                       |
| `only a ready snapshot can be exported`, `only a ready snapshot can back a template`                     | Warten Sie, bis der Snapshot bereit ist. Wenn die Erstellung fehlgeschlagen ist, erstellen Sie einen neuen                |
| `a template references the snapshot`                                                                     | Löschen Sie zuerst die Vorlage                                                                                            |
| `a template with this name already exists`                                                               | Verwenden Sie einen anderen Namen                                                                                         |
| `no device that holds the snapshot has a live agent channel`                                             | Das Gerät mit dem Snapshot ist offline                                                                                    |
| `invalid resources.disk_gib: must be at least the snapshot's disk size`                                  | Fordern Sie einen größeren Datenträger an                                                                                 |

## Zugriff {#access}

| Meldung                                                    | Ursache und Lösung                                                                                                                                                           |
| ---------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'delino login' or set OWNSAND_API_KEY` | Setzen Sie [`OWNSAND_API_KEY`](/de/guide/ownsand/cli#sign-in)                                                                                                                |
| `this command needs an organization`                       | Setzen Sie `OWNSAND_ORG` oder verwenden Sie `--org`                                                                                                                          |
| `invalid organization_id: must be a canonical UUID v7`     | Kopieren Sie die Organisations-ID aus den **Einstellungen**. Der Name der Organisation funktioniert nicht                                                                    |
| `unauthenticated: invalid API key`                         | Der Schlüssel ist falsch oder wurde widerrufen. OwnSand widerruft einen persönlichen Schlüssel, wenn sein Besitzer die Organisation verlässt                                 |
| `not_found: organization not found`                        | Der Schlüssel gehört zu einer anderen Organisation als der in `OWNSAND_ORG` angegebenen, oder der Besitzer eines persönlichen Schlüssels hat keinen Zugriff mehr auf OwnSand |
| `permission_denied: API keys cannot perform this action`   | Der Befehl erfordert einen angemeldeten Benutzer. Verwenden Sie die Konsole                                                                                                  |
| `rate limit exceeded`                                      | Zu viele ungültige oder zu schnell aufeinanderfolgende Anfragen. Warten Sie und überprüfen Sie den Schlüssel                                                                 |

## Abrechnung {#billing}

| Meldung                    | Ursache                                                                                                                                                          | Auswirkung                                                                                                                                                                                                              |
| -------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `billing account required` | Es ist kein Abrechnungskonto verknüpft                                                                                                                           | Sie können keine Sandboxes erstellen oder fortsetzen, keine Warm-Pools erstellen oder deren Zielanzahl erhöhen, keine Snapshots, Vorlagen oder Token erstellen, keine Snapshots exportieren und keine Geräte hinzufügen |
| `billing blocked`          | Das Abonnement ist nicht aktiv oder das Guthaben beträgt 0 oder weniger                                                                                          | Dieselbe Auswirkung                                                                                                                                                                                                     |
| `billing suspended`        | Eine dieser Ursachen bestand 3 Tage lang, oder die Verknüpfung mit einem Abrechnungskonto wurde weniger als 30 Tage nach der letzten Aufhebung erneut aufgehoben | OwnSand pausiert außerdem laufende Sandboxes und lehnt Befehle und Dateivorgänge ab                                                                                                                                     |

Verknüpfen Sie die Organisation in [Delino Accounts](https://accounts.delino.io) oder verlängern Sie das Abonnement und laden Sie Guthaben auf. OwnSand erkennt die Änderung nach etwa einer Minute. Anschließend setzt OwnSand die von ihm pausierten Sandboxes fort, sofern sie ihre maximale TTL noch nicht erreicht haben. Lese- und Löschvorgänge funktionieren immer. Wiederholen Sie eine abgelehnte Anfrage erst, wenn das Abrechnungsproblem behoben ist.

`delino ownsand billing status` zeigt den aktuellen Status an.

## Hilfe erhalten

Wenn Sie das Problem nicht lösen können, erstellen Sie ein Issue im [GitHub-Repository](https://github.com/delinoio/mono/issues). Geben Sie die Versionen des Agenten und des Betriebssystems, die Meldung und die ID der Sandbox oder des Geräts an. Geben Sie keine API-Schlüssel oder Registrierungstoken an.
