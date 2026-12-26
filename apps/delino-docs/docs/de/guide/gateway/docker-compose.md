# Docker Compose

`delino-gateway init` erstellt eine vollständige Installation für einen einzelnen Host: PostgreSQL, das Gateway und einen zufällig generierten Installationsschlüssel. Verwenden Sie diesen Befehl, wenn Sie keinen PostgreSQL-Server haben.

## Voraussetzungen

- Installieren Sie Docker mit Compose 2 oder höher sowie Bash.
- [Installieren Sie die ausführbare Datei](/de/guide/gateway/installation#archive) oder verwenden Sie das Container-Image, wie im nächsten Abschnitt beschrieben. Sie benötigen Version 0.3.0 oder höher.

## Installation erstellen {#create}

1. Erstellen Sie die Dateien. Der Befehl legt das Verzeichnis `delino-gateway` an:

   ```bash
   delino-gateway init delino-gateway
   cd delino-gateway
   ```

   Wenn Sie die ausführbare Datei nicht haben, etwa unter macOS, führen Sie denselben Befehl über das Container-Image aus:

   ```bash
   docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
     ghcr.io/delinoio/mono/delino-gateway:v<version> init delino-gateway
   cd delino-gateway
   ```

2. Starten Sie die Dienste und warten Sie, bis das Gateway bereit ist:

   ```bash
   docker compose up -d --wait
   curl --fail --silent --retry 30 --retry-delay 1 --retry-all-errors http://127.0.0.1:8080/readyz
   ```

3. Erstellen Sie einmalig das Eigentümerkonto. Das Passwort muss 12 bis 1024 Byte lang sein.

   ```bash
   IFS= read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker compose run --rm -T gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

4. Öffnen Sie `http://127.0.0.1:8080` und melden Sie sich an.

Ein KI-Agent kann die ersten beiden Schritte ausführen. Er darf die Datei `.env` nicht lesen. Das Passwort muss ein Mensch eingeben.

## Dateien {#files}

| Datei          | Inhalt                                                                                                           |
| -------------- | ---------------------------------------------------------------------------------------------------------------- |
| `compose.yaml` | PostgreSQL und das Gateway-Image in derselben Version wie der Befehl. Das Gateway lauscht auf `127.0.0.1`.       |
| `.env`         | Der zufällig generierte Installationsschlüssel und das Datenbankpasswort. Nur Ihr Benutzerkonto hat Lesezugriff. |
| `.gitignore`   | Schließt `.env` von der Versionsverwaltung mit Git aus.                                                          |

**Warnung:** Bewahren Sie eine Kopie von `.env` in einem Secret-Manager getrennt von den Datenbanksicherungen auf. Wenn Sie die Datei verlieren, kann niemand mehr die gespeicherten Daten lesen.

`init` überschreibt niemals eine Datei. Wenn die Installation bereits existiert, listet der Befehl ihre Dateien auf. Wenn nur eine der beiden Dateien `compose.yaml` und `.env` vorhanden ist, bricht der Befehl ab und fordert Sie auf, die andere Datei wiederherzustellen. Er bricht auch ab, wenn das Verzeichnis ein anderes Compose-Projekt oder eine `.gitignore` enthält, die `.env` nicht ausschließt.

## Optionen {#options}

| Option          | Standardwert                             | Bedeutung                                                                                                             |
| --------------- | ---------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `--image <ref>` | Veröffentlichtes Image derselben Version | Gateway-Image. Wenn Sie die ausführbare Datei selbst aus dem Quellcode erstellt haben, ist diese Option erforderlich. |
| `--port <port>` | `8080`                                   | Port auf `127.0.0.1`.                                                                                                 |
| `--dry-run`     | Aus                                      | Zeigt die Dateinamen, das Image und die Adresse an, ohne Dateien zu schreiben.                                        |
| `--json`        | Aus                                      | Gibt das Ergebnis als JSON aus. Das Ergebnis enthält keine Secrets.                                                   |

## Installation betreiben {#operate}

Führen Sie diese Befehle in dem Verzeichnis aus, das `compose.yaml` enthält.

- **Einstellungen:** Fügen Sie weitere [Einstellungen](/de/guide/gateway/settings) wie `REQUEST_TTL` zum Abschnitt `environment` des Dienstes `gateway` hinzu. Ändern Sie nach dem ersten Start weder `MASTER_KEY` noch das Datenbankpasswort oder den Projektnamen (`name`).
- **Sicherung:** Sichern Sie die Datenbank und bewahren Sie die Sicherungsdatei getrennt von `.env` auf. Für die Wiederherstellung benötigen Sie beide Dateien.

  ```bash
  docker compose exec -T postgres pg_dump -U delino_gateway -Fc delino_gateway > gateway.dump
  ```

- **Upgrade:** Lesen Sie den Abschnitt [Upgrade](/de/guide/gateway/backup-upgrade#upgrade) und erstellen Sie eine Sicherung. Ändern Sie dann das Image-Tag des Dienstes `gateway` und führen Sie `docker compose up -d --wait` aus. Behalten Sie die Hauptversion von PostgreSQL bei.
- **Remotezugriff:** Der Gateway-Port akzeptiert nur Verbindungen vom Host. Schalten Sie einen [TLS-Endpunkt](/de/guide/gateway/deployment#tls) vor. PostgreSQL hat keinen öffentlichen Port.
- **Entfernung:** `docker compose down` behält die Daten bei. `docker compose down --volumes` löscht die Datenbank unwiderruflich.

## Nächste Schritte

- Der [Schnellstart](/de/guide/gateway/quickstart) zeigt, wie Sie ein Mock-Modell konfigurieren und die erste Anfrage senden. Beginnen Sie mit dem Abschnitt zur Konsole oder zur CLI.
- [Anbieter und Schlüssel](/de/guide/gateway/providers) zeigt, wie Sie einen echten Anbieter anbinden.
- [Pools aus eigenen Konten](/de/guide/gateway/account-pools) zeigt, wie Sie Ihre KI-Abonnements verbinden.
- [Mit einem KI-Agenten betreiben](/de/guide/gateway/ai-agents) zeigt, wie ein Agent die Installation für Sie verwaltet.
