# Ihre Anwendung ausliefern

Ihre Benutzer müssen nichts von `byoa` wissen. Binden Sie die ausführbare Datei als Tauri-Sidecar in Ihre Anwendung ein, fügen Sie die Lizenzdateien hinzu und entscheiden Sie, wie die Benutzer einen Agenten erhalten.

## Dateien für die einzelnen Plattformen {#files}

Laden Sie die Dateien aus dem [Release `byoa@0.1.0`](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0) herunter. Tauri benötigt für jedes Rust-Ziel, für das Sie Ihre Anwendung erstellen, eine ausführbare Datei. Ihr Name setzt sich aus dem Namen des Sidecars, einem Bindestrich und dem Ziel zusammen.

| Datei im Release         | Rust-Ziel                   | Name in `src-tauri/binaries/`             |
| ------------------------ | --------------------------- | ----------------------------------------- |
| `byoa-darwin-arm64`      | `aarch64-apple-darwin`      | `my-app-byoa-aarch64-apple-darwin`        |
| `byoa-darwin-amd64`      | `x86_64-apple-darwin`       | `my-app-byoa-x86_64-apple-darwin`         |
| `byoa-linux-amd64`       | `x86_64-unknown-linux-gnu`  | `my-app-byoa-x86_64-unknown-linux-gnu`    |
| `byoa-linux-arm64`       | `aarch64-unknown-linux-gnu` | `my-app-byoa-aarch64-unknown-linux-gnu`   |
| `byoa-windows-amd64.exe` | `x86_64-pc-windows-msvc`    | `my-app-byoa-x86_64-pc-windows-msvc.exe`  |
| `byoa-windows-arm64.exe` | `aarch64-pc-windows-msvc`   | `my-app-byoa-aarch64-pc-windows-msvc.exe` |

Verwenden Sie einen eigenen Namen wie `my-app-byoa` und nicht `byoa`. Linux-Pakete installieren das Sidecar in `/usr/bin`, wo der Name `byoa` dazu führen könnte, dass eine separate Installation des Befehls überschrieben wird.

## Dateien beim Build herunterladen

Dieses Skript lädt die ausführbare Datei für eine Plattform herunter, überprüft sie und legt sie am richtigen Ort ab. Es lädt auch die Lizenzdateien herunter. Speichern Sie es als `scripts/get-byoa.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

version=0.1.0
name=my-app-byoa
target=${1:-$(rustc --print host-tuple)}

case "$target" in
  aarch64-apple-darwin) file=byoa-darwin-arm64 ;;
  x86_64-apple-darwin) file=byoa-darwin-amd64 ;;
  x86_64-unknown-linux-gnu) file=byoa-linux-amd64 ;;
  aarch64-unknown-linux-gnu) file=byoa-linux-arm64 ;;
  x86_64-pc-windows-msvc) file=byoa-windows-amd64.exe ;;
  aarch64-pc-windows-msvc) file=byoa-windows-arm64.exe ;;
  *) echo "no byoa for $target" >&2; exit 1 ;;
esac
extension=
[[ "$file" == *.exe ]] && extension=.exe

url="https://github.com/delinoio/mono/releases/download/byoa%40$version"
licenses="LICENSE NOTICE GO-LICENSE THIRD-PARTY-LICENSES.txt"
download=$(mktemp -d)
trap 'rm -rf "$download"' EXIT
for name_in_release in "$file" SHA256SUMS $licenses; do
  curl -fsSL -o "$download/$name_in_release" "$url/$name_in_release"
done
if command -v sha256sum >/dev/null; then
  (cd "$download" && sha256sum --check --ignore-missing SHA256SUMS)
else
  (cd "$download" && shasum -a 256 --check --ignore-missing SHA256SUMS)
fi

mkdir -p src-tauri/binaries src-tauri/byoa-licenses
install -m 0755 "$download/$file" "src-tauri/binaries/$name-$target$extension"
for license in $licenses; do
  install -m 0644 "$download/$license" "src-tauri/byoa-licenses/$license"
done
```

Führen Sie das Skript vor `tauri dev` und `tauri build` aus:

```sh
bash scripts/get-byoa.sh
bash scripts/get-byoa.sh x86_64-apple-darwin
```

Der erste Befehl verwendet das Ziel Ihres Rechners. Fügen Sie `src-tauri/binaries` und `src-tauri/byoa-licenses` zu `.gitignore` hinzu.

### Universelle macOS-Anwendungen

Für das Ziel `universal-apple-darwin` benötigt Tauri drei Dateien: eine für jede Architektur und eine, die beide enthält. Laden Sie die beiden Dateien mit dem Skript herunter und führen Sie sie zusammen:

```sh
cd src-tauri/binaries
lipo -create -output my-app-byoa-universal-apple-darwin \
  my-app-byoa-aarch64-apple-darwin my-app-byoa-x86_64-apple-darwin
```

## Bundle konfigurieren {#configure-the-bundle}

Fügen Sie in `src-tauri/tauri.conf.json` die ausführbare Datei und die Lizenzen zum Objekt `bundle` hinzu:

```json
{
  "bundle": {
    "externalBin": ["binaries/my-app-byoa"],
    "resources": { "byoa-licenses/": "licenses/byoa/" }
  }
}
```

Die Lizenzdateien sind nicht optional. Eine Anwendung, die `byoa` enthält, muss auch `LICENSE`, `NOTICE`, `GO-LICENSE` und `THIRD-PARTY-LICENSES.txt` enthalten.

`tauri build` und `cargo build` schlagen fehl, wenn die ausführbare Datei für das Ziel fehlt.

## Ausführbare Datei zur Laufzeit finden

Tauri legt das Sidecar neben der ausführbaren Datei Ihrer Anwendung ab und entfernt das Ziel aus dem Dateinamen. Das gilt sowohl für `tauri dev` als auch für die Bundles:

| Umgebung        | Pfad des Sidecars                             |
| --------------- | --------------------------------------------- |
| `tauri dev`     | `src-tauri/target/debug/my-app-byoa`          |
| macOS-Anwendung | `My App.app/Contents/MacOS/my-app-byoa`       |
| Linux-Paket     | `/usr/bin/my-app-byoa`                        |
| Windows         | `my-app-byoa.exe` im Installationsverzeichnis |

Leiten Sie den Pfad vom Pfad Ihrer eigenen ausführbaren Datei ab und übergeben Sie ihn an `command_path`, wie im [Tauri-Beispiel](/de/guide/byoa/tauri#set-the-policy) gezeigt.

Bei Verwendung der Laufzeitumgebung `tauri-runtime-cef` legt ein Debian- oder RPM-Paket Ihre ausführbare Datei in `/usr/share/<product-name>` ab, das Sidecar jedoch in `/usr/bin`. Suchen Sie in diesem Fall unter Linux auch in `/usr/bin` nach dem Sidecar.

Installieren Sie jedes Bundle auf einem frisch eingerichteten Rechner und prüfen Sie, ob die Liste der Agenten angezeigt wird. Wenn der Pfad falsch ist, zeigt die Anwendung **BYOA ist nicht installiert** an.

## Anwendung signieren

- Die ausführbaren macOS-Dateien des Releases wurden von Delino signiert und notarisiert. Signieren und notarisieren Sie Ihre vollständige Anwendung wie gewohnt.
- Die ausführbaren Windows-Dateien sind nicht signiert. Signieren Sie sie zusammen mit Ihrer Anwendung.

## Benutzern einen Agenten bereitstellen

BYOA enthält keinen Agenten und installiert auch keinen. Sie haben folgende Möglichkeiten:

- **Der Benutzer installiert den Agenten.** Die React-Komponente `AgentSetup` zeigt den offiziellen Installationsbefehl mit einer Schaltfläche zum Kopieren und einer Schaltfläche **Erneut prüfen** an. Sie müssen dafür keinen Code schreiben.
- **Ihre Anwendung installiert den Agenten.** Führen Sie das offizielle Installationsprogramm des Anbieters über Ihren eigenen Einrichtungsbildschirm aus. Fragen Sie anschließend die Agenten erneut ab.
- **Sie kennen den Pfad.** Geben Sie in der Richtlinie für `agent_path` den absoluten Pfad an. BYOA verwendet dann keine andere Installation dieses Agenten.

Verwenden Sie immer das unveränderte Programm des Anbieters und lesen Sie zuerst [die Nutzungsbedingungen des Anbieters](/de/guide/byoa/agents#vendor-terms).

## byoa aktualisieren

1. Ändern Sie die Version im Downloadskript und den `tag` in `Cargo.toml` auf das neue Release.
2. Aktualisieren Sie die drei npm-Pakete gemeinsam. Sie haben immer dieselbe Version.
3. Erstellen Sie Ihre Anwendung und testen Sie die Liste der Agenten, eine Anmeldung, einen Durchlauf mit einer Berechtigungsanfrage und einen abgebrochenen Durchlauf.

Der Befehl, das Plugin und die npm-Pakete können unterschiedliche Versionen haben. Sie funktionieren zusammen, wenn sie dieselbe Hauptversion des Protokolls verwenden. Andernfalls zeigt die Anwendung **BYOA muss aktualisiert werden** an.

## Nächste Schritte

- Unter [Sicherheit und Daten](/de/guide/byoa/security) finden Sie eine Checkliste für Ihre Veröffentlichung.
- Unter [Fehlerbehebung](/de/guide/byoa/troubleshooting) finden Sie eine Liste der Fehler, die Ihren Benutzern angezeigt werden können.
