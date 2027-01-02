# Computer einrichten

Verwenden Sie unter macOS oder Windows **Mein Computer**, um Aufgaben mit oder ohne Chat auszuführen. Wählen Sie **Nur chatten**, wenn Sie kein Linux-Gastsystem ausführen können oder dieser Computer bereits zu einer anderen Organisation gehört. Bei dieser Auswahl bleiben ein vorhandener OwnSand-Dienst und seine Aufträge unverändert. Die Linux-App hat kein **Mein Computer**. Sie bietet Chat, Erinnerungen, Aufgaben und Briefings, kann aber keinen Computer einrichten.

## Organisation vorbereiten

1. Melden Sie sich bei [Delino Console](https://console.delino.io) an. Wählen Sie die Organisation aus, auf deren Geräten die Aufgaben ausgeführt werden sollen. Auch andere OwnSand-Mitglieder können diese Kapazität nutzen.
2. Prüfen Sie, ob Sie in dieser Organisation Zugriff auf OwnSand, SandRun und SandCrew haben. SandRun [verwendet die OwnSand-Geräte der Organisation](/de/guide/sandrun/ownsand-link), daher müssen Sie die beiden nicht verbinden. Bei der Einrichtung wird kein Team erstellt.
3. Bitten Sie den Inhaber, [die Abrechnung zu verknüpfen](/de/guide/accounts-billing#set-up-billing). Prüfen Sie in [Delino Accounts](https://accounts.delino.io) das Abonnement und stellen Sie sicher, dass das Guthaben positiv ist. Ein OwnSand-Inhaber oder -Administrator muss das Gerät registrieren.

## Computer testen

Wählen Sie die Organisation ausdrücklich aus. Installieren oder reparieren Sie OwnSand, wenn Sie dazu aufgefordert werden. Prüfen Sie die Grenzwerte, bevor Sie sie akzeptieren. Die Standardwerte für ein neues Gerät sind zwei vCPUs, 4.096 MiB Arbeitsspeicher und 32 GiB Festplattenspeicher. Bei der Einrichtung wird das Linux-Image vorbereitet und eine temporäre Sandbox auf diesem Computer gestartet. Warten Sie, bis der Test abgeschlossen ist.

Für die Einrichtung wird das Profil `lino-assistant` für Linux-Entwicklungssitzungen mit ausgehendem Netzwerkzugriff und unbegrenzter Laufzeit verwendet. Die Einrichtung lässt `lino-assistant` in SandCrew automatisch zu, wenn Sie die erforderliche Berechtigung haben; bitten Sie andernfalls einen SandCrew-Inhaber oder -Administrator darum, das Profil zuzulassen. Verknüpfen Sie in SandCrew Ihre eigenen [Agentenzugangsdaten](/de/guide/sandcrew/setup). Wenn die Einrichtung abbricht, prüfen Sie die ausgewählte Organisation, den Gerätestatus, das Image und das Profil, bevor Sie es erneut versuchen. Ersetzen Sie keine Geräteregistrierung, die nicht zu dieser Einrichtung gehört.

## Gerät pausieren oder entfernen

Pausieren Sie das Gerät, um die Annahme neuer Aufgaben zu verhindern, nicht um eine [bestimmte Aufgabe](/de/guide/lino/tasks) zu stoppen. Wenn Sie Lino entfernen, läuft OwnSand standardmäßig weiter. Prüfen Sie vor der Deinstallation des Dienstes, welche Aufgaben und lokalen Daten betroffen sind, und bestätigen Sie die Deinstallation nur, wenn Sie diese tatsächlich entfernen möchten.
