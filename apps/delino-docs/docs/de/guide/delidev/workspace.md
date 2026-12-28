# In DeliDev arbeiten

Die Seitenleiste enthält **Posteingang**, **Sitzungen**, **Workflows**, **Compute**, **Umgebungen**, **Workspace-Verwaltung**, **Konto und Abrechnung** und **Einstellungen**. Drücken Sie `⌘K` oder `Ctrl+K`, um nach einer Ansicht oder Organisation zu suchen.

## Den Posteingang bearbeiten

Im **Posteingang** finden Sie alles, was in der ausgewählten Organisation Ihre Aufmerksamkeit erfordert:

- SandCrew-Sitzungen, die eine Eingabe benötigen, gerade pausiert werden oder pausiert sind. Öffnen Sie eine Sitzung, um zu antworten, oder setzen Sie eine pausierte Sitzung fort.
- Genehmigungsschritte aus SandFlow. Wählen Sie **Genehmigen** oder **Ablehnen**.
- Fehlgeschlagene oder abgelaufene SandRun-Anfragen.
- Einladungen zu Organisationen. Fügen Sie die Einladungs-ID oder den Link ein, um die Einladung anzunehmen.

## Einem Agenten antworten

Unter **Sitzungen** sehen Sie nur Ihre eigenen Sitzungen. Wählen Sie **Neue Sitzung**, dann Claude Code oder OpenAI Codex, ein zulässiges Runner-Profil und die Berechtigungen, und geben Sie die erste Nachricht ein. Zunächst ist **Automatisch genehmigen** ausgewählt. Wählen Sie **Vor der Tool-Ausführung nachfragen**, wenn Sie jede Berechtigungsanfrage selbst beantworten möchten. [Prüfen Sie zuerst, worauf die Sandbox Lesezugriff hat](/de/guide/sandcrew/secrets). Wenn kein Runner-Profil vorhanden ist, folgen Sie der [Anleitung zur Einrichtung von SandCrew](/de/guide/sandcrew/setup).

Öffnen Sie eine Sitzung, um Nachrichten zu lesen, Tool-Aufrufe und Dateiänderungen zu prüfen und ausstehende Berechtigungsanfragen zu beantworten. Senden Sie eine Nachricht oder Ihre Entscheidung, um eine [pausierte Sitzung fortzusetzen](/de/guide/sandcrew/sessions). **Stoppen** funktioniert auch, während ein Agent auf eine Genehmigung wartet.

## Einen lokalen Agenten ausführen {#local-agents}

Die Desktop-App kann einen auf Ihrem Computer installierten Coding-Agenten mit dessen eigener Anmeldung ausführen. Eine Anmeldung bei Delino ist nicht erforderlich. Öffnen Sie **Sitzungen** und wählen Sie **Lokale Agenten**, oder wählen Sie auf dem Anmeldebildschirm **Lokale Agenten ohne Anmeldung verwenden**. Fügen Sie einen zulässigen Ordner hinzu, wählen Sie einen [von BYOA unterstützten Agenten](/de/guide/byoa/agents), geben Sie die Aufgabe ein und wählen Sie **Lokal ausführen**. Beantworten Sie die Berechtigungsanfragen des Agenten in der App.

## Einen Lauf prüfen

Öffnen Sie **Compute**, um SandRun-Anfragen anzuzeigen, auch bereits beendete. Um eine Anfrage in der Warteschlange abzubrechen, wählen Sie **Anfrage abbrechen** und bestätigen Sie. Dadurch verhindern Sie, dass SandRun der Anfrage einen Runner zuweist. Bei einem GitHub Actions-Job brechen Sie den Job auch in GitHub ab. Siehe [Warteschlange verwalten](/de/guide/sandrun/queue). Unter **Compute** verwalten Sie auch Entwicklungssitzungen, Runner-Profile, Integrationen und API-Schlüssel.

## Eine Sandbox verwalten

Öffnen Sie **Umgebungen**, um Geräte, [OwnSand-Sandboxen](/de/guide/ownsand/sandboxes), Snapshots, Vorlagen, Registrierungstokens und API-Schlüssel zu verwalten. Sie können eine laufende Sandbox pausieren oder eine pausierte fortsetzen. Verwalten Sie eine Programmiersitzung unter **Sitzungen**, nicht über die Sandbox-Liste.

## Einen Workflow ausführen

Öffnen Sie **Workflows**, um [SandFlow-Workflows](/de/guide/sandflow) zu erstellen und auszuführen, die Schritte jedes Laufs zu verfolgen, einen wartenden Schritt zu genehmigen oder abzulehnen und dem Workflow-Speicher Einträge hinzuzufügen.

## Team und Abrechnung verwalten

Unter **Workspace-Verwaltung** verwalten Sie Mitglieder, Einladungen, Teameinstellungen, SandCrew-Zugangsdaten und -Secrets sowie die SandCrew-Richtlinie. Nur der Inhaber kann den [Produktzugriff](/de/guide/getting-started/console) ändern. DeliDev verschickt Einladungen nicht per E-Mail: Kopieren Sie die Einladungs-ID und senden Sie sie Ihrem Teammitglied. Unter **Konto und Abrechnung** verwalten Sie Ihr Profil und die [Abrechnungskonten](/de/guide/accounts-billing) einschließlich Abonnement, Aufladungen und Rechnungen.

## Eine fehlende Ansicht oder Organisation finden

Fehlt eine Ansicht in der Seitenleiste, können Sie das Produkt in der ausgewählten Organisation nicht verwenden. Wechseln Sie die Organisation oder bitten Sie den Inhaber um die [Produktfreigabe](/de/guide/getting-started/console). Fehlt eine Organisation, prüfen Sie, mit welchem Konto Sie angemeldet sind.
