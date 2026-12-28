# Zugangsdaten und Secrets

Mit den Zugangsdaten eines Anbieters kann der Agent ein Modell verwenden. Sitzungs-Secrets sind optionale Umgebungsvariablen für andere Dienste. Weder Zugangsdaten noch Sitzungs-Secrets eignen sich zum Speichern von Werten, die der Code in der Sandbox nicht lesen darf.

## Zugangsdaten für einen Anbieter auswählen

Öffnen Sie in der richtigen Organisation **Einstellungen** → **Ihre Anbieter-Zugangsdaten**. Wählen Sie beim gewünschten Anbieter **Hinterlegen** aus, wählen Sie den Typ und speichern Sie den Wert.

- **Claude Code:** Geben Sie einen API-Schlüssel oder das Token aus `claude setup-token` an.
- **OpenAI Codex:** Geben Sie einen API-Schlüssel an oder wählen Sie eine `auth.json`-Datei aus. Die Datei muss ein JSON-Objekt enthalten und darf höchstens 64 KiB groß sein. Gültiges JSON garantiert nicht, dass der Anbieter die Anmeldung akzeptiert.

Ihre Zugangsdaten haben Vorrang vor den Zugangsdaten der Organisation für denselben Anbieter. Wenn Sie Ihre Zugangsdaten löschen, verwenden neue Sitzungen die gemeinsam genutzten Zugangsdaten, sofern diese verwendbar sind. Inhaber und SandCrew-Administratoren können unter **Organisationseinstellungen** für jeden Anbieter einen Satz Zugangsdaten festlegen. Geben Sie Zugangsdaten nur frei, wenn Sie allen Mitgliedern vertrauen, die sie verwenden können.

Für OpenAI Codex kann eine Organisation einen API-Schlüssel freigeben. Unter **Ihre Zugangsdaten für Anbieter** können Sie eine `auth.json`-Datei zur Anmeldung verwenden. Wenn Ihre Organisation bisher eine `auth.json`-Datei freigegeben hat, fügen Sie Ihre eigenen Zugangsdaten für Codex hinzu, bevor Sie eine neue Sitzung starten. Inhaber und SandCrew-Administratoren können die alte Datei unter **Organisationseinstellungen** löschen oder durch einen API-Schlüssel ersetzen. Bereits gestartete Sitzungen behalten die Datei, die sie erhalten haben.

SandCrew zeigt gespeicherte Werte nicht erneut an. Wählen Sie **Ersetzen**, um einen Wert zu ändern. Wenn Sie die Zugangsdaten für einen Anbieter ändern, werden die Zugangsdaten, die eine laufende Sitzung erhalten hat, nicht widerrufen. Sollten diese Zugangsdaten offengelegt werden, widerrufen Sie sie beim Anbieter und ersetzen Sie sie, bevor Sie eine neue Sitzung starten.

## Ein Secret an eine einzelne Sitzung übergeben

1. Wählen Sie unter **Einstellungen** → **Sitzungs-Secrets** die Option **Secret hinzufügen** aus. Wählen Sie einen Namen wie `PROJECT_READ_TOKEN` und fügen Sie einen kurzzeitig gültigen Wert ein, der nur die für die Aufgabe erforderlichen Zugriffsrechte gewährt.
2. Wählen Sie unter **Neue Sitzung** das Secret aus. Standardmäßig sind keine Secrets ausgewählt. Verwenden Sie im Prompt den Namen der Variablen. Fügen Sie den Wert nicht in den Chat ein und fordern Sie den Agenten nicht auf, ihn auszugeben.
3. Widerrufen Sie den Wert nach Abschluss der Aufgabe dort, wo er ausgestellt wurde. Löschen Sie das gespeicherte Secret, wenn Sie es nicht mehr benötigen. Falls der Agentenprozess beim Fortsetzen der Sitzung neu gestartet werden muss, erhält er die aktuellen Werte der ausgewählten Secrets und überspringt gelöschte Secrets.

Sie können pro Organisation 100 Secrets für den eigenen Gebrauch speichern. Namen müssen eindeutig sein und aus 1 bis 128 ASCII-Buchstaben, Ziffern oder Unterstrichen bestehen. Namen dürfen nicht mit einer Ziffer oder `SANDCREW_` beginnen. Verwenden Sie auch keine reservierten Agentenvariablen. Jeder Wert darf höchstens 32 KiB groß sein und kein NUL-Zeichen enthalten. Die ausgewählten Namen und Werte dürfen zusammen höchstens 192 KiB groß sein. Wenn die gesamte Startanforderung 256 KiB überschreitet, wählen Sie weniger oder kleinere Secrets aus.
