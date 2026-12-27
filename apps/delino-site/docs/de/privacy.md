---
title: Datenschutz und Hardware
description: Wo Ihre Daten in Lino und den Entwicklertools von Delino verbleiben und wie Delino Berechtigungen und Hardwaresteuerung voneinander trennt.
sidebar: false
outline: false
---

# Datenschutz und Grenzen des Hardwarezugriffs

Wenn Sie eine Sandbox auf Ihrem Computer ausführen, bleibt deren Festplatte lokal. Das bedeutet nicht, dass alle Daten auf diesem Computer verbleiben. Die Dienste von Delino speichern die Informationen, die zur Koordination Ihrer Arbeit erforderlich sind, und Modellanbieter verarbeiten die Anfragen, die Sie an sie senden.

## Wo Ihre Daten verbleiben

| Daten                                                                    | Wo sie verbleiben                                                                                                                                                                                                                            |
| ------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| In Lino gespeicherte Notizen, Links, Dateien und generierte Dokumente    | Delino speichert sie in dem Konto, mit dem Sie angemeldet sind. Nur dieses Konto hat Zugriff. Wenn Sie eine Erinnerung löschen, werden ihr Inhalt, die Notizen, die Schlussfolgerungen und die Links in einer einzigen Transaktion entfernt. |
| Ausführung von Hintergrundaufgaben in Lino                               | Die Aufgaben werden in einer temporären Sandbox mit reinem Lesezugriff auf Ihrem OwnSand-Gerät ausgeführt. Sandboxes haben keinen Zugriff auf Ihren Desktop oder andere lokale Dateien.                                                      |
| Sandbox-Festplatten und lokale Snapshots in OwnSand                      | Sie verbleiben auf dem Gerät, auf dem die Sandbox ausgeführt wird. Ein Snapshot verlässt Ihr Gerät nur, wenn Sie ihn ausdrücklich exportieren.                                                                                               |
| Befehlsausgaben und Dateiübertragungen der Sandbox in OwnSand            | Sie werden direkt zwischen Ihrem Computer und Ihrem Gerät übertragen, sofern das Netzwerk dies zulässt. Andernfalls werden sie ohne Speicherung über ein Relay von Delino weitergeleitet.                                                    |
| SandRun-Aufträge und Entwicklungssitzungen                               | SandRun verwaltet die Warteschlange und den Sitzungsstatus. Die Arbeit wird in virtuellen Maschinen auf Ihren OwnSand-Geräten ausgeführt.                                                                                                    |
| Unterhaltungen mit Agenten in SandCrew                                   | SandCrew speichert das Sitzungsprotokoll. Der Agent wird in einer Sandbox ausgeführt und sendet Anfragen an den ausgewählten Modellanbieter.                                                                                                 |
| SandFlow-Workflows                                                       | SandFlow speichert Workflow-Definitionen, Auslöser, Revisionen des Speichers und den Ausführungsverlauf einschließlich Genehmigungen und Ergebnissen der einzelnen Schritte.                                                                 |
| Datenbank, Schlüssel und Protokolle des selbst gehosteten Delino Gateway | Sie verbleiben vollständig in Ihrer eigenen Installation von Delino Gateway.                                                                                                                                                                 |
| Gateway Cloud                                                            | Der gehostete Dienst speichert die Einstellungen des Arbeitsbereichs, verschlüsselte Zugangsdaten für Anbieter und Nutzungsdaten.                                                                                                            |
| Prompts und Sitzungen von BYOA-Agenten                                   | Sie verbleiben auf dem Computer des Nutzers und beim jeweiligen Modellanbieter des Agenten. Delino erhält keinerlei Daten.                                                                                                                   |
| Abrechnungskonten, Guthaben und Rechnungen                               | Sie werden in [Delino Accounts](https://accounts.delino.io) verwaltet. Polar wickelt Zahlungen ab und speichert die Zahlungsdaten.                                                                                                           |

## Produktübergreifender Zugriff

[Delino Accounts](https://accounts.delino.io) verwaltet die Mitgliedschaft in Organisationen und die Rollen für die einzelnen Produkte. Wenn Sie sich bei Delino Console oder DeliDev anmelden, erhalten Sie dadurch nicht automatisch Zugriff auf alle Produkte. Die Delino CLI verwendet für jeden Dienst einen eigenen API-Schlüssel. Jeder Dienst prüft Ihre Berechtigungen, bevor er Daten zurückgibt.

## Klare Grenzen in Lino

- **Speichern löst nie unbemerkt weitere Vorgänge aus:** Wenn Sie eine Notiz, eine Datei oder einen Link speichern, wird das Original gespeichert, ohne die URL abzurufen oder eine KI-Aufgabe zu starten.
- **Grundsätzlich nur Lesezugriff:** Lino führt die einzelnen Modellinteraktionen in einer Sandbox mit reinem Lesezugriff aus. Lino kann weder Ihren Desktop steuern noch Ihre lokalen Apps verändern, Einkäufe tätigen oder in Ihrem Namen Nachrichten nach außen senden.
- **Die Herkunft bleibt nachvollziehbar:** Originaldateien, Ihre persönlichen Notizen und die Interpretationen von Lino werden getrennt gespeichert. Briefings verlinken auf die Belege, auf denen sie beruhen.
- **Keine lokalen Daten werden unbemerkt entfernt:** Bei der Deinstallation von Lino Desktop bleibt ein vorhandener OwnSand-Dienst standardmäßig erhalten. Vor dem Entfernen von OwnSand werden immer zuerst die betroffenen lokalen Daten angezeigt.

## Sicherheit und Transparenz

- [Delino Docs](https://docs.delino.io) bietet öffentlich zugängliche Anleitungen für Delino Gateway, OwnSand, SandRun und BYOA by Delino.
- Der Quellcode und die Prüfsummen der veröffentlichten Versionen (`SHA256SUMS`) sind auf [GitHub](https://github.com/delinoio/mono) verfügbar.

Erfahren Sie mehr [über Delino](/de/about), entdecken Sie [Lino](/de/lino) oder sehen Sie sich die [Entwicklertools](/de/developers) an.
