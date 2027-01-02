# TypeScript-Workflows

Wählen Sie im Editor TypeScript und ein Linux-Entwicklungssitzungsprofil aus. Dessen Image muss SJE, die Engine, die den Workflow-Code ausführt, unter `/usr/local/bin/sje` enthalten. Verwenden Sie ein einziges Modul, das mit einem asynchronen Standardexport beginnt. Davor dürfen nur Kommentare stehen, setzen Sie Typen und Hilfsfunktionen daher dahinter. Der Runner stellt die Funktionen direkt bereit und entfernt die Typangaben, ohne sie zu prüfen. Importieren Sie keine Pakete und verlassen Sie sich nicht auf globale Node.js-Variablen.

## Vor dem Ausführen von Befehlen um Genehmigung bitten

Speichern Sie diesen Workflow und starten Sie ihn mit `{"label":"test runner"}`. Verweigern Sie die Genehmigung, um den vorzeitigen Ausstieg zu testen. Erteilen Sie die Genehmigung bei einer zweiten Ausführung, um zwei Schritte in derselben Gruppe zu sehen.

```ts
export default async function workflow(input: { label: string }) {
  const allowed = await approval("Inspect", `Read system details for ${input.label}?`);
  if (!allowed) return { skipped: true };
  const [system, cpu] = await Promise.all([
    command("System", ["uname", "-s"], { group: "Host" }),
    command("Architecture", ["uname", "-m"], { group: "Host" }),
  ]);
  return { system: system.stdout, cpu: cpu.stdout };
}
```

Jeder Aufruf von `command()` läuft in einer einmalig verwendeten Sitzung. Übergeben Sie Ergebnisse explizit, statt davon auszugehen, dass der nächste Befehl eine Datei auf demselben Datenträger vorfindet. Um eine Sandbox über mehrere Schritte und bei der erneuten Wiedergabe beizubehalten, verwalten Sie sie mit `sand.provision` und den übrigen `sand.*`-Hilfsfunktionen.

## Funktionsreferenz

- `command(name, argv)` gibt `exitCode`, `stdout` und `stderr` zurück. Geben Sie die ausführbare Datei zuerst an.
- `agent(name, prompt)` gibt `text` und eine SandCrew-`sessionId` zurück.
- `approval(name, prompt)` gibt `true` oder `false` zurück. Berücksichtigen Sie beide Ergebnisse.
- `sleep(ms)` gibt nach Ablauf der Wartezeit `null` zurück. Geben Sie eine Dauer von 0 bis 365 Tagen in ganzen Millisekunden an.
- `waitForEvent(event)` gibt die JSON-Daten zurück, die der Inhaber für den wartenden Schritt bereitstellt.
- `sand.devices()` listet die OwnSand-Geräte der Organisation mit ihrem Status, ihren Limits, ihrer Belegung, der Host-Auslastung und dem Aufnahmestatus auf.
- `sand.provision(spec)` erstellt eine dauerhafte OwnSand-Sandbox und gibt `sandboxId`, `deviceId`, `guestOs` und `restorePath` zurück.
- `sand.exec(sandboxId, argv, execOptions)` führt einen Befehl in dieser Sandbox aus und gibt `exitCode`, `stdout`, `stderr` sowie ein Kürzungskennzeichen zurück.
- `sand.readFile(sandboxId, path)` und `sand.writeFile(sandboxId, path, content, fileOptions)` lesen und schreiben UTF-8-Dateien in dieser Sandbox.
- `sand.snapshot(sandboxId)`, `sand.pause(sandboxId)`, `sand.resume(sandboxId)` und `sand.release(sandboxId)` erstellen einen Snapshot, pausieren oder setzen die Sandbox fort oder geben sie nach Abschluss frei.
- `crew.run(spec)` startet eine SandCrew-Sitzung in einer neuen oder vorhandenen Sandbox und gibt `sessionId`, `text`, `sandboxId` und `deviceId` zurück.
- `crew.attach(sandboxId, spec)` verbindet einen SandCrew-Agenten mit einer vorhandenen Sandbox und gibt `sessionId`, `text`, `sandboxId` und `deviceId` zurück.
- `crew.send(sessionId, prompt)` sendet einen Folgeschritt an eine SandCrew-Sitzung und gibt `sessionId` und `text` zurück.

Jeder Aufruf akzeptiert nach seinen aufrufspezifischen Argumenten (wie `execOptions`, `fileOptions` oder `spec`) ein optionales abschließendes Schritt-Optionsobjekt. `group` kennzeichnet zusammengehörige Schritte. `parent` ist die bei 1 beginnende Nummer eines früheren Aufrufs. `retries` erlaubt 0 bis 10 zusätzliche Versuche. Der Standardwert ist 0. Verwenden Sie Wiederholungsversuche nur, wenn sich der Vorgang gefahrlos wiederholen lässt.

Verwenden Sie für jede Operation `await`. Gleichzeitig ausgelöste Aufrufe bilden einen Stapel von bis zu 128 Operationen. Pro Ausführung sind 4.096 Operationen zulässig. Schrittnamen, Gruppenbezeichnungen und Ereignisbezeichnungen dürfen jeweils bis zu 256 UTF-8-Bytes lang sein. Die Nutzdaten jeder Operation dürfen bis zu 256 KiB JSON umfassen. Begrenzen Sie jeden Skriptaufruf auf 30 Sekunden und 4 MiB Ausgabe, einschließlich erneut abgespielter Operationen.

Bei der [Wiederherstellung](/de/guide/sandflow/runs) führt SandFlow denselben Code mit den gespeicherten Ergebnissen aus. Verwenden Sie niemals die Uhrzeit oder Zufallszahlen, um den nächsten Aufruf zu bestimmen. Bei einer abweichenden Aufrufreihenfolge wird die Ausführung angehalten.
