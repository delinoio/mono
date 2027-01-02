# Größere Linux-Images

Das kleine Linux-Basis-Image enthält weder einen Paketmanager noch gemeinsam genutzte Bibliotheken. Diese Seite zeigt, wie Sie aus einer Linux-Distribution ein Root-Dateisystem mit den Paketen Ihrer Wahl erstellen und auf einem Gerät installieren. [SandRun](/de/guide/sandrun) benötigt ein solches Image.

Sie erstellen nur die Datei `rootfs.ext4`. Als Kernel dient weiterhin die Datei `vmlinux`, die das Gerät bereits hat.

## Anforderungen an das Image

- Ein einzelnes ext4-Dateisystem in einer Datei ohne Partitionstabelle.
- Das OwnSand-Gasthilfsprogramm als `/sbin/init`. OwnSand verwendet es, um Befehle auszuführen und Dateien zu kopieren. Es ist eine statisch gelinkte ausführbare Linux-Datei und funktioniert daher in jeder Distribution.
- Dieselbe Architektur wie das Gerät: `amd64` oder `arm64`.
- `/etc/resolv.conf` als reguläre Datei, nicht als symbolischer Link. Das Gasthilfsprogramm trägt dort bei jedem Start den Nameserver ein.
- Einen Eintrag für `localhost` in `/etc/hosts`.

Das Beispiel auf dieser Seite erfüllt alle diese Anforderungen und benötigt keine Root-Rechte auf Ihrem Computer.

## Bevor Sie beginnen

Sie benötigen Git, Docker und Go 1.26.1 oder höher. Wenn auf dem Gerät noch kein Linux-Image vorhanden ist, [laden Sie zuerst eines herunter oder erstellen Sie eines](/de/guide/ownsand/base-images#linux-image). Sie benötigen die darin enthaltene Datei `vmlinux`.

Die Befehle verwenden `amd64`. Für ein Gerät mit der Architektur `arm64` ersetzen Sie `amd64` in jedem Befehl durch `arm64`.

## 1. Gasthilfsprogramm erstellen {#build-the-guest-helper}

Verwenden Sie den Quellcode der Agent-Version, die auf dem Gerät läuft. `ownsand-agent version` gibt die Version aus.

```sh
git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
mkdir ownsand-rootfs
cd ownsand-source
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ../ownsand-rootfs/ownsand-guest ./cmds/ownsand-guest
cp cmds/ownsand-guest/LICENSE ../ownsand-rootfs/LICENSE
cd ../ownsand-rootfs
```

Mit `CGO_ENABLED=0` wird die ausführbare Datei statisch gelinkt. Das Gasthilfsprogramm steht unter der Functional Source License. Die zugehörige Lizenzdatei muss im Image bleiben.

## 2. Dockerfile schreiben {#write-the-dockerfile}

Speichern Sie diese Datei unter dem Namen `Dockerfile` im Verzeichnis `ownsand-rootfs`. Passen Sie die Paketliste an Ihre Anforderungen an.

```dockerfile
FROM debian:trixie AS rootfs
RUN apt-get update \
  && apt-get install -y --no-install-recommends \
    bash build-essential ca-certificates curl git jq openssh-client \
    python3 tar unzip wget xz-utils zstd \
  && rm -rf /var/lib/apt/lists/*
COPY ownsand-guest /usr/sbin/ownsand-guest
COPY LICENSE /usr/share/licenses/ownsand-guest/LICENSE
RUN ln -sf ownsand-guest /usr/sbin/init && mkdir -p /var/lib/ownsand-guest

FROM debian:trixie AS image
ARG IMAGE_SIZE=4G
RUN apt-get update && apt-get install -y --no-install-recommends e2fsprogs
COPY --from=rootfs / /rootfs
RUN printf '127.0.0.1 localhost sandbox\n::1 localhost\n' > /rootfs/etc/hosts \
  && rm -f /rootfs/etc/resolv.conf && : > /rootfs/etc/resolv.conf \
  && truncate -s "$IMAGE_SIZE" /rootfs.ext4 \
  && mkfs.ext4 -q -F -L ownsand-root -d /rootfs /rootfs.ext4

FROM scratch
COPY --from=image /rootfs.ext4 /
```

Die erste Stufe legt den Inhalt des Images fest. Die zweite Stufe überträgt ihn in ein ext4-Dateisystem. Die letzte Stufe enthält nur das Ergebnis.

Wenn Sie eine andere Distribution verwenden möchten, ändern Sie die erste Stufe. In Debian, Ubuntu und Fedora ist `/sbin` ein Link auf `/usr/sbin`, sodass `/usr/sbin/init` auch unter `/sbin/init` erreichbar ist. Bei einer Distribution, in der `/sbin` ein eigenes Verzeichnis ist, erstellen Sie stattdessen den Link `/sbin/init`.

## 3. Image erstellen {#build-the-image}

```sh
docker build --platform linux/amd64 --output type=local,dest=out .
```

Das Ergebnis ist `out/rootfs.ext4`. Wenn `mkfs.ext4` die Meldung `Could not allocate block` ausgibt, reicht der Platz für den Inhalt nicht aus. Geben Sie eine größere Dateisystemgröße an:

```sh
docker build --platform linux/amd64 --build-arg IMAGE_SIZE=8G --output type=local,dest=out .
```

`IMAGE_SIZE` legt zugleich die Mindestgröße der Festplatte für eine Sandbox aus diesem Image fest. Halten Sie den Wert daher klein. Das Dateisystem jeder Sandbox wächst auf die von Ihnen angeforderte Festplattengröße an.

## 4. Image auf dem Gerät installieren {#install-the-image}

Kopieren Sie `out/rootfs.ext4` auf das Gerät und installieren Sie das Image. Die Pfade für macOS und Windows finden Sie unter [Basis-Images](/de/guide/ownsand/base-images#linux-image).

Auf einem Linux-Gerät:

```sh
sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
sudo install -m 0600 rootfs.ext4 /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

Sie müssen den Agenten nicht neu starten. Neue Sandboxes verwenden das neue Image.

## 5. Image testen {#test-the-image}

Erstellen Sie eine Sandbox, deren Festplatte mindestens so groß ist wie das Image. Der Wert für `--disk` wird in GiB angegeben.

```sh
delino ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 2h
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'head -2 /etc/os-release; df -h /; git --version'
```

Die Ausgabe zeigt den Namen der Distribution, ein Root-Dateisystem mit etwa 10 GiB und die Git-Version. So überprüfen Sie das Netzwerk und den Paketmanager:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y --no-install-recommends file'
```

Wenn die Sandbox im Zustand `failed` endet, lesen Sie die Seite [Fehlerbehebung](/de/guide/ownsand/troubleshooting#create-failed).

## Unterschiede zu einem installierten System

- `systemd` läuft nicht. Befehle wie `systemctl` schlagen fehl, und Pakete starten ihre Dienste nicht. Starten Sie einen Dienst mit seinem eigenen Befehl.
- `HOME` ist auf `/root` gesetzt. Ein Gasthilfsprogramm aus der Agent-Version 0.4.3 oder einer früheren setzt den Wert auf `/`. Wenn bei einem solchen Hilfsprogramm ein Programm das Home-Verzeichnis von root benötigt, verwenden Sie `--env HOME=/root`.
- Befehle werden als `root` ausgeführt. Um ein Programm als anderer Benutzer auszuführen, legen Sie den Benutzer im Dockerfile an und verwenden Sie einen Befehl wie `runuser`.
- Der Kernel bleibt unverändert und enthält keine ladbaren Module. Docker, FUSE-Dateisysteme und VPN-Programme, die ein Kernelmodul benötigen, funktionieren nicht.
- `/tmp` liegt im Arbeitsspeicher und kann höchstens die Hälfte des Arbeitsspeichers der Sandbox belegen. Setzen Sie für große temporäre Dateien `TMPDIR` auf ein Verzeichnis auf der Festplatte, etwa `/var/tmp`.

## Später weitere Tools hinzufügen

Es gibt zwei Möglichkeiten, Tools hinzuzufügen:

- **Dockerfile ändern** und das neue Image installieren. Verwenden Sie diese Methode für Tools, die alle Sandboxes benötigen. Sie können den Build wiederholen.
- **Eine Vorlage erstellen.** Erstellen Sie eine Sandbox, installieren Sie die Tools mit `delino ownsand sandbox exec`, erstellen Sie einen Snapshot und daraus eine [Vorlage](/de/guide/ownsand/snapshots-and-templates). Dafür benötigen Sie keinen Zugriff auf das Gerät.

## Nächste Schritte

- [Snapshots und Vorlagen](/de/guide/ownsand/snapshots-and-templates): Starten Sie Sandboxes, in denen Ihre Tools bereits installiert sind.
- [SandRun](/de/guide/sandrun): Verwenden Sie das Image oder eine Vorlage für GitHub Actions-Jobs und Entwicklungssitzungen.
