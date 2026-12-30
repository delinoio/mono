# GitHub Actions

SandRun führt GitHub Actions-Jobs auf Ihren Geräten aus. Wenn GitHub einen Job mit einem SandRun-Label in die Warteschlange stellt, startet SandRun eine neue Sandbox, registriert sie als selbst gehosteten Runner für einen einzigen Job und löscht sie nach dem Job.

## Bevor Sie beginnen

Sie benötigen:

- Eine GitHub-Organisation auf github.com und ein GitHub-Konto mit Administratorzugriff auf diese Organisation, zum Beispiel das eines Organisationsinhabers. SandRun verbindet die Organisation nur für ein solches Konto. Persönliche Konten und GitHub Enterprise Server werden nicht unterstützt.
- Administratorzugriff auf SandRun in Ihrer Delino-Organisation und OwnSand-Geräte in dieser Organisation. Siehe [OwnSand-Geräte verwenden](/de/guide/sandrun/ownsand-link).
- Ein Image, das die [Anforderungen für GitHub Actions-Jobs](/de/guide/sandrun/images) erfüllt. Das BusyBox-Basis-Image erfüllt diese Anforderungen nicht.
- Ein Abrechnungskonto mit aktivem Abonnement und Guthaben, mit dem Ihre Delino-Organisation verknüpft ist. Jeder Job, der auf einem SandRun-Runner startet, kostet 5 Credits. Siehe [Abrechnung einrichten](/de/guide/accounts-billing#set-up-billing).

## Eine GitHub-Organisation verbinden

1. Öffnen Sie in der [SandRun-Konsole](https://console.delino.io/products/sandrun) den Bereich **Integrationen** und wählen Sie **GitHub verbinden**.
2. Wählen Sie in GitHub die Organisation aus. Wählen Sie alle Repositorys aus oder nur die Repositorys, deren Jobs SandRun ausführen soll. Installieren Sie die App und genehmigen Sie die Anfrage.
3. GitHub leitet Sie zurück zur SandRun-Konsole, und die Konsole verknüpft die Installation. Wenn die Konsole Sie zur Auswahl einer Organisation auffordert, wählen Sie die SandRun-Organisation aus, in der Sie den Vorgang gestartet haben, und wählen Sie **Installation verknüpfen**.

Im Abschnitt **GitHub** unter **Integrationen** wird die Organisation mit dem Status **Aktiv** und ihrer Runner-Gruppe angezeigt.

Der Link, der sich über **GitHub verbinden** öffnet, funktioniert nur einmal und läuft nach 10 Minuten ab. Wenn er abgelaufen ist, beginnen Sie erneut unter **Integrationen**. Eine GitHub-Organisation kann nur mit einer einzigen SandRun-Organisation verknüpft sein. Eine SandRun-Organisation kann mit mehreren GitHub-Organisationen verbunden sein.

Die App hat folgende Berechtigungen:

| Berechtigung                                     | Verwendung                                                                                                    |
| ------------------------------------------------ | ------------------------------------------------------------------------------------------------------------- |
| Organisation, selbst gehostete Runner: Schreiben | Runner erstellen und entfernen, Runner-Gruppen auflisten und beim Verbinden Ihren Administratorzugriff prüfen |
| Repository, Actions: Lesen                       | Ein Ereignis empfangen, wenn ein Job in die Warteschlange gestellt wird, startet oder endet                   |
| Repository, Metadaten: Lesen                     | GitHub verlangt diese Berechtigung für jede App                                                               |

Die App kann Ihren Code nicht lesen. Ein Job erhält wie auf jedem anderen Runner über sein eigenes `GITHUB_TOKEN` Zugriff auf das Repository.

## Repositorys auswählen

Ein Job wird nur dann in SandRun ausgeführt, wenn beide folgenden Bedingungen erfüllt sind:

- Die GitHub App ist für das Repository installiert. Andernfalls sieht SandRun den Job nicht. Sie können die Auswahl der Repositorys in den Einstellungen der App in GitHub ändern.
- Die Runner-Gruppe lässt das Repository zu. SandRun registriert seine Runner in der Gruppe **Default**, sofern Sie keine andere auswählen.

Um eine andere Runner-Gruppe zu verwenden, erstellen Sie diese zuerst in GitHub. GitHub erlaubt zusätzliche Gruppen nur in den Tarifen Team und Enterprise. Öffnen Sie anschließend **Integrationen**, wählen Sie **Runner-Gruppe ändern** und wählen Sie die Gruppe aus. Runner, die nach der Änderung starten, verwenden die neue Gruppe.

## Ein Runner-Profil erstellen

1. Öffnen Sie **Runner-Profile** und wählen Sie **Runner-Profil erstellen**.
2. Setzen Sie **Workload-Typ** auf **GitHub-Job** und füllen Sie die übrigen Felder aus. Unter [Runner-Profile](/de/guide/sandrun/profiles) finden Sie Erläuterungen zu diesen Feldern.
3. Speichern Sie das Profil. In der Liste wird das Label für `runs-on` mit einer Schaltfläche zum Kopieren angezeigt.

Das Label setzt sich aus `sandrun-` und dem Namen des Profils zusammen. Wählen Sie für **Maximale TTL** einen Wert, der länger ist als Ihr längster Job, denn eine Sandbox, die dieses Limit erreicht, wird mitten im Job gestoppt.

## Das Label in einem Workflow verwenden

Für ein Profil mit dem Namen `linux-build`:

```yaml
name: CI
on:
  pull_request:
  push:
    branches: [main]

jobs:
  test:
    runs-on: sandrun-linux-build
    timeout-minutes: 60
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

Regeln für `runs-on`:

- Verwenden Sie genau ein SandRun-Label. Sie können `self-hosted` hinzufügen, zum Beispiel `runs-on: [self-hosted, sandrun-linux-build]`.
- Fügen Sie keine weiteren Labels wie `linux` oder `x64` hinzu. SandRun ignoriert Jobs mit solchen Labels, und die Jobs bleiben in GitHub in der Warteschlange.
- Das Label muss dem Namen eines vorhandenen Profils entsprechen. SandRun ignoriert alle anderen Namen.

Um einen Job auf zwei Systemen auszuführen, geben Sie beide Labels in einer Matrix an:

```yaml
jobs:
  build:
    strategy:
      matrix:
        runner: [sandrun-linux-build, sandrun-macos-build]
    runs-on: ${{ matrix.runner }}
    steps:
      - uses: actions/checkout@v6
      - run: ./build.sh
```

## Was Sie bei der Ausführung eines Jobs sehen

1. GitHub zeigt den Job als in der Warteschlange an. Auf den Seiten **Übersicht** und **Anfragen** in SandRun sehen Sie eine Anfrage mit dem Status **In der Warteschlange**, dem Repository und dem Namen des Jobs.
2. SandRun erstellt eine Sandbox und startet das Runner-Programm. Auf der Seite **Runner** werden die Status **Wird erstellt**, **Wird vorbereitet** und **Wartet auf Aufträge** angezeigt. Der erste Start eines Images ohne Runner-Programm dauert länger, weil SandRun das Programm installiert.
3. GitHub weist den Job einem Runner zu. Der Status der Anfrage wechselt zu **Läuft**, der des Runners zu **Beschäftigt**. Der Name des Runners setzt sich aus `sandrun-` und seiner Runner-ID in GitHub zusammen.
4. Der Job endet. Der Status der Anfrage wechselt sowohl bei erfolgreichen als auch bei fehlgeschlagenen Jobs zu **Beendet** mit dem Ergebnis **Abgeschlossen**. Die Protokolle und das Ergebnis des Jobs finden Sie in GitHub.

GitHub wählt den Runner für einen Job aus, nicht SandRun. Wenn zwei Jobs mit demselben Label warten, kann der Runner, den SandRun für einen der Jobs gestartet hat, den anderen übernehmen. SandRun startet für jeden wartenden Job einen Runner, sodass jeder Job einen Runner erhält.

## Abbruch, Zeitlimits und erneute Ausführungen

| Ereignis                                                                                   | Ergebnis                                                                                                                                                                                               |
| ------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Sie brechen den Workflow ab, während der Job wartet                                        | Die Anfrage endet mit **Abgebrochen**. SandRun entfernt den nicht mehr benötigten Runner.                                                                                                              |
| Sie brechen den Workflow ab, während der Job läuft                                         | GitHub stoppt den Job auf dem Runner. SandRun löscht die Sandbox.                                                                                                                                      |
| Der Job erreicht das Zeitlimit `timeout-minutes`                                           | GitHub bricht den Job ab. Der Standardwert in GitHub beträgt 360 Minuten.                                                                                                                              |
| Die Wartezeit der Anfrage überschreitet die **Maximale Wartezeit in der Warteschlange**    | Die Anfrage endet mit **Abgelaufen**. SandRun startet keinen Runner dafür. Der Job bleibt jedoch in GitHub in der Warteschlange, bis ein Runner ihn übernimmt oder GitHub ihn nach 24 Stunden beendet. |
| Ein Administrator wählt für eine wartende Anfrage **Abbrechen**                            | Wie oben: Der Job bleibt in GitHub in der Warteschlange. Brechen Sie den Workflow auch in GitHub ab.                                                                                                   |
| Die Sandbox erreicht die **Maximale TTL** oder die Verbindung zu einem Gerät geht verloren | Der Runner verschwindet. GitHub markiert den Job nach dem Verbindungsverlust als fehlgeschlagen.                                                                                                       |
| Sie führen den Job erneut aus                                                              | GitHub erstellt einen neuen Job, sodass SandRun eine neue Anfrage und eine neue Sandbox erstellt.                                                                                                      |

## Daten zwischen Jobs

Jeder Job startet mit einer neuen Sandbox. Dateien, Container und Tool-Caches des vorherigen Jobs sind nicht verfügbar. Um Daten zwischen Jobs zu erhalten, nutzen Sie folgende Möglichkeiten:

- `actions/cache` und `actions/upload-artifact` speichern die Daten in GitHub.
- Eine [Vorlage](/de/guide/sandrun/images) enthält die Tools und Abhängigkeiten, die alle Jobs benötigen.

## Funktionen, die zusätzliche Einrichtung erfordern

- **Container-Jobs, Dienstcontainer und Docker-Aktionen:** GitHub unterstützt sie nur unter Linux mit Docker. SandRun installiert und startet Docker nicht. Verwenden Sie diese Funktionen nur, wenn Sie sie mit Ihrem Image getestet haben.
- **Setup-Aktionen** wie `actions/setup-node` laden das Tool bei jedem Job herunter. Um diese Zeit zu sparen, installieren Sie das Tool im Image.
- **Homebrew unter macOS:** Jobs werden als `root` ausgeführt, und Homebrew verweigert die Ausführung als `root`. Installieren Sie die Pakete im Image.
- **Windows-Jobs:** Nicht verfügbar.

## Öffentliche Repositorys und Forks

**Warnung:** Ein Pull Request aus einem Fork kann eigenen Code auf einem selbst gehosteten Runner ausführen. Jeder Job erhält eine neue virtuelle Maschine und kann keine Verbindung zu Ihrem lokalen Netzwerk herstellen. Er kann jedoch die Ressourcen Ihres Geräts und das Internet nutzen. GitHub empfiehlt selbst gehostete Runner nur für private Repositorys.

- Jede Runner-Gruppe in GitHub hat eine Einstellung, die öffentliche Repositorys zulässt. Lassen Sie diese Einstellung deaktiviert, sofern Sie das Risiko nicht akzeptieren.
- Verlangen Sie in den Actions-Einstellungen der GitHub-Organisation eine Genehmigung für Workflows von externen Mitwirkenden.
- Speichern Sie keine Secrets im Image. Der gesamte Code des Jobs kann sie lesen.

## App aussetzen, deinstallieren oder Verbindung trennen

- Wenn Sie die App in GitHub aussetzen, wechselt der Status der Installation zu **Ausgesetzt**. SandRun bricht die zugehörigen wartenden Anfragen ab und ignoriert neue Jobs, bis Sie die App wieder aktivieren.
- Wenn Sie die App in GitHub deinstallieren, wechselt der Status der Installation zu **Gelöscht**. Wählen Sie **Verknüpfung aufheben**, um sie aus der Liste zu entfernen.
- Wenn Sie unter **Integrationen** die Option **Verknüpfung aufheben** wählen, bricht SandRun die wartenden Anfragen ab und löscht die wartenden Runner. Jobs auf beschäftigten Runnern können in GitHub noch abgeschlossen werden, aber SandRun zeigt sie nicht mehr an. Die App bleibt in GitHub installiert.

Um dieselbe GitHub-Organisation erneut zu verbinden, deinstallieren Sie die App in GitHub und wählen Sie dann **GitHub verbinden**.

Wenn Sie die GitHub-Organisation umbenennen und keine neuen Runner mehr starten, heben Sie die Verknüpfung der Installation auf und stellen Sie die Verbindung erneut her.

## Nächste Schritte

- [Runner-Images](/de/guide/sandrun/images)
- [Warteschlange und Runner](/de/guide/sandrun/queue)
- [Fehlerbehebung](/de/guide/sandrun/troubleshooting)
