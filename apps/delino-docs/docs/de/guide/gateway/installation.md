# Installation

Installieren Sie eine einzige ausführbare Datei, die den Server, die Webkonsole und das Kommandozeilenwerkzeug enthält. Sie können ein Linux-Archiv, ein Container-Image oder den Quellcode verwenden.

Wenn Sie Docker, aber keinen PostgreSQL-Server haben, verwenden Sie stattdessen [Docker Compose](/de/guide/gateway/docker-compose). Damit werden die Datenbank und der Installationsschlüssel für Sie erstellt.

## Voraussetzungen

Sie benötigen:

- Einen Linux-Host mit einem `amd64`- oder `arm64`-Prozessor oder ein System, auf dem Linux-Container ausgeführt werden können.
- Eine PostgreSQL-Datenbank, die ausschließlich das Gateway verwendet, und eine Datenbankrolle, die darin Tabellen erstellen kann.
- `openssl` zum Erstellen des Installationsschlüssels.

Sie benötigen kein Delino-Konto.

## Installation aus dem Linux-Archiv {#archive}

1. Öffnen Sie die [Releases von Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) und wählen Sie eine Version aus.
2. Laden Sie `delino-gateway-v<version>-linux-<arch>.tar.gz` für `amd64` oder `arm64` sowie `SHA256SUMS` aus demselben Release herunter.
3. Überprüfen Sie den Download:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

4. Entpacken Sie das Archiv und installieren Sie die ausführbare Datei:

   ```sh
   tar -xzf delino-gateway-v<version>-linux-<arch>.tar.gz
   sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
   ```

5. Überprüfen Sie die Installation. Der Befehl gibt die Version aus, zum Beispiel `Version: v0.2.1`.

   ```sh
   delino-gateway version
   ```

Das Archiv enthält außerdem `LICENSE`, `NOTICE` und `THIRD_PARTY_NOTICES`. Behalten Sie diese Dateien bei, wenn Sie die ausführbare Datei an andere weitergeben.

## Container-Image verwenden

Das Image enthält dieselbe ausführbare Datei. Docker wählt die Architektur aus.

```sh
docker pull ghcr.io/delinoio/mono/delino-gateway:v<version>
docker run --rm ghcr.io/delinoio/mono/delino-gateway:v<version> version
```

- Der Einstiegspunkt ist `delino-gateway`, der Standardbefehl ist `serve`.
- Der Container lauscht auf Port 8080 an allen Netzwerkschnittstellen, da das Image `ADDR` auf `:8080` setzt.
- Der Prozess läuft unter der Benutzer-ID 65532. Er benötigt kein beschreibbares Volume.

Geben Sie immer eine Version an. Um die Version zu ändern, folgen Sie der [Upgrade-Anleitung](/de/guide/gateway/backup-upgrade#upgrade).

## Aus dem Quellcode kompilieren {#build}

Verwenden Sie dieses Verfahren für Systeme, für die es kein Release gibt, etwa macOS. Sie benötigen Git, Go 1.26.1 oder höher, Node.js 24 und pnpm 10.26.2.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
pnpm install --frozen-lockfile
pnpm exec turbo run build --filter=@apps/delino-gateway
go install -tags=gateway_console ./oss/gateway/cmd/delino-gateway
```

Fügen Sie das Go-Verzeichnis für ausführbare Dateien zu Ihrem `PATH` hinzu. `go env GOPATH` gibt das übergeordnete Verzeichnis aus. Die ausführbaren Dateien befinden sich in `bin`.

Ohne `-tags=gateway_console` enthält die ausführbare Datei nur die API und das Kommandozeilenwerkzeug. Die Webseite antwortet mit dem Statuscode 503 und dem Text `This Gateway build includes the API and CLI only.` Eine aus dem Quellcode kompilierte ausführbare Datei gibt als Version `dev` an.

## Installationsschlüssel erstellen {#master-key}

Das Gateway verschlüsselt seinen gespeicherten Zustand mit einem einzigen Schlüssel, dem Installationsschlüssel. Erstellen Sie ihn einmal pro Installation:

```sh
openssl rand -base64 32
```

Speichern Sie den Wert in einem Secrets-Manager und stellen Sie ihn jedem Gateway-Prozess als `MASTER_KEY` zur Verfügung.

**Warnung:** Wenn Sie den Installationsschlüssel verlieren, kann niemand mehr den gespeicherten Zustand lesen. Das Gateway kann den Schlüssel einer bestehenden Installation nicht ersetzen.

## Eigentümerkonto erstellen {#bootstrap}

1. Stellen Sie die Datenbank-URL und den Installationsschlüssel aus Ihrem Secrets-Manager als Umgebungsvariablen bereit. So geben Sie die Werte in Bash von Hand ein:

   ```bash
   read -rs -p 'Database URL: ' DATABASE_URL
   read -rs -p 'Installation key: ' MASTER_KEY
   export DATABASE_URL MASTER_KEY
   ```

   Die Datenbank-URL hat das Format `postgres://<user>:<password>@<host>:5432/<database>?sslmode=verify-full`. Für eine Datenbank auf demselben Host ohne TLS verwenden Sie `sslmode=disable`.

2. Erstellen Sie das Eigentümerkonto. Das Passwort muss 12 bis 1024 Byte lang sein.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

   Wenn Sie das Container-Image verwenden, übergeben Sie das Passwort über eine Pipe an dasselbe Image:

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker run --rm -i -e DATABASE_URL -e MASTER_KEY \
       ghcr.io/delinoio/mono/delino-gateway:v<version> bootstrap owner@example.org --json >/dev/null
   unset password
   ```

Der Befehl erstellt die Tabellen, das Eigentümerkonto sowie eine Organisation, ein Team und einen Arbeitsbereich mit dem Namen `Default`. Er gibt außerdem eine persönliche Sitzung aus, die als Zugangsnachweis dient. In den Beispielen wird diese Ausgabe verworfen.

Sie können `bootstrap` nur einmal pro Datenbank ausführen. Beim zweiten Mal schlägt der Befehl mit der Meldung `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login` fehl.

## Server starten

```sh
delino-gateway serve
```

Mit dem Container-Image:

```sh
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL -e MASTER_KEY \
  ghcr.io/delinoio/mono/delino-gateway:v<version>
```

Der Server schreibt `gateway started` in die Standardfehlerausgabe. Öffnen Sie anschließend `http://127.0.0.1:8080`. Die Seite **Bei Delino Gateway anmelden** wird geöffnet.

Innerhalb eines Containers bezeichnet `localhost` den Container selbst. Verwenden Sie eine Datenbankadresse, die der Container erreichen kann.

Standardmäßig akzeptiert der Server nur Verbindungen vom selben Host. Lesen Sie den Abschnitt [Bereitstellung](/de/guide/gateway/deployment), bevor Sie Verbindungen von anderen Hosts zulassen.

## Nächste Schritte

- Im [Schnellstart](/de/guide/gateway/quickstart) senden Sie Ihre erste Anfrage.
- Die [Einstellungsreferenz](/de/guide/gateway/settings) listet alle Umgebungsvariablen auf.
