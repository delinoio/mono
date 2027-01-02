# Preise und Nutzung

OwnSand berechnet Gebühren für vier Nutzungsarten. Auf dieser Seite finden Sie die Preise, die Zählregeln und Beispiele und erfahren, wo Sie Ihre monatliche Nutzung einsehen. 1 USD vor Steuern entspricht 1.000 Credits.

## Preise {#prices}

| Nutzungsart                    | Preis                             | Was zählt                                                                                                    |
| ------------------------------ | --------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| Ausgehender Relay-Datenverkehr | 90 Credits pro GiB                | Daten, die das Delino-Relay an Ihren Computer oder ein Gerät sendet                                          |
| Snapshot-Speicher              | 30 Credits pro GiB und Monat      | Exportierte Snapshots mit einer Mindestabrechnungsdauer von 24 Stunden pro Export                            |
| API-Aufrufe der Klasse A       | 4.500 Credits pro Million Aufrufe | Aufrufe, die einen Befehl starten, eine Datei lesen oder schreiben oder eine Ressource erstellen oder ändern |
| API-Aufrufe der Klasse B       | 360 Credits pro Million Aufrufe   | Aufrufe, die Ressourcen wie Geräte und Sandboxes nur abrufen oder auflisten                                  |

Ein GiB entspricht 1.073.741.824 Byte. Ein Speichermonat entspricht 730 Stunden. Die Preise verstehen sich zuzüglich Steuern.

Für Folgendes fallen keine Gebühren an:

- Geräte, Mitglieder und die Laufzeit von Sandboxes
- Daten, die direkt zwischen Ihrem Computer und einem Gerät übertragen werden
- Sandbox-Festplatten und Snapshots, die auf einem Gerät verbleiben
- Die Verbindung zwischen einem Geräteagenten und OwnSand

### Gemeinsam genutzte Dienste der Organisation

- SandRun berechnet 5 Credits, sobald ein CI-Job auf einem SandRun-Runner startet, auch wenn der Job fehlschlägt. Für Jobs in der Warteschlange und inaktive Runner fallen keine Jobgebühren an. Die OwnSand-Nutzung wird weiterhin separat berechnet.
- SandFlow berechnet 1 Credit für jeden erfolgreich ausgeführten Schritt für Befehl, Agent, Folgenachricht, Sandbox-Bereitstellung, Sandbox-Ausführung (einschließlich Exitcodes ungleich null) oder Snapshot. Wartezeiten, Genehmigungen, Lese- und Schreibvorgänge für Dateien, Pausieren, Fortsetzen und Freigeben, fehlgeschlagene Versuche sowie die erneute Wiedergabe sind kostenlos.
- Gateway Cloud berechnet 0,1 Credit pro erfolgreicher Modellanfrage bzw. 1.000 Credits für 10.000 Anfragen. Bei einem Fallback zählt die Anfrage nur einmal. Simulierte Anfragen und Statusabfragen für Batches sind kostenlos. Die Modellanbieter bezahlen Sie separat. Für ein Gateway, das Sie selbst hosten, erhebt Delino keine Gebühren.
- SandFlow berechnet für in R2 gespeicherte Ausführungsverläufe 30 Credits pro GiB und 730 Stunden. Der Speicherverbrauch wird alle 5 Minuten erfasst, nachdem SandFlow das Archiv einer erfolgreichen oder abgebrochenen Ausführung überprüft hat. Für Verläufe, die sich noch in der Datenbank befinden, und für SandCrew-Chatprotokolle fallen keine Speichergebühren an.

Es gibt weder einen kostenlosen Tarif noch eine kostenlose Testphase.

Für das Abrechnungskonto ist außerdem das [Abonnement für 10 $ pro Monat](/de/guide/accounts-billing/credit) erforderlich, mit dem Sie bei jeder Zahlung bis zu 10.000 Credits erhalten.

## So wird die Nutzung erfasst

### Ausgehender Relay-Datenverkehr

OwnSand verbindet Ihren Computer direkt mit dem Gerät, wenn das Netzwerk dies zulässt. Andernfalls laufen die Daten über das Relay, das die Daten zählt, die es sendet:

- An Ihren Computer: Befehlsausgaben und Dateien, die Sie lesen.
- An das Gerät: Dateien, die Sie schreiben.

Befehlseingaben werden nicht gezählt. Ein kleiner Teil der gezählten Daten sind Protokolldaten. Wenn Sie das Relay mit `--transport relay` oder `OWNSAND_TRANSPORT=relay` selbst auswählen, werden alle diese Daten gezählt.

### Snapshot-Speicher

Sobald ein Export abgeschlossen ist, berechnet OwnSand die ersten 24 Stunden der Speicherung. Dieser Zeitraum beginnt mit dem 5-Minuten-Intervall, in dem der Export erfolgt. Wenn Sie den Snapshot früher löschen, verringert sich diese Gebühr nicht. Ein Export von 100 GiB kostet beispielsweise etwa 99 Credits, selbst wenn Sie ihn nach einer Stunde löschen. Nach den ersten 24 Stunden misst OwnSand bis zur Löschung alle 5 Minuten die gespeicherte Datenmenge. Die Speicherung wird auch dann weiter abgerechnet, wenn eine Organisation gesperrt oder suspendiert ist.

### API-Aufrufe

Die OwnSand-Konsole, das Befehlszeilentool, die SDKs und SandRun führen alle OwnSand-API-Aufrufe aus. Nur erfolgreiche Aufrufe zählen. Für Aufrufe, die OwnSand ablehnt, fallen keine Gebühren an.

| Aktion                                                                                                                                                                                                              | Aufrufe                                                                       |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| Eine Sandbox erstellen, löschen, pausieren oder fortsetzen                                                                                                                                                          | Jeweils 1 Aufruf der Klasse A                                                 |
| Einen Warm Pool erstellen, aktualisieren oder löschen                                                                                                                                                               | Jeweils 1 Aufruf der Klasse A                                                 |
| Einen Snapshot erstellen, löschen oder exportieren, eine Vorlage erstellen oder löschen                                                                                                                             | Jeweils 1 Aufruf der Klasse A                                                 |
| Ein Gerät registrieren oder entfernen, eine Browser-Geräteregistrierung genehmigen, Gerätelimits ändern, ein Token oder einen API-Schlüssel erstellen oder widerrufen, ein Mitglied einladen oder eine Rolle ändern | Jeweils 1 Aufruf der Klasse A                                                 |
| Sandboxes, Warm Pools, Snapshots, Geräte, Browser-Registrierungssitzungen, Mitglieder oder Schlüssel abrufen oder auflisten                                                                                         | 1 Aufruf der Klasse B pro Aufruf oder Ergebnisseite                           |
| Eine direkte Verbindung zu einer Sandbox öffnen                                                                                                                                                                     | 1 Aufruf der Klasse A und 1 Aufruf der Klasse B                               |
| Befehle über eine offene Direktverbindung ausführen oder Dateien darüber übertragen                                                                                                                                 | Keine                                                                         |
| Einen Befehl über das Relay ausführen oder eine Datei darüber lesen                                                                                                                                                 | 1 Aufruf der Klasse A zur Autorisierung und 1 Aufruf der Klasse A zum Starten |
| Eine Datei über das Relay schreiben                                                                                                                                                                                 | 1 Aufruf der Klasse A zur Autorisierung und 1 Aufruf der Klasse A pro MiB     |

- Jede Ausführung von `delino ownsand sandbox exec`, `delino ownsand file read` oder `delino ownsand file write` öffnet eine neue Verbindung. Ein Programm, das ein SDK verwendet, kann eine Verbindung für viele Befehle nutzen.
- Wenn eine Direktverbindung fehlschlägt und das Relay verwendet wird, zählen auch die Aufrufe des fehlgeschlagenen Versuchs.
- Bei langen Vorgängen über das Relay fallen zusätzliche Aufrufe der Klasse A an, da OwnSand etwa alle 14 Minuten einen neuen Stream öffnet.
- Für folgende Aufrufe fallen keine Gebühren an: eine Organisation erstellen, Ihre Organisationen auflisten, eine Einladung annehmen und die Verknüpfung mit dem Abrechnungskonto abrufen oder ändern.

### Rundung

OwnSand zählt Byte und Aufrufe in 5-Minuten-Intervallen exakt. Für jedes Intervall berechnet OwnSand die Kosten jeder Nutzungsart und rundet sie einmal auf das nächste Vielfache von 0,001 Credits auf. Durch diese Rundung kommen pro Monat und Nutzungsart einer Organisation weniger als 10 Credits hinzu.

## Beispiele

### Ein kleines Team mit einem exportierten Snapshot

Die Beispielkosten sind auf ganze Credits gerundet. In einem Monat mit 30 Tagen überträgt eine Organisation 25 GiB über das Relay, speichert einen Snapshot von 100 GiB für den gesamten Monat und führt 200.000 Aufrufe der Klasse A und 1.000.000 Aufrufe der Klasse B aus.

| Nutzungsart                    | Berechnung                     | Kosten            |
| ------------------------------ | ------------------------------ | ----------------- |
| Ausgehender Relay-Datenverkehr | 25 × 90 Credits                | 2.250 Credits     |
| Snapshot-Speicher              | 100 × (720 ÷ 730) × 30 Credits | 2.959 Credits     |
| API-Aufrufe der Klasse A       | 0,2 × 4.500 Credits            | 900 Credits       |
| API-Aufrufe der Klasse B       | 1 × 360 Credits                | 360 Credits       |
| **Gesamt**                     |                                | **6.469 Credits** |

Das Guthaben von 10.000 Credits aus der Abonnementzahlung deckt diese Nutzung ab.

### Eine große Datei über das Relay

Sie schreiben eine Datei von 10 GiB in eine Sandbox. Eine Direktverbindung ist nicht möglich.

- Ausgehender Relay-Datenverkehr: 10 × 90 Credits = 900 Credits
- Aufrufe der Klasse A: etwa 10.241 Aufrufe, die rund 46 Credits kosten

Ist eine Direktverbindung möglich, liegen die Kosten unter 0,01 Credits, da nur die Aufrufe zum Öffnen der Verbindung zählen.

### Ein Snapshot, den Sie 10 Tage lang aufbewahren

Sie exportieren einen Snapshot von 100 GiB und löschen ihn nach 10 Tagen: 100 × (240 ÷ 730) × 30 Credits ≈ 986 Credits.

## Monatliche Nutzung einsehen {#monthly-usage}

Alle Mitglieder des Abrechnungskontos können die Nutzung aller verknüpften Organisationen einsehen:

1. Öffnen Sie in [Delino Accounts](https://accounts.delino.io) das Abrechnungskonto und dann **Nutzung**.
2. Wählen Sie den Monat mit den Pfeilen aus. Mit **Aktueller Monat** kehren Sie zum laufenden Monat zurück. Ein Monat beginnt und endet um Mitternacht UTC.

Die Tabelle zeigt den Dienst, die Organisation, die Nutzungsart, die Menge und die Kosten an. Auf der Seite sehen Sie außerdem die Gesamtkosten des Monats. Der ausgehende Relay-Datenverkehr wird in Byte und der Snapshot-Speicher in Byte-Sekunden angegeben. Um Byte-Sekunden in GiB-Monate umzurechnen, teilen Sie den Wert durch 2.821.793.513.472.000.

Unter **Kontoverlauf** auf derselben Seite sehen Sie alle Änderungen des Kontostands, beginnend mit der neuesten: Nutzungsgebühren, Zahlungen, verfallenes Guthaben und Rückerstattungen.

Inhaber und Administratoren einer OwnSand-Organisation können auch die Nutzung ihrer Organisation im laufenden Monat einsehen:

- Öffnen Sie in der [OwnSand-Konsole](https://console.delino.io/products/ownsand) **Einstellungen** und dann **Abrechnung & Nutzung**. Auf dieser Seite werden GiB und GiB-Monate angezeigt.
- Der Befehl `delino ownsand billing status` zeigt an, ob die Organisation zugelassen, gesperrt oder ausgesetzt ist. Bei Verwendung eines API-Schlüssels zeigt er weder den Kontostand noch die Nutzung an.

Die Nutzung der letzten etwa 10 Minuten ist noch nicht enthalten. Kontostand und Kosten erscheinen exakt in Credits mit bis zu drei Nachkommastellen.

Die gleichen Nutzungsarten haben in den einzelnen Tools unterschiedliche Bezeichnungen:

| Delino Accounts                    | OwnSand-Konsole                    | `delino ownsand billing status` |
| ---------------------------------- | ---------------------------------- | ------------------------------- |
| **Ausgehender Relay-Datenverkehr** | **Ausgehender Relay-Datenverkehr** | `relay egress`                  |
| **Snapshot-Speicher**              | **R2-Snapshot-Speicher**           | `R2 storage`                    |
| **API-Aufrufe der Klasse A**       | **RPCs der Klasse A**              | `Class A RPCs`                  |
| **API-Aufrufe der Klasse B**       | **RPCs der Klasse B**              | `Class B RPCs`                  |

## Kosten senken

- Lassen Sie Direktverbindungen zwischen Ihren Computern und den Geräten zu. Der [OwnSand-Leitfaden](/de/guide/ownsand) beschreibt das Netzwerk.
- Löschen Sie exportierte Snapshots, die Sie nicht benötigen. Für Snapshots, die auf einem Gerät verbleiben, fallen keine Gebühren an.
- Verwenden Sie in einem Programm eine Verbindung für viele Befehle und vermeiden Sie es, Ressourcen in einer schnellen Schleife aufzulisten.

## Nächste Schritte

- [Automatische Aufladung einrichten](/de/guide/accounts-billing/credit#automatic-top-up).
- [Wenn das Guthaben aufgebraucht ist](/de/guide/accounts-billing/non-payment).
