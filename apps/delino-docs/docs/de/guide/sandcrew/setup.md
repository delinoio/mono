# SandCrew einrichten

Verwenden Sie für das Gerät, das Runner-Profil und die Sitzung dieselbe Organisation. SandCrew fordert bei SandRun eine Entwicklungssitzung an. SandRun nutzt die Kapazität von OwnSand, ohne dass ein Mitglied einen OwnSand-API-Schlüssel kopieren muss.

## Organisation vorbereiten

1. Wählen Sie in der [Delino-Konsole](/de/guide/getting-started/console) Ihre persönliche Organisation aus oder erstellen Sie ein Team. Der Inhaber gewährt jedem Benutzer Zugriff auf **SandCrew**. Gewähren Sie den Personen, die die SandCrew-Einstellungen verwalten, Administratorrechte für das Produkt. Benutzer, die Sitzungen nutzen, benötigen keine Berechtigung, um die Geräte des Teams einzusehen.
2. Bitten Sie einen OwnSand-Administrator, [die Abrechnung zu verknüpfen und ein Gerät hinzuzufügen](/de/guide/ownsand/quickstart). Prüfen Sie, ob das Gerät online ist und über genügend Kapazität für das benötigte Gastsystem verfügt.
3. [Erstellen Sie in SandRun ein Runner-Profil](/de/guide/sandrun/profiles) für **Entwicklungssitzung** mit einem Linux- oder macOS-Gastsystem und ohne maximale Laufzeit. Windows-Gastsysteme unterstützen die erforderliche Netzwerkkonfiguration nicht, die ausschließlich ausgehende Verbindungen zulässt. Mit einem GitHub-Actions-Profil können Sie keine Sitzung ausführen.
4. Öffnen Sie als Inhaber oder SandCrew-Administrator die **Organisationseinstellungen** in SandCrew. Wählen Sie unter **Zulässige Runner-Profile** das Profil aus und speichern Sie die Einstellungen. Standardmäßig ist kein Profil zugelassen.

## Agenten verbinden

Fügen Sie unter **Einstellungen** [Ihre Zugangsdaten für den Anbieter](/de/guide/sandcrew/secrets) hinzu oder bitten Sie einen SandCrew-Administrator, unter **Organisationseinstellungen** gemeinsame Zugangsdaten zu hinterlegen. Öffnen Sie **Neue Sitzung** und wählen Sie diesen Anbieter aus. Prüfen Sie, ob das Profil verfügbar ist und das Formular nicht mehr zur Eingabe von Zugangsdaten auffordert.

Für SandCrew erhebt Delino keine separate Nutzungsgebühr. Die Organisation bezahlt für die [Nutzung von OwnSand](/de/guide/accounts-billing/prices). Informationen zu den Modellkosten finden Sie in den Bedingungen des Anbieterkontos, dessen Zugangsdaten Sie angeben.

## Inaktivitäts- und Aufbewahrungsfristen festlegen

Legen Sie unter **Organisationseinstellungen** die Wartezeit bis zum Pausieren auf einen ganzzahligen Wert zwischen 1 und 1.440 Minuten fest (Standard: 10). Legen Sie die Aufbewahrungsdauer für pausierte Sitzungen auf 1 bis 365 ganze Tage (Standard: 30) oder **Unbegrenzt** fest. Die Wartezeit beginnt, wenn der Agent auf eine Eingabe wartet, nicht während er arbeitet.

Wenn Sie die Aufbewahrungsdauer verkürzen, kann eine bestehende Pause früher enden. Wenn Sie die Aufbewahrungsdauer verlängern, verschiebt sich ein bereits angezeigter Löschzeitpunkt nicht unbedingt. Prüfen Sie die Sitzungsliste und [speichern Sie Ihre Arbeit vor diesem Zeitpunkt](/de/guide/sandcrew/sessions).
