# DeliDev installieren und aktualisieren

Öffnen Sie die [DeliDev-Releases](https://github.com/delinoio/mono/releases?q=delidev&expanded=true). Wählen Sie ein veröffentlichtes Release mit dem Tag `@apps/delidev@<version>`. Laden Sie die Installationsdatei und `SHA256SUMS` aus diesem Release herunter. [Überprüfen Sie die Prüfsumme](/de/guide/getting-started/downloads#check) anhand des Namens der Installationsdatei, bevor Sie die Datei öffnen.

## Installationsdatei für den Desktop auswählen

- **macOS:** Wählen Sie das Disk-Image `arm64` für Apple-Chips oder `x64` für Intel-Prozessoren. Öffnen Sie die `.dmg`-Datei, kopieren Sie DeliDev in den Ordner „Programme“ und öffnen Sie die Kopie. Das Archiv `.app.tar.gz` ist für Updates vorgesehen. DeliDev benötigt macOS 13 oder neuer.
- **Windows x64:** Führen Sie die Installationsdatei aus, deren Name auf `setup.exe` endet. Sie installiert die App für Ihr Benutzerkonto ohne Administratorrechte.
- **Linux x64:** Öffnen Sie die `.deb`- oder `.rpm`-Datei mit Ihrem Paketmanager. Für eine eigenständige Kopie laden Sie das AppImage herunter, markieren Sie es in den Dateieigenschaften als ausführbar und öffnen Sie es.

Mobile Builds sind für interne Tests vorgesehen. Diese Desktop-Dateien lassen sich nicht auf einem Smartphone installieren.

## App aktualisieren

Beim Start suchen die macOS-App, die Windows-App und das AppImage nach einem Update, laden es herunter und überprüfen die Signatur. Beenden Sie die App, um ein verifiziertes Update zu installieren, und öffnen Sie sie erneut, um die neue Version auszuführen. Unter macOS benötigen Sie Schreibzugriff sowohl auf die App als auch auf den Ordner, in dem sie sich befindet. Andernfalls installieren Sie das neue Disk-Image manuell.

Bei Debian- und RPM-Installationen laden Sie das neue Paket herunter, überprüfen Sie es und installieren Sie es anschließend mit dem Paketmanager. Überprüfen Sie nach dem Neustart die Version in den **Einstellungen**.
