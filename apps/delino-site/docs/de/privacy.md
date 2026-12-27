---
title: Datenschutz und Hardware
description: Wo Ihre Daten in Lino und den Delino-Entwicklertools bleiben und wie Delino Berechtigungen und Hardwaresteuerung voneinander trennt.
sidebar: false
outline: false
---

# Datenschutz und Hardwarezugriff

Die Software von Delino folgt einem einfachen Grundsatz: Die Ausführung von Aufgaben und die Verarbeitung sensibler Daten bleiben auf Geräten, die Sie kontrollieren, und alle Berechtigungsgrenzen werden klar ausgewiesen.

## Wo Ihre Daten bleiben

| Daten                                                                      | Wo sie bleiben                                                                                                                                                                                                                               |
| -------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| In Lino gespeicherte Notizen, Links, Dateien und generierte Dokumente      | Werden in dem Konto gespeichert, mit dem Sie angemeldet sind. Nur der Eigentümer hat Zugriff. Wenn Sie eine Erinnerung löschen, werden ihr Inhalt, die Notizen, die Schlussfolgerungen und die Links in einer einzigen Transaktion entfernt. |
| Ausführung von Lino-Hintergrundaufgaben                                    | Erfolgt in einer temporären Sandbox mit reinem Lesezugriff auf Ihrem OwnSand-Gerät. Sandboxes haben keinen Zugriff auf Ihren Desktop oder andere lokale Dateien.                                                                             |
| Virtuelle Festplatten der OwnSand-Sandboxes und lokale Snapshots           | Bleiben auf dem Gerät, auf dem die Sandbox ausgeführt wird. Ein Snapshot verlässt Ihr Gerät nur, wenn Sie ihn ausdrücklich exportieren.                                                                                                      |
| Befehlsausgaben und Dateiübertragungen der Sandbox                         | Werden direkt zwischen Ihrem Computer und Ihrem Gerät übertragen, sofern das Netzwerk dies zulässt. Andernfalls werden sie über einen Delino-Relay-Server weitergeleitet, ohne dort gespeichert zu werden.                                   |
| Datenbank, Schlüssel und Protokolle eines selbst gehosteten Delino Gateway | Bleiben vollständig innerhalb Ihrer eigenen Delino Gateway-Installation.                                                                                                                                                                     |
| Prompts und Sitzungen von BYOA-Agenten                                     | Bleiben auf dem Computer des Nutzers und beim jeweiligen Modellanbieter des Agenten. Delino erhält keine Daten.                                                                                                                              |
| Abrechnungskonten, Guthaben und Rechnungen                                 | Werden in [Delino Accounts](https://accounts.delino.io) verwaltet. Polar wickelt Zahlungen ab und speichert die Zahlungsdaten.                                                                                                               |

## Klare Grenzen in Lino

- **Speichern löst keine versteckten Vorgänge aus:** Wenn Sie eine Notiz, eine Datei oder einen Link speichern, wird das Original gespeichert, ohne die URL abzurufen oder eine KI-Aufgabe zu starten.
- **Grundsätzlich nur Lesezugriff:** Lino führt Modellinteraktionen in einer Sandbox mit reinem Lesezugriff aus. Lino kann weder Ihren Desktop steuern noch Ihre lokalen Apps verändern, Einkäufe tätigen oder in Ihrem Namen Nachrichten an Dritte senden.
- **Die Herkunft bleibt nachvollziehbar:** Originaldateien, Ihre persönlichen Notizen und die Interpretationen von Lino werden getrennt gespeichert. Briefings verlinken auf die Belege, auf denen sie beruhen.
- **Keine unbemerkte lokale Entfernung:** Bei der Deinstallation von Lino Desktop bleibt ein vorhandener OwnSand-Dienst standardmäßig erhalten. Vor dem Entfernen von OwnSand werden Ihnen immer zuerst die betroffenen lokalen Daten angezeigt.

## Sicherheit und Transparenz

- Die öffentliche Dokumentation zu allen gehosteten und selbst gehosteten Entwicklerdiensten finden Sie auf [Delino Docs](https://docs.delino.io).
- Der Quellcode und die Prüfsummen der veröffentlichten Versionen (`SHA256SUMS`) werden auf [GitHub](https://github.com/delinoio/mono) veröffentlicht.

Erfahren Sie mehr [über Delino](/de/about), entdecken Sie [Lino](/de/lino) oder sehen Sie sich die [Entwicklertools](/de/developers) an.
