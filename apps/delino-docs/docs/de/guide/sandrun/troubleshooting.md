# Fehlerbehebung

Suchen Sie nach dem Status oder der Meldung, die Sie sehen. Auf den Seiten **Anfragen** und **Runner** in der [SandRun-Konsole](https://sandrun.delino.io) finden Sie den **Beendigungsgrund** für fehlgeschlagene Aufgaben. Unter [Warteschlange und Runner](/de/guide/sandrun/queue) werden alle Status und Gründe erläutert.

## Einrichtung

| Meldung oder Problem                                                                            | Ursache und Lösung                                                                                                                                          |
| ----------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)`                    | Sie haben einen Schlüssel eines anderen Typs eingegeben. Erstellen Sie einen Schlüssel in der OwnSand-Konsole, nicht in SandRun.                            |
| `invalid ownsand_api_key: OwnSand rejected the key`                                             | Der Schlüssel ist falsch oder wurde widerrufen. Erstellen Sie einen neuen Schlüssel.                                                                        |
| `invalid ownsand_api_key: the key does not belong to OwnSand organization ...`                  | Die Organisations-ID und der Schlüssel stammen aus verschiedenen Organisationen.                                                                            |
| `another SandRun organization links this OwnSand organization`                                  | Eine OwnSand-Organisation kann nur mit einer SandRun-Organisation verknüpft sein. Entfernen Sie zuerst die andere Verknüpfung.                              |
| **Auftragsverteilung gestoppt**                                                                 | OwnSand hat den gespeicherten API-Schlüssel abgelehnt. [Ersetzen Sie den Schlüssel](/de/guide/sandrun/ownsand-link).                                        |
| **Keine Geräte** im **Gerätepool**                                                              | Die OwnSand-Organisation hat keine Geräte. [Fügen Sie ein Gerät hinzu](/de/guide/ownsand/quickstart).                                                       |
| `invalid state: unknown, expired, already used or created by another user or organization; ...` | Der GitHub-Installationslink ist älter als 10 Minuten oder wurde bereits verwendet. Wählen Sie erneut **GitHub verbinden**.                                 |
| `the installation is on a personal account; ...`                                                | Installieren Sie die App in einer GitHub-Organisation.                                                                                                      |
| `the installation is linked to another SandRun organization`                                    | Heben Sie zuerst die Verknüpfung in der anderen SandRun-Organisation auf.                                                                                   |
| `invalid source.ownsand_template_id: the linked OwnSand organization has no such template`      | Die Vorlagen-ID ist falsch oder die Vorlage befindet sich in einer anderen OwnSand-Organisation. Geben Sie die ID der Vorlage ein, nicht die des Snapshots. |
| `a runner profile names this agent integration; delete the profile first`                       | Löschen Sie zuerst die Runner-Profile der Integration.                                                                                                      |

## Eine Anfrage bleibt in der Warteschlange

1. Wenn die Konsole **Auftragsverteilung gestoppt** anzeigt, ersetzen Sie den OwnSand-API-Schlüssel.
2. Prüfen Sie auf der Seite **Übersicht** den **Gerätepool**. Ein Gerät muss **Online** sein und über genügend freie vCPUs, Arbeitsspeicher und Speicherplatz für das Profil verfügen. Auch Sandboxes, die nicht von SandRun erstellt wurden, beanspruchen Kapazität.
3. Zählen Sie bei macOS die macOS-Sandboxes auf dem Mac. Das Limit liegt bei zwei. Bei einer macOS-Vorlage kann nur eine Sandbox mit diesem Ursprung ausgeführt werden. Die Sandbox, aus der Sie die Vorlage erstellt haben, zählt dabei ebenfalls. Siehe [Runner-Images](/de/guide/sandrun/images).
4. Wenn ein Runner im Status **Wird erstellt** bleibt, prüfen Sie den Abrechnungsstatus in OwnSand. Ohne Guthaben oder aktives Abonnement lehnt OwnSand neue Sandboxes ab. Die Anfrage wird fortgesetzt, sobald Sie das [Abrechnungsproblem](/de/guide/accounts-billing/non-payment) behoben haben.
5. Wenn andere Anfragen eine höhere Priorität haben, warten Sie oder ändern Sie die Priorität im Profil. Die Änderung gilt nur für neue Anfragen.

## Kein geeignetes Gerät

Kein Gerät kann das Profil ausführen, selbst wenn es im Leerlauf ist. Die häufigsten Ursachen sind:

- Das Profil benötigt mehr vCPUs, Arbeitsspeicher oder Speicherplatz, als die Limits der einzelnen Geräte zulassen.
- Sie haben in OwnSand keine Limits für das Gerät festgelegt. Ein neues Gerät führt erst dann Sandboxes aus, wenn ein Administrator die Limits festgelegt hat.
- Das Gastbetriebssystem ist macOS, aber kein Mac mit Apple-Chip verfügt über das macOS-Basis-Image.
- Die Vorlage stammt aus einem Snapshot, der nicht exportiert wurde, und das Gerät mit dem Snapshot ist in der Organisation nicht mehr verfügbar.
- Die Vorlage hat eine andere Architektur als die Geräte.

## Runner-Start fehlgeschlagen

SandRun hat drei Versuche unternommen. Die Konsole zeigt die genaue Ursache nicht an. Erstellen Sie in OwnSand eine Sandbox aus derselben Quelle und prüfen Sie die folgenden Punkte:

1. Das Image enthält alle [für diese Art von Aufgaben erforderlichen Tools](/de/guide/sandrun/images). Das Linux-Basis-Image, das nur BusyBox enthält, kann keine GitHub Actions-Jobs oder Agentensitzungen ausführen.
2. Die Sandbox kann eine Internetverbindung herstellen und Dateien von `github.com`, `claude.ai`, `cursor.com` oder `cli.devin.ai` herunterladen.
3. Der im Profil festgelegte Datenträger ist mindestens so groß wie der Datenträger der Vorlage und bietet Platz für das Runner-Programm.
4. Bei Entwicklungssitzungen verweist der Arbeitsbereichspfad nicht auf eine vorhandene Datei.
5. Bei einer OwnSand-Vorlage ist die Vorlage noch vorhanden.

## GitHub Actions

| Problem                                                                                               | Ursache und Lösung                                                                                                                                                                                                                                                      |
| ----------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Der Job befindet sich in GitHub in der Warteschlange, aber SandRun zeigt keine Anfrage an             | Die App ist nicht für das Repository installiert, `runs-on` enthält andere Labels als ein einzelnes SandRun-Label und `self-hosted`, kein Profil hat diesen Namen oder die Installation ist nicht **Aktiv**. Beheben Sie das Problem und führen Sie den Job erneut aus. |
| Ein Runner hat den Status **Wartet auf Aufträge**, aber der Job bleibt in der Warteschlange           | Die Runner-Gruppe lässt das Repository nicht zu. Ändern Sie die Gruppe in den Einstellungen der GitHub-Organisation.                                                                                                                                                    |
| Die Anfrage hat den Status **Abgelaufen** und der Job bleibt in der Warteschlange                     | Die Anfrage hat zu lange gewartet. Brechen Sie den Job in GitHub ab und führen Sie ihn erneut aus oder erhöhen Sie die maximale Wartezeit in der Warteschlange im Profil.                                                                                               |
| Der Job wird beendet und GitHub meldet, dass die Verbindung zum Runner verloren gegangen ist          | Prüfen Sie den Beendigungsgrund des Runners. Erhöhen Sie bei `MAX_TTL_EXPIRED` die maximale TTL. Prüfen Sie bei anderen Gründen das Gerät.                                                                                                                              |
| Ein Schritt schlägt mit `command not found` fehl                                                      | Das Tool ist nicht im Image enthalten. Fügen Sie es der [Vorlage](/de/guide/sandrun/images) hinzu oder installieren Sie es im Job.                                                                                                                                      |
| Sie können ein Profil nicht speichern: `a previous runner profile still holds this GitHub label; ...` | Ein Runner eines früheren Profils mit diesem Namen ist noch aktiv. Warten Sie, bis er beendet ist, und versuchen Sie es erneut.                                                                                                                                         |

## Agentensitzungen

| Problem                                                          | Ursache und Lösung                                                                                                                                                                                                              |
| ---------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Für eine Sitzung wird keine Anfrage angezeigt                    | Die Integration hat kein Runner-Profil, die OwnSand-Verknüpfung ist nicht aktiv, die Zugangsdaten sind ungültig oder der Pool- bzw. Outpost-Name ist falsch. Prüfen Sie diese Punkte und geben Sie die Zugangsdaten erneut ein. |
| `invalid guest_os: no guest OS is verified for OPENAI_CODEX yet` | OpenAI Codex ist in dieser Version nicht verfügbar.                                                                                                                                                                             |
| Claude Code-Anfragen enden mit dem Status **Abgelaufen**         | Innerhalb von 15 Minuten war kein Runner bereit. Erhöhen Sie die Kapazität oder die Priorität oder legen Sie eine Anzahl vorgehaltener Sandboxes fest.                                                                          |
| Die Sitzung startet, aber das Repository lässt sich nicht klonen | Das Image enthält keine Git-Zugangsdaten für das private Repository. Siehe den Abschnitt zu Ihrem Anbieter unter [Agentensitzungen](/de/guide/sandrun/agent-sessions).                                                          |
| **Runner verloren** während einer Sitzung                        | Die Sandbox hat ein Zeitlimit erreicht oder das Agentenprogramm wurde beendet. Prüfen Sie den Beendigungsgrund des Runners.                                                                                                     |
| Sie können die Integration nicht löschen                         | Ein Runner-Profil verwendet sie noch oder eine Sitzung ist noch aktiv.                                                                                                                                                          |

## CLI und Entwicklungssitzungen

| Meldung                                                                            | Ursache und Lösung                                                                                                                                                                                                    |
| ---------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'sandrun login' or set SANDRUN_API_KEY`                        | Die Variable `SANDRUN_API_KEY` ist in diesem Terminal nicht gesetzt.                                                                                                                                                  |
| `logto: the tenant endpoint and the application ID are required ...`               | `sandrun login` ist in dieser Version nicht verfügbar. Verwenden Sie einen API-Schlüssel. Siehe [CLI-Referenz](/de/guide/sandrun/cli).                                                                                |
| `unauthenticated: invalid personal API key`                                        | Der Schlüssel ist falsch, abgelaufen oder wurde widerrufen. Erstellen Sie einen neuen Schlüssel.                                                                                                                      |
| `permission_denied: a personal API key is accepted only on DevSessionService RPCs` | Der Befehl erfordert eine Anmeldung. Verwenden Sie die Konsole.                                                                                                                                                       |
| `not_found: organization not found`                                                | Der Schlüssel gehört zu einer anderen Organisation oder Sie sind kein Mitglied mehr. Prüfen Sie `--org` und `SANDRUN_ORG`.                                                                                            |
| `this command needs an organization: ...`                                          | Führen Sie `sandrun org use <organization-id>` aus.                                                                                                                                                                   |
| `no dev session profile is named "..."`                                            | Verwenden Sie einen Namen aus der Ausgabe von `sandrun session profiles`. Profile für andere Arten von Aufgaben werden dort nicht angezeigt.                                                                          |
| `the per-user dev session limit of the organization is reached`                    | Löschen Sie eine Sitzung, die Sie nicht benötigen, oder bitten Sie einen Administrator, das Limit zu erhöhen.                                                                                                         |
| `the dev session is not RUNNING`                                                   | Die Sitzung wartet, wird gestartet, ist pausiert oder wurde beendet. Führen Sie `sandrun session get <session-id>` aus. Um eine pausierte Sitzung fortzusetzen, führen Sie `sandrun session resume <session-id>` aus. |
| `only the session owner can run commands and transfer files`                       | Sie können die Sitzung eines anderen Mitglieds nicht verwenden. Erstellen Sie eine eigene Sitzung.                                                                                                                    |
| `the command could not start (program-not-found): ...`                             | Das Programm ist nicht im Image enthalten oder nicht im `PATH` zu finden. Verwenden Sie für Shell-Befehle `sh -c`.                                                                                                    |
| `rate limit exceeded; retry in ... s`                                              | Es gab zu viele fehlgeschlagene Versuche mit einem API-Schlüssel. Prüfen Sie den Schlüssel, warten Sie und versuchen Sie es dann erneut.                                                                              |

## Synchronisierung und Download

| Meldung                                                                  | Ursache und Lösung                                                                                                                          |
| ------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `the local directory is not in a Git working tree`                       | `sync` funktioniert nur in einem Git-Repository. Führen Sie bei einem neuen Verzeichnis `git init` aus. Sie müssen keine Dateien committen. |
| `sandrun: sync needs git on the local machine`                           | Installieren Sie Git und stellen Sie sicher, dass es im `PATH` zu finden ist.                                                               |
| `another sync runs in this dev session (the sync lock exists); ...`      | Warten Sie, bis der andere `sync`-Vorgang abgeschlossen ist. Wenn keiner läuft, fügen Sie `--force` hinzu.                                  |
| `sync limit exceeded (at most 100 MiB per file and 2 GiB in total): ...` | Fügen Sie die Datei zu `.gitignore` hinzu oder laden Sie sie mit einem Befehl in der Sitzung herunter.                                      |
| `paths differ only in case, and the guest file system ignores case: ...` | Benennen Sie eine der Dateien um. macOS kann nicht beide speichern.                                                                         |
| Eine Datei fehlt im Arbeitsbereich                                       | Git ignoriert die Datei oder sie befindet sich in einem Submodul. `git status --ignored` zeigt ignorierte Dateien an.                       |
| `the guest path ... does not exist`                                      | Relative Pfade beginnen am Arbeitsbereichspfad. Prüfen Sie die Datei mit `sandrun session exec <session-id> -- ls`.                         |

## MCP-Server

| Problem                                                | Ursache und Lösung                                                                                                                                                                                                            |
| ------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Der Agent findet `sandrun` nicht                       | Geben Sie in `command` den vollständigen Pfad zum Programm an.                                                                                                                                                                |
| Tools geben `unauthenticated: not signed in` zurück    | Der Agent hat `SANDRUN_API_KEY` nicht an den Server übergeben. Prüfen Sie `env` oder `env_vars` in der [Konfiguration](/de/guide/sandrun/mcp) und starten Sie den Agenten in einem Terminal, in dem die Variable gesetzt ist. |
| `exec` gibt den Variablennamen in `missing_env` zurück | Die mit `--pass-env` angegebene Variable ist in der Umgebung des Servers nicht gesetzt.                                                                                                                                       |
| `transfer_status` gibt `not_found` zurück              | Der Server wurde neu gestartet oder die Übertragung liegt zu lange zurück. Starten Sie `sync` oder `download` erneut.                                                                                                         |

## Hilfe erhalten

Wenn das Problem weiterhin besteht, erstellen Sie ein Issue im [Delino-Repository auf GitHub](https://github.com/delinoio/mono/issues). Geben Sie die CLI-Version, die ID der Anfrage oder des Runners und den Zeitpunkt an. Die IDs finden Sie auf der Seite **Runner** und in der Ausgabe von `sandrun session get`. Geben Sie keine Schlüssel oder vertraulichen Ausgaben an.
