# Delino CLI

[Laden Sie die ausführbare Datei herunter und überprüfen Sie sie](/de/guide/getting-started/downloads). Öffnen Sie dann ein neues Terminal. Für diese Befehle sind keine Zugangsdaten erforderlich:

```sh
delino version
delino help
delino ownsand help
delino sandcrew help
delino sandflow help
delino sandrun help
```

## Den passenden Schlüssel für die Aufgabe auswählen

- [OwnSand-Befehle](/de/guide/ownsand/cli#sign-in) verwenden einen persönlichen Schlüssel oder einen Organisationsschlüssel in `OWNSAND_API_KEY`. Setzen Sie `OWNSAND_ORG` auf die ID der Organisation, nicht auf den Namen, der in ihrer URL steht. Testen Sie den Zugriff mit `delino ownsand device list`.
- [SandRun-Befehle](/de/guide/sandrun/cli) verwenden für Entwicklungssitzungen einen persönlichen Schlüssel in `SANDRUN_API_KEY`. Setzen Sie `SANDRUN_ORG` auf die ID der Organisation. Testen Sie den Zugriff mit `delino sandrun session profiles`. Verwenden Sie für die Verwaltung die Konsole.
- [SandCrew-Befehle](/de/guide/sandcrew) verwenden `SANDCREW_API_KEY` und `SANDCREW_ORG`.
- [SandFlow-Befehle](/de/guide/sandflow) verwenden `SANDFLOW_API_KEY` und `SANDFLOW_ORG`.
- Der [Delino-MCP-Server](/de/guide/sandrun/mcp) (`delino mcp`) stellt Gateway (standardmäßig schreibgeschützt) und die konfigurierten Sand-Dienste bereit. Er verwendet den API-Schlüssel jedes Dienstes (oder `delino login` für Sand-Dienste sowie Gateway-Zugangsdaten für Gateway) und unterstützt `delino mcp install` zum Registrieren unterstützter Clients.

Fügen Sie keinen Schlüssel in eine Befehlszeile ein. [Lesen Sie ihn ohne Anzeige der Eingabe ein](/de/guide/getting-started/downloads#access) oder stellen Sie ihn über den Secret-Speicher Ihres Automatisierungssystems bereit. Der Schlüssel eines Produkts berechtigt nicht zum Zugriff auf ein anderes Produkt.

## Produktübergreifende Befehle

`delino login` setzt einen registrierten Mandanten und eine registrierte Anwendung voraus. Die veröffentlichten Dateien enthalten keine Standardregistrierung. Wenn eine Fehlermeldung auf einen fehlenden Mandantenendpunkt oder eine fehlende Anwendungs-ID hinweist, verwenden Sie einen Schlüssel oder [Delino Console](/de/guide/getting-started/console).

Wenn Sie über einen registrierten Logto-Mandanten und eine registrierte Anwendung verfügen, legen `DELINO_LOGTO_ENDPOINT` und `DELINO_LOGTO_APP_ID` fest, welche Registrierung verwendet wird. Folgen Sie den Anweisungen von `delino login` zur Anmeldung im Browser. `delino whoami` liest die gespeicherten Zugangsdaten offline aus. Der Befehl prüft weder einen API-Schlüssel noch die aktuellen Zugriffsrechte. `delino logout` löscht die gespeicherten Zugangsdaten und versucht, die Anmeldung zu widerrufen. API-Schlüssel werden dabei nicht widerrufen. Widerrufen Sie diese im jeweiligen Produkt, das sie ausgestellt hat.

Probieren Sie für Skripte `delino version --output json` aus. Produktübergreifende Befehle akzeptieren nach dem Befehlsnamen die Optionen `--output text` oder `--output json`, `--no-color`, `--verbose` und `--help`. Ergebnisse werden über die Standardausgabe ausgegeben. Eingabeaufforderungen, Warnungen und Fehler werden über die Standardfehlerausgabe ausgegeben. Die Exitcodes sind 0 bei Erfolg, 1 bei einem Fehler, 2 bei falscher Verwendung und 130 bei einer Unterbrechung. Produktspezifische Befehle haben eigene Optionen und Exitcodes.
