# OwnSand

OwnSand macht aus den Geräten Ihres Teams eine private Sandbox-Cloud. Personen und Programme erstellen, verwenden und löschen isolierte Sandboxes auf diesen Geräten.

## So funktioniert OwnSand

- Ein **Gerät** ist eine Maschine, auf der der OwnSand-Geräteagent läuft. Es gehört zu genau einer Organisation.
- Eine **Sandbox** ist eine virtuelle Maschine auf einem Gerät. Sie bleibt bis zu ihrem Ende auf diesem Gerät.
- Jede Sandbox hat ein Leerlauflimit und eine maximale Lebensdauer von bis zu 7 Tagen. OwnSand löscht die Sandbox, wenn sie eine dieser Grenzen erreicht.
- Ein **Snapshot** speichert den Zustand einer Sandbox. Eine **Vorlage** gibt einem Snapshot einen Namen, damit Sie daraus Sandboxes erstellen können.

## Unterstützte Geräte

| Gerät   | Sandboxes      | Voraussetzungen                                                                       |
| ------- | -------------- | ------------------------------------------------------------------------------------- |
| Linux   | Linux          | `amd64` oder `arm64` mit Zugriff auf `/dev/kvm`                                       |
| macOS   | Linux, macOS   | Apple-Chip                                                                            |
| Windows | Linux, Windows | Windows Server oder Windows 11 Pro, Enterprise oder Education mit aktiviertem Hyper-V |

- Eine Sandbox hat dieselbe Prozessorarchitektur wie ihr Gerät.
- Auf einem Mac laufen höchstens zwei macOS-Sandboxes gleichzeitig.
- Windows-Sandboxes haben in dieser Version keinen Netzwerkzugriff.

## Organisation einrichten

1. Melden Sie sich an der [OwnSand-Konsole](https://ownsand.delino.io) an und erstellen Sie eine Organisation.
2. Bereiten Sie ein [Abrechnungskonto](/de/guide/accounts-billing) mit aktivem Abonnement und Guthaben vor.
3. Öffnen Sie in der Konsole **Einstellungen** und dann **Abrechnung & Nutzung**. Verknüpfen Sie das Abrechnungskonto. Nur der Eigentümer der Organisation kann es verknüpfen.

## Linux-Gerät hinzufügen

1. Installieren Sie [Firecracker](https://github.com/firecracker-microvm/firecracker/releases) `v1.17.0` und stellen Sie sicher, dass `firecracker`, `ip` und `nft` im `PATH` des Systems liegen.
2. Laden Sie den [Geräteagenten](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) für Ihre Architektur herunter und installieren Sie ihn:

   ```sh
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

3. Erstellen Sie das Linux-Basis-Image. Dafür benötigen Sie Git, Go und Docker. Verwenden Sie für ein `arm64`-Gerät `arm64` im Build-Befehl.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
   ```

4. Öffnen Sie in der Konsole **Registrierungstokens** und wählen Sie **Token erstellen**. Ein Token fügt ein Gerät hinzu und läuft innerhalb von 24 Stunden ab.
5. Registrieren Sie das Gerät. Fügen Sie das Token ein, wenn der Befehl auf eine Eingabe wartet, und drücken Sie dann die Eingabetaste.

   ```sh
   sudo ownsand-agent enroll
   ```

6. Installieren Sie das Basis-Image und starten Sie den Dienst:

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

7. Öffnen Sie in der Konsole **Geräte**, wählen Sie das Gerät aus und legen Sie seine Limits fest. Ein neues Gerät führt keine Sandboxes aus, bis ein Admin die Limits festlegt.

Um das Gerät zu prüfen, führen Sie `sudo ownsand-agent status` aus.

Das Linux-Basis-Image aus Schritt 3 enthält nur eine Shell und die Grundbefehle von BusyBox. Es enthält weder Bash noch einen Paketmanager oder gemeinsam genutzte Bibliotheken. Um andere Software auszuführen, ersetzen Sie `rootfs.ext4` durch ein ext4-Image einer Linux-Distribution, in dem das Hilfsprogramm `ownsand-guest` als `/sbin/init` eingerichtet ist. Delino stellt kein solches Image bereit.

Unter macOS und Windows erstellen Sie auf dem Gerät mit `ownsand-agent image build` auch das macOS- oder Windows-Basis-Image. Ihre Organisation ist für die Lizenzbedingungen dieser Betriebssysteme verantwortlich.

## Sandbox erstellen

Sie können eine Sandbox in der Konsole erstellen. Um die [OwnSand-CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true) zu verwenden, erstellen Sie zuerst in der Konsole unter **API-Schlüssel** einen Schlüssel. Übergeben Sie den Schlüssel dann an die CLI:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
```

Erstellen Sie eine Sandbox. Der Arbeitsspeicher wird in MiB und der Datenträger in GiB angegeben.

```sh
ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 8h
```

Verwenden Sie die Sandbox-ID aus der Ausgabe, um eine Datei zu kopieren, einen Befehl auszuführen und die Sandbox zu löschen:

```sh
ownsand file write <sandbox-id> /tmp/notes.txt --from notes.txt
ownsand sandbox exec <sandbox-id> -- cat /tmp/notes.txt
ownsand sandbox delete <sandbox-id>
```

Eine Sandbox kann sich standardmäßig mit dem Internet verbinden, aber nicht mit dem Gerät oder dessen lokalem Netzwerk. Um jeden Netzwerkzugriff zu entfernen, fügen Sie `--network none` hinzu.

## Nächste Schritte

- [Konten und Abrechnung](/de/guide/accounts-billing) enthält die OwnSand-Preise.
- [SandRun](/de/guide/sandrun) führt CI-Jobs und Coding-Agenten auf denselben Geräten aus.
