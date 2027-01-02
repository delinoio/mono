# Sicherheit und Daten

Auf dieser Seite erfahren Sie, wie OwnSand Sandboxes isoliert, wo Daten gespeichert werden und wie Sie Zugangsdaten ersetzen.

## Isolation {#isolation}

- Jede Sandbox ist eine separate virtuelle Maschine mit eigenem Kernel, eigener Festplatte und eigenem Arbeitsspeicher. Der Agent führt Befehle einer Sandbox niemals direkt auf dem Gerät aus.
- Befehle haben in der Sandbox volle Rechte, auf dem Gerät jedoch keine.
- Eine Sandbox kann weder das Gerät noch andere Sandboxes oder Ihre privaten Netzwerke erreichen. Siehe [Netzwerk](/de/guide/ownsand/networking#blocked).
- Eine Sandbox erhält keine Zugangsdaten des Geräts oder von OwnSand.
- Unter Linux läuft der Firecracker-Prozess jeder Sandbox als eigener Benutzer ohne Root-Rechte in einem [Jail](/de/guide/ownsand/linux-devices#jail). Dafür ist die Agentenversion 0.4.0 oder höher erforderlich. Ältere Versionen führen Firecracker als root aus.

Es gelten folgende Einschränkungen:

- Der Agent läuft mit Administratorrechten, da er virtuelle Maschinen startet und Netzwerkregeln festlegt. Wenn Sie nicht vertrauenswürdigen Code ausführen, verwenden Sie Geräte, die keine andere Aufgabe haben und keine wichtigen Daten enthalten.
- Eine Sandbox mit ausgehendem Netzwerkzugriff kann alle ihre Daten ins Internet senden. Stellen Sie ihr nur die Daten bereit, die sie benötigt, oder verwenden Sie den Netzwerkmodus `none`.
- Alle mit Zugriff auf OwnSand und alle API-Schlüssel können Befehle in jeder Sandbox der Organisation ausführen, außer in den Sandboxes, die SandRun erstellt. Verwenden Sie separate Organisationen für Teams, die die Arbeit der anderen nicht sehen dürfen.

## Speicherorte der Daten {#data}

| Daten                                                                  | Speicherort                                                                  |
| ---------------------------------------------------------------------- | ---------------------------------------------------------------------------- |
| Festplatten und Arbeitsspeicher der Sandboxes                          | Auf dem Gerät, bis die Sandbox beendet wird                                  |
| Lokale Snapshots und Basis-Images                                      | Auf dem Gerät, bis Sie sie löschen oder das Gerät entfernen                  |
| Exportierte Snapshots                                                  | Im Cloud-Speicher von Delino (Cloudflare R2), bis Sie sie löschen            |
| Befehlsausgabe                                                         | Im Arbeitsspeicher des Geräts, bis 10 Minuten nach Befehlsende               |
| Privater Schlüssel des Geräts                                          | Nur auf dem Gerät                                                            |
| Organisation, Mitglieder, Rollen sowie Geräte- und Schlüsselnamen      | Delino Accounts, OwnSand                                                     |
| Status, Ressourcen, Labels und Zeitangaben von Sandboxes und Snapshots | OwnSand-Steuerungsebene. Beendete Sandboxes bleiben 30 Tage lang gespeichert |
| Audit-Ereignisse                                                       | OwnSand-Steuerungsebene, 90 Tage lang                                        |
| API-Schlüssel und Registrierungstoken                                  | OwnSand-Steuerungsebene, nur als Hashwerte und kurze Präfixe                 |

OwnSand verschlüsselt die Festplatten, Snapshots und Images auf dem Gerät nicht. Aktivieren Sie die Festplattenverschlüsselung des Betriebssystems, etwa LUKS, FileVault oder BitLocker.

## Welche Daten Ihre Geräte verlassen {#transfer}

- **Steuerungsdaten:** Der Agent sendet Informationen zum Zustand des Geräts und seiner Sandboxes an die Steuerungsebene: den Hostnamen, das Betriebssystem, die Kapazität, die aktuelle CPU-Auslastung und den verfügbaren Arbeitsspeicher, die Ergebnisse der Prüfungen und den Status der Sandboxes. Er sendet keine Befehle, Ausgaben oder Dateien.
- **Befehle, Ausgaben und Dateien:** Sie werden an den Computer übertragen, der die Sandbox verwendet. Bei einer Direktverbindung werden sie zwischen diesem Computer und dem Gerät verschlüsselt. Delino erhält diese Daten nicht.
- **Relay:** Wenn keine Direktverbindung möglich ist, leitet das Relay die Daten weiter. Die Verbindungen zum Relay verwenden TLS, aber das Relay kann die weitergeleiteten Daten lesen. Es speichert die Daten nicht und schreibt sie nicht in Protokolle. Um das Relay nie zu verwenden, setzen Sie für die CLI `OWNSAND_TRANSPORT=peer-to-peer` oder im Go SDK `ownsand.TransportPeerToPeer`.
- **Exportierte Snapshots:** Das Gerät lädt den vollständigen Snapshot hoch. OwnSand exportiert einen Snapshot nie, ohne dass jemand es anfordert.
- **Netzwerkadressen:** Für eine Direktverbindung tauschen Ihr Computer und das Gerät ihre IP-Adressen über die Steuerungsebene aus.

Die Protokolle des Agenten und der CLI enthalten keine Befehle, Ausgaben, Dateiinhalte oder Zugangsdaten.

## Zugangsdaten {#credentials}

| Zugangsdaten        | Form                | Gültigkeitsdauer                                                                                            | Berechtigung                                                           |
| ------------------- | ------------------- | ----------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------- |
| API-Schlüssel       | Beginnt mit `osk_`  | Bis zum Widerruf. Ein persönlicher Schlüssel setzt außerdem den Zugriff seines Besitzers auf OwnSand voraus | Sandboxes, Snapshots und Vorlagen verwenden; Geräteinformationen lesen |
| Registrierungstoken | Beginnt mit `ose_`  | Einmal verwendbar, höchstens 24 Stunden                                                                     | Ein Gerät hinzufügen                                                   |
| Geräteschlüssel     | Datei auf dem Gerät | Bis das Gerät entfernt oder zurückgesetzt wird                                                              | Eine Verbindung als dieses Gerät herstellen                            |

Um eine Person in ein Team einzuladen, gibt der Inhaber oder ein Administrator des Teams unter **Einstellungen** → **Mitglieder** ihre E-Mail-Adresse ein und teilt den Einladungslink. Der Empfänger muss sich mit dieser bestätigten primären E-Mail-Adresse anmelden und die Einladung innerhalb von 7 Tagen annehmen.

Kopieren Sie neue API-Schlüssel oder Registrierungstoken sofort. Sie werden nur einmal angezeigt.

### Zugangsdaten ersetzen {#rotate}

- **API-Schlüssel:** Erstellen Sie einen neuen Schlüssel, passen Sie die Programme an und widerrufen Sie den alten Schlüssel. Die [Anleitung](/de/guide/ownsand/organizations#api-keys) finden Sie unter „Organisationen und Zugriff“.
- **Registrierungstoken oder Einladung:** Wählen Sie in der Konsole **Widerrufen** aus. Sie können ein Token, das bereits von einem Gerät verwendet wurde, nicht widerrufen. Entfernen Sie stattdessen das Gerät.
- **Geräteschlüssel:** Der Schlüssel allein lässt sich nicht ersetzen. [Entfernen Sie das Gerät](/de/guide/ownsand/manage-devices#remove), setzen Sie es bei Bedarf zurück und registrieren Sie es erneut. Dabei verliert es seine Sandboxes, lokalen Snapshots und Basis-Images.

### Bei Diebstahl von Zugangsdaten

1. Widerrufen Sie in der Konsole den API-Schlüssel oder entfernen Sie das Gerät. OwnSand beendet die zugehörigen offenen Verbindungen. Einen persönlichen Schlüssel kann nur sein Besitzer widerrufen. Um den persönlichen Schlüssel einer anderen Person zu sperren, entziehen Sie ihr den Zugriff auf OwnSand oder entfernen Sie sie aus der Organisation.
2. Aktivieren Sie in der Liste der Sandboxes **Beendete Sandboxes anzeigen**, suchen Sie nach unbekannten Sandboxes und löschen Sie diese.
3. Ersetzen Sie alle Secrets, die in den Sandboxes und Snapshots enthalten waren. Jede Person mit dem Schlüssel konnte sie lesen.
4. Wenn ein Mitglied die Organisation verlassen hat, widerrufen Sie die API-Schlüssel der Organisation, die dieser Person bekannt waren.

## Secrets in Sandboxes {#secrets}

- Speichern Sie keine Secrets in Labels oder in den Namen von Vorlagen und API-Schlüsseln.
- Geben Sie Secrets weder als Befehlsargumente noch über `--env` an. Andere Benutzer desselben Computers können die Argumente Ihrer Prozesse sehen.
- Übertragen Sie Secrets als Datei: `delino ownsand file write <sandbox-id> /root/token --mode 0600 < token.txt`.
- Löschen Sie Secrets von der Festplatte, bevor Sie einen Snapshot erstellen. Ein Snapshot enthält auch Dateien, die vor seiner Erstellung geschrieben wurden.

## Agent-Updates und Lizenzen {#updates}

Der Agent installiert nur Versionen mit einer gültigen Signatur und einem korrekten Hashwert. Der öffentliche Schlüssel ist fest in den Agenten eingebaut. Die ausführbaren Dateien für macOS sind von Apple signiert und notarisiert. Jede Version enthält eine Datei namens `SHA256SUMS`.

Die CLI und das SDK unterliegen der Apache License 2.0. Der Geräteagent und das Hilfsprogramm für das Gastsystem in den Images unterliegen der Functional Source License (`FSL-1.1-ALv2`). Ihre Organisation ist für die Lizenzen der Betriebssysteme und Programme in ihren Images verantwortlich.

## Ein Sicherheitsproblem melden

Melden Sie ein Sicherheitsproblem nicht öffentlich. [Senden Sie einen vertraulichen Bericht über GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Nächste Schritte

- [Organisationen und Zugriff](/de/guide/ownsand/organizations): Rollen und API-Schlüssel.
- [Netzwerk](/de/guide/ownsand/networking): blockierte Ziele und Firewall-Regeln.
