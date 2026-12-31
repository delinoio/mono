# Schnellstart

In dieser Anleitung fügen Sie ein Linux-Gerät hinzu, erstellen darauf eine Sandbox und führen einen Befehl aus. Für ein anderes Betriebssystem führen Sie hier die Schritte 1 und 2 aus und folgen dann der Anleitung für [macOS-Geräte](/de/guide/ownsand/macos-devices) oder [Windows-Geräte](/de/guide/ownsand/windows-devices).

## Bevor Sie beginnen

Sie benötigen:

- Einen Linux-Rechner mit einem `amd64`- oder `arm64`-Prozessor, `systemd`, Root-Zugriff und Hardwarevirtualisierung. Eine virtuelle Maschine in der Cloud eignet sich nur, wenn sie verschachtelte Virtualisierung unterstützt.
- Git, Docker und Go 1.26.1 oder höher zum Erstellen des Basis-Images. Sie können das Image auf einem anderen Computer erstellen und kopieren. Diese Tools benötigen Sie nicht, wenn Sie das von Delino bereitgestellte [Image herunterladen](/de/guide/ownsand/base-images#download-the-linux-image).
- Ein Delino-Konto. Sie können es bei der Anmeldung erstellen.

Prüfen Sie, ob der Rechner Zugriff auf KVM hat:

```sh
test -r /dev/kvm && test -w /dev/kvm && echo "KVM is available"
```

Führen Sie die Prüfung als Root aus. Wenn keine Ausgabe erscheint, aktivieren Sie die Virtualisierung in der Firmware des Rechners oder in den Einstellungen seines Hypervisors.

## 1. Organisation auswählen {#create-an-organization}

1. Melden Sie sich bei [Delino Console](https://console.delino.io) an. Ihre persönliche Organisation wird automatisch erstellt.
2. Wenn Sie in einem Team arbeiten, wählen Sie **Organisation erstellen** und geben Sie einen Namen und eine URL ein. Sie werden Inhaber.
3. Öffnen Sie in Ihrer Organisation **OwnSand**.
4. Öffnen Sie **Einstellungen** und kopieren Sie die **Organisations-ID**. Sie benötigen sie später.

## 2. Abrechnungskonto verknüpfen {#link-billing}

Eine neue Organisation ist gesperrt, bis sie mit einem Abrechnungskonto verknüpft ist. Solange sie gesperrt ist, können Sie weder Geräte hinzufügen noch Sandboxes erstellen.

1. Richten Sie ein [Abrechnungskonto](/de/guide/accounts-billing) mit einem aktiven Abonnement und Guthaben ein.
2. Öffnen Sie in Delino Accounts im Abrechnungskonto den Bereich **Organisationen**. Geben Sie den Slug der Organisation ein und wählen Sie **Dienste verknüpfen**.

Der Hinweis auf die Sperre oben in der Konsole verschwindet.

## 3. Geräteagenten installieren {#install-the-agent}

Führen Sie diese Schritte auf dem Linux-Rechner aus. In der Konsole zeigt **Gerät hinzufügen** auf der Seite **Geräte** ebenfalls den Download-Link und die Befehle zum Installieren und Registrieren des Agenten.

1. Installieren Sie `ip` und `nft`. Bei den meisten Distributionen sind sie in den Paketen `iproute2` (oder `iproute`) und `nftables` enthalten.
2. Installieren Sie [Firecracker](https://github.com/firecracker-microvm/firecracker/releases/tag/v1.17.0) `v1.17.0`. Ersetzen Sie bei einem `arm64`-Rechner `x86_64` durch `aarch64`.

   ```sh
   curl -fLO https://github.com/firecracker-microvm/firecracker/releases/download/v1.17.0/firecracker-v1.17.0-x86_64.tgz
   tar -xzf firecracker-v1.17.0-x86_64.tgz
   sudo install -m 0755 release-v1.17.0-x86_64/firecracker-v1.17.0-x86_64 /usr/local/bin/firecracker
   ```

3. Laden Sie `ownsand-agent-linux-amd64` oder `ownsand-agent-linux-arm64` sowie `SHA256SUMS` aus dem neuesten [Release des Geräteagenten](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) herunter.
4. Überprüfen Sie die Datei und installieren Sie sie:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

   Der erste Befehl gibt `ownsand-agent-linux-amd64: OK` aus.

## 4. Basis-Image erstellen {#build-the-base-image}

Delino stellt auch ein signiertes Linux-Image mit Debian, `apt-get`, Git und `curl` bereit. Wenn Sie es verwenden, überspringen Sie diesen Schritt. Führen Sie in Schritt 5 anstelle der beiden Befehle, die das Image-Verzeichnis anlegen und die Dateien kopieren, `sudo ownsand-agent image install` aus.

Beim Erstellen des Images wird ein Linux-Kernel heruntergeladen und kompiliert. Auf einem leistungsschwachen Rechner kann das lange dauern.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

Verwenden Sie für ein `arm64`-Gerät `arm64` als erstes Argument. Die letzte Zeile der Ausgabe beginnt mit `wrote` und nennt die Dateien `vmlinux`, `vmlinux.config` und `rootfs.ext4`.

Dieses kleine Image enthält eine Shell und die grundlegenden Befehle von BusyBox, aber keinen Paketmanager. Für diese Anleitung reicht es aus. Für die eigentliche Arbeit erstellen Sie ein [größeres Linux-Image](/de/guide/ownsand/larger-linux-image).

## 5. Gerät registrieren {#enroll-the-device}

1. Öffnen Sie ein Terminal auf dem Gerät. Sie können dazu SSH verwenden.
2. Starten Sie die Registrierung und lassen Sie das Terminal geöffnet:

   ```sh
   sudo ownsand-agent enroll
   ```

3. Öffnen Sie den Link innerhalb von 10 Minuten auf Ihrem Smartphone oder Computer. Melden Sie sich an, wählen Sie die Organisation aus und überprüfen Sie den Gerätenamen. Geben Sie den Code aus dem Terminal ein und genehmigen Sie das Gerät. Genehmigen Sie nur Anfragen, die Sie selbst gestartet haben. Der Befehl gibt `Enrolled device <device-id> in organization <organization-id>` aus.
4. Installieren Sie das Basis-Image und den Dienst:

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

5. Überprüfen Sie das Gerät:

   ```sh
   sudo ownsand-agent status
   ```

   Der Verbindungsstatus lautet `connected`, unter `base images` steht `linux` und jede Prüfung hat den Status `passed`. Falls eine Prüfung fehlschlägt, lesen Sie die Seite [Fehlerbehebung](/de/guide/ownsand/troubleshooting#device-checks).

## 6. Gerätelimits festlegen {#set-the-limits}

In der Geräteliste wird für ein neues Gerät **Limits erforderlich** angezeigt. Es kann noch keine Sandboxes ausführen.

1. Öffnen Sie in der Konsole **Geräte** und wählen Sie das Gerät aus.
2. Geben Sie unter **Limits** die Anzahl der vCPUs, den Arbeitsspeicher in MiB und den Speicherplatz in GiB an, die alle Sandboxes zusammen nutzen dürfen. Reservieren Sie einen Teil der Kapazität für das Betriebssystem des Geräts.
3. Wählen Sie **Limits speichern**.

## 7. Befehl in einer Sandbox ausführen {#run-a-command}

Führen Sie diese Schritte auf Ihrem eigenen Computer aus. Die Befehle verwenden `bash`.

1. Laden Sie die [Delino-CLI](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true) für Ihr System herunter und legen Sie sie unter dem Namen `delino` in einem Verzeichnis ab, das in Ihrer Umgebungsvariablen `PATH` aufgeführt ist. Die einzelnen Schritte finden Sie auf der Seite zum [Befehlszeilentool](/de/guide/ownsand/cli#install).
2. Öffnen Sie in der Konsole **API-Schlüssel**, wählen Sie **API-Schlüssel erstellen**, geben Sie einen Namen ein und wählen Sie **Schlüssel erstellen**. Kopieren Sie den Schlüssel. Die Konsole zeigt ihn nur einmal an.
3. Übergeben Sie der CLI den Schlüssel und die Organisations-ID:

   ```bash
   read -rs -p 'API key: ' OWNSAND_API_KEY
   export OWNSAND_API_KEY
   export OWNSAND_ORG=<organization-id>
   ```

4. Erstellen Sie eine Sandbox. Der Arbeitsspeicher wird in MiB und der Speicherplatz in GiB angegeben.

   ```sh
   delino ownsand sandbox create --image linux --vcpu 1 --memory 512 --disk 2 --idle-ttl 30m --max-ttl 2h
   ```

   Der Befehl wartet, bis die Sandbox bereit ist. Die Ausgabe enthält eine Zeile mit `sandbox_id` und die Zeile `state: SANDBOX_STATE_RUNNING`.

5. Führen Sie einen Befehl aus:

   ```sh
   delino ownsand sandbox exec <sandbox-id> -- uname -a
   ```

6. Kopieren Sie eine Datei in die Sandbox und lesen Sie sie wieder aus:

   ```sh
   echo 'hello from my computer' | delino ownsand file write <sandbox-id> /root/hello.txt
   delino ownsand file read <sandbox-id> /root/hello.txt
   ```

7. Löschen Sie die Sandbox:

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

   Der Status lautet `SANDBOX_STATE_DELETED`.

## Nächste Schritte

- [Größere Linux-Images](/de/guide/ownsand/larger-linux-image): Sandboxes mit einem Paketmanager und Ihren Tools.
- [Sandboxes](/de/guide/ownsand/sandboxes): alle Optionen zum Erstellen und alle Zeitlimits.
- [Organisationen und Zugriff](/de/guide/ownsand/organizations): Laden Sie Ihr Team ein.
