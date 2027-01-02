# Protokoll und Transporte

`byoa serve --stdio` kommuniziert über stdin und stdout mit einer Anwendung. Verwenden Sie das Protokoll direkt, wenn Sie Tauri nicht verwenden, zum Beispiel in Electron, in einer Editor-Erweiterung oder in einem Programm, das in einer anderen Sprache geschrieben ist.

Die Protokollversion ist `1.1`. `byoa` 0.2.6 und ältere Versionen verwenden `1.0`. Der Paketname der Nachrichten ist `delino.byoa.v1`. Die [Nachrichtendefinitionen](https://github.com/delinoio/mono/tree/byoa%400.3.2/protos/delino/byoa/v1) liegen als Protocol-Buffers-Dateien vor.

## Server starten

```sh
byoa serve --stdio --allow-dir /home/user/project
```

- `--allow-dir` erlaubt Ausführungen in einem Verzeichnis und seinen Unterverzeichnissen. Der Pfad muss absolut sein und das Verzeichnis muss existieren. Geben Sie das Flag für weitere Verzeichnisse mehrfach an. Ohne dieses Flag kann keine Ausführung starten.
- `--allow-auto-approve` erlaubt Ausführungen mit automatischer Genehmigung.
- `--allow-codex-persistent-rules` bietet Optionen zur dauerhaften Genehmigung von Codex-Befehlspräfixen an.
- `--agent-path <agent>=<path>` legt die ausführbare Datei eines Agenten fest.

Diese Argumente legen die Richtlinie fest. Keine Nachricht kann sie ändern. Lassen Sie diese Argumente niemals von nicht vertrauenswürdigem Code festlegen.

`byoa` schreibt ausschließlich Nachrichten nach stdout. Das Log wird nach stderr geschrieben, mit einem JSON-Objekt pro Zeile. Lesen Sie stderr aus oder verwerfen Sie die Ausgabe, damit der Puffer nicht vollläuft.

## Nachrichtenformat

- Jede Nachricht besteht aus einem JSON-Objekt in UTF-8 in einer einzigen Zeile, die mit einem Zeilenvorschub endet. Sie schreiben eine `ClientMessage` und `byoa` schreibt eine `ServerMessage`.
- Das JSON entspricht dem Standard-JSON-Format von Protocol Buffers: Feldnamen in lowerCamelCase, Enum-Werte mit ihrem vollständigen Namen und Zeitangaben als RFC-3339-Zeichenfolgen.
- Felder mit einem leeren Wert oder dem Wert 0 werden weggelassen. Die Leerzeichen im JSON können variieren. Verwenden Sie daher einen JSON-Parser.
- Eine Zeile darf höchstens 4 MiB lang sein. Auf eine längere Zeile antwortet `byoa` mit `ERROR_CODE_INVALID_REQUEST`.
- Ignorieren Sie unbekannte Felder, Enum-Werte und Nachrichten. Sie können in einer späteren Nebenversion hinzukommen.

## Anfragen

Jede Anfrage hat eine `id`, die Sie selbst wählen. Sie ist für die Verbindung eindeutig und höchstens 128 Byte lang. Jede Antwort enthält denselben Wert in `requestId`. Anfragen können gleichzeitig ausgeführt werden und ihre Antworten können in beliebiger Reihenfolge eintreffen.

Jede Anfrage erhält genau eine abschließende Nachricht: die zugehörige Antwort oder `error`. Nur `login` und `startRun` erhalten davor Fortschrittsmeldungen.

| Anfrage            | Felder                                                                        | Fortschritt     | Abschließende Nachricht |
| ------------------ | ----------------------------------------------------------------------------- | --------------- | ----------------------- |
| `hello`            | `protocolVersion` (`major`, `minor`), `clientName`, `clientVersion`           | Keine           | `hello`                 |
| `listAgents`       | Keine                                                                         | Keine           | `listAgents`            |
| `login`            | `agent`, `method`                                                             | `loginProgress` | `login`                 |
| `logout`           | `agent`                                                                       | Keine           | `logout`                |
| `startRun`         | `agent`, `prompt`, `workingDirectory`, `permissionMode`, `sessionId`, `model` | `runEvent`      | `run`                   |
| `answerPermission` | `runId`, `permissionRequestId`, `optionId`                                    | Keine           | `answerPermission`      |
| `cancel`           | `targetId`                                                                    | Keine           | `cancel`                |

- `hello` muss die erste Anfrage sein. `byoa` lehnt jede vorherige Anfrage ab.
- `runId` und `targetId` entsprechen der `id` der Anfrage `startRun` bzw. `login`.
- Nach einem `cancel` endet die Zielanfrage mit `ERROR_CODE_CANCELLED`, sofern sie nicht bereits zuvor beendet wurde.
- `requestId` fehlt in einer Fehlermeldung nur dann, wenn `byoa` die ID Ihrer Zeile nicht verwenden konnte.

## Beispiel

Diese Zeilen starten eine Ausführung und erlauben einen Befehl. `>` kennzeichnet eine Zeile, die Sie schreiben, und `<` eine Zeile von `byoa`:

```text
> {"id":"1","hello":{"protocolVersion":{"major":1,"minor":0},"clientName":"my-app"}}
< {"requestId":"1","hello":{"protocolVersion":{"major":1,"minor":1},"byoaVersion":"0.3.2"}}
> {"id":"2","startRun":{"agent":"AGENT_CLAUDE_CODE","prompt":"Run the tests","workingDirectory":"/home/user/project","permissionMode":"PERMISSION_MODE_ASK"}}
< {"requestId":"2","runEvent":{"sequence":1,"time":"2026-12-25T03:34:19.862807Z","started":{"sessionId":"3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10","model":"claude-sonnet"}}}
< {"requestId":"2","runEvent":{"sequence":2,"time":"2026-12-25T03:34:19.863Z","messageChunk":{"textId":"m1#0","text":"I will run the tests."}}}
< {"requestId":"2","runEvent":{"sequence":3,"time":"2026-12-25T03:34:19.863060Z","permissionRequest":{"permissionRequestId":"1","toolCall":{"toolCallId":"t1","title":"npm test","kind":"TOOL_KIND_EXECUTE","status":"TOOL_CALL_STATUS_PENDING","command":"npm test"},"options":[{"optionId":"allow","label":"Allow once","kind":"PERMISSION_OPTION_KIND_ALLOW_ONCE"},{"optionId":"reject","label":"Reject","kind":"PERMISSION_OPTION_KIND_REJECT_ONCE"}]}}}
> {"id":"3","answerPermission":{"runId":"2","permissionRequestId":"1","optionId":"allow"}}
< {"requestId":"2","runEvent":{"sequence":4,"time":"2026-12-25T03:34:21.759840Z","permissionResolved":{"permissionRequestId":"1","optionId":"allow"}}}
< {"requestId":"3","answerPermission":{}}
< {"requestId":"2","runEvent":{"sequence":5,"time":"2026-12-25T03:34:21.762122Z","toolCall":{"toolCallId":"t1","title":"npm test","kind":"TOOL_KIND_EXECUTE","status":"TOOL_CALL_STATUS_COMPLETED","command":"npm test","output":"3 tests passed"}}}
< {"requestId":"2","run":{"outcome":"RUN_OUTCOME_COMPLETED"}}
```

## Agentenstatus {#agent-status}

`listAgents` gibt für jeden unterstützten Agenten einen Eintrag in `agents` zurück, auch wenn er nicht installiert ist:

| Feld             | Werte                                                                                                                |
| ---------------- | -------------------------------------------------------------------------------------------------------------------- |
| `agent`          | `AGENT_CODEX`, `AGENT_CLAUDE_CODE`, `AGENT_GROK`, `AGENT_ANTIGRAVITY`, `AGENT_OPENCODE`                              |
| `installState`   | `INSTALL_STATE_NOT_INSTALLED`, `INSTALL_STATE_INCOMPATIBLE`, `INSTALL_STATE_INSTALLED`                               |
| `version`        | Die installierte Version. Fehlt, wenn sie unbekannt ist.                                                             |
| `minimumVersion` | Die älteste Version, die `byoa` unterstützt.                                                                         |
| `loginState`     | `LOGIN_STATE_LOGGED_OUT`, `LOGIN_STATE_LOGGED_IN`, `LOGIN_STATE_UNKNOWN`                                             |
| `account`        | `kind` (`ACCOUNT_KIND_SUBSCRIPTION`, `ACCOUNT_KIND_API_KEY` oder `ACCOUNT_KIND_OTHER`), `displayName` und `planName` |
| `loginMethods`   | `LOGIN_METHOD_BROWSER`, `LOGIN_METHOD_DEVICE_CODE`. Fehlt, wenn sich der Benutzer direkt beim Agenten anmeldet.      |
| `capabilities`   | `AGENT_CAPABILITY_PERMISSION_REQUESTS`, `AGENT_CAPABILITY_RESUME_SESSION`, `AGENT_CAPABILITY_LOGOUT`                 |

Ein Agent ist einsatzbereit, wenn er installiert und angemeldet ist. `byoa` sendet keine Nachricht, wenn sich ein Status ändert. Fragen Sie den Status nach einer Benutzeraktion erneut ab.

Eine `loginProgress`-Nachricht enthält einen der folgenden Schritte. Ein späterer Schritt ersetzt den vorherigen:

- `browser` mit `url` und `openedByAgent`. Öffnen Sie die Seite, sofern der Agent sie nicht bereits geöffnet hat.
- `deviceCode` mit `verificationUrl`, `userCode` und, sofern vom Agenten gemeldet, `expireTime`.

## Ausführungsereignisse

Jedes `runEvent` enthält eine lückenlos ab 1 aufsteigende `sequence`, eine Zeitangabe `time` und eines der folgenden Ereignisse:

| Ereignis             | Inhalt                                                                                                                 |
| -------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `started`            | `sessionId` und `model`. Das erste Ereignis einer Ausführung, die den Agenten erreicht hat.                            |
| `messageChunk`       | `textId` und `text`. Hängen Sie die Teile mit derselben `textId` aneinander.                                           |
| `reasoningChunk`     | `textId` und `text` der Überlegungen.                                                                                  |
| `toolCall`           | Der vollständige aktuelle Zustand eines Werkzeugaufrufs. Er ersetzt den vorherigen Zustand mit derselben `toolCallId`. |
| `permissionRequest`  | `permissionRequestId`, `toolCall`, `reason` und `options`. Senden Sie `answerPermission` mit einer `optionId`.         |
| `permissionResolved` | Die Anfrage ist abgeschlossen. `optionId` fehlt, wenn sie ohne Antwort abgeschlossen wurde.                            |

Ein `toolCall` enthält `toolCallId`, `title`, `kind`, `status`, `command`, `paths`, `diffs` (`path` und `unifiedDiff`), `output` und `truncated`.

Seit Protokoll `1.1` kann ein `toolCall` der Art `TOOL_KIND_EXECUTE` auch `workingDirectory` und `workingDirectoryOutsideRun` enthalten. Die Treiber für Grok Build, Antigravity CLI und OpenCode setzen diese Felder, wenn der Agent einen Ort meldet. `workingDirectoryOutsideRun` ist `true`, wenn das Verzeichnis außerhalb des Ausführungsverzeichnisses liegt oder `byoa` es nicht auflösen kann.

- `kind`: `TOOL_KIND_READ`, `TOOL_KIND_EDIT`, `TOOL_KIND_SEARCH`, `TOOL_KIND_EXECUTE`, `TOOL_KIND_FETCH` oder `TOOL_KIND_OTHER`
- `status`: `TOOL_CALL_STATUS_PENDING`, `TOOL_CALL_STATUS_IN_PROGRESS`, `TOOL_CALL_STATUS_COMPLETED` oder `TOOL_CALL_STATUS_FAILED`

`permissionMode` muss `PERMISSION_MODE_ASK` oder `PERMISSION_MODE_AUTO_APPROVE` sein. Es gibt keinen Standardwert.

Das Feld `outcome` der abschließenden `run`-Nachricht hat den Wert `RUN_OUTCOME_COMPLETED`, `RUN_OUTCOME_REFUSED`, `RUN_OUTCOME_LIMIT_REACHED` oder `RUN_OUTCOME_REJECTED`. Eine fehlgeschlagene oder abgebrochene Ausführung endet mit `error`. Diese Nachricht enthält einen `code`, eine `message` für Entwickler und, sofern vom Agenten gemeldet, eine `retryTime`. Siehe [alle Fehlercodes](/de/guide/byoa/troubleshooting#error-codes).

## Agentenprozesse

- Codex, Grok, Antigravity und OpenCode verwenden jeweils einen Prozess für alle Sitzungen einer Verbindung. OpenCode verwendet einen zweiten Prozess für die automatische Genehmigung. Claude Code verwendet einen Prozess pro Ausführung.
- `byoa` beendet einen Prozess, der 5 Minuten lang keine Aufgaben hatte. Die nächste Ausführung startet ihn erneut.
- Wenn ein Prozess unerwartet endet, enden seine anderen aktiven Ausführungen und Anmeldevorgänge mit `ERROR_CODE_AGENT_FAILED`.
- `listAgents` startet einen untätigen Agentenprozess neu, damit er eine Anmeldung oder Abmeldung aus einem anderen Programm erkennt.

## Verbindung beenden

Schließen Sie stdin. `byoa` bricht dann die Ausführungen und Anmeldevorgänge ab, beendet die Agenten und beendet sich innerhalb von 25 Sekunden. Dies geschieht auch, wenn Ihre Anwendung abstürzt.

Lesen Sie stdout fortlaufend aus, solange die Verbindung geöffnet ist. Wenn Sie stdout nicht auslesen und gleichzeitig viele Anfragen senden, beendet sich `byoa` nach 30 Sekunden.

## Einen Transport implementieren

`@delino/byoa-react` funktioniert mit jedem Objekt, das `Transport` implementiert. Ein Transport öffnet eine Verbindung, sendet die Nachrichten in ihrer Reihenfolge und meldet das Ende der Verbindung:

```ts
interface Transport {
  connect(handlers: TransportHandlers): Promise<TransportConnection>;
}
interface TransportHandlers {
  onMessage(message: ServerMessage): void;
  onClose(reason: TransportCloseReason): void;
}
interface TransportConnection {
  send(message: ClientMessage): Promise<void>;
  close(): Promise<void>;
}
```

- Wenn die Verbindung nicht geöffnet werden kann, lehnen Sie `connect` mit einem `TransportError` ab und rufen Sie keinen Handler auf.
- Rufen Sie `onClose` für eine geöffnete Verbindung genau einmal auf. Leiten Sie danach keine Nachrichten mehr weiter.
- Lehnen Sie `send` ab, wenn die Verbindung geschlossen ist.

| `TransportCloseReason` | Verwenden, wenn                                                    | Anzeige in `AgentSetup`   |
| ---------------------- | ------------------------------------------------------------------ | ------------------------- |
| `CommandNotFound`      | Die ausführbare Datei von `byoa` fehlt.                            | **BYOA is not installed** |
| `StartFailed`          | `byoa` wurde nicht gestartet.                                      | **BYOA stopped**          |
| `UnexpectedExit`       | Die Verbindung wurde beendet, ohne dass Sie sie geschlossen haben. | **BYOA stopped**          |
| `Closed`               | Ihr Code hat `close` aufgerufen.                                   | Keine Anzeige             |

### Beispiel für Node.js

Installieren Sie die Pakete. Die Version von `@bufbuild/protobuf` muss mit der in den BYOA-Paketen verwendeten Version übereinstimmen:

```sh
npm install --save-exact @delino/byoa-protocol@0.1.7 @bufbuild/protobuf@2.16.0
```

Diese Datei namens `transport.ts` startet `byoa` als Kindprozess:

```ts
import { spawn } from "node:child_process";
import { fromJsonString, toJsonString } from "@bufbuild/protobuf";
import {
  type Transport,
  TransportCloseReason,
  TransportError,
} from "@delino/byoa-protocol/transport";
import {
  ClientMessageSchema,
  ServerMessageSchema,
} from "@delino/byoa-protocol/v1/wire_pb";

export function createStdioTransport(
  command: string,
  allowedDirectories: string[],
): Transport {
  return {
    async connect(handlers) {
      const child = spawn(
        command,
        [
          "serve",
          "--stdio",
          ...allowedDirectories.flatMap((path) => ["--allow-dir", path]),
        ],
        { stdio: ["pipe", "pipe", "ignore"] },
      );
      await new Promise<void>((resolve, reject) => {
        child.once("spawn", resolve);
        child.once("error", (cause: NodeJS.ErrnoException) => {
          const reason =
            cause.code === "ENOENT"
              ? TransportCloseReason.CommandNotFound
              : TransportCloseReason.StartFailed;
          reject(new TransportError(reason, { cause }));
        });
      });

      let closed = false;
      const finish = (reason: TransportCloseReason) => {
        if (closed) return;
        closed = true;
        handlers.onClose(reason);
      };
      let rest = "";
      child.stdout.setEncoding("utf8");
      child.stdout.on("data", (text: string) => {
        const lines = (rest + text).split("\n");
        rest = lines.pop() ?? "";
        for (const line of lines) {
          if (closed) return;
          handlers.onMessage(
            fromJsonString(ServerMessageSchema, line, {
              ignoreUnknownFields: true,
            }),
          );
        }
      });
      // A write to an ended process fails. The event "close" reports the end.
      child.stdin.on("error", () => {});
      child.once("close", () => finish(TransportCloseReason.UnexpectedExit));

      return {
        async send(message) {
          if (closed) throw new TransportError(TransportCloseReason.Closed);
          child.stdin.write(`${toJsonString(ClientMessageSchema, message)}\n`);
        },
        async close() {
          finish(TransportCloseReason.Closed);
          child.stdin.end();
        },
      };
    },
  };
}
```

Dieses Programm verwendet den Transport ohne React. Es gibt die Antwort von Codex aus und lehnt jede Berechtigungsanfrage ab:

```ts
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Agent } from "@delino/byoa-protocol/v1/agent_pb";
import {
  PermissionMode,
  PermissionOptionKind,
} from "@delino/byoa-protocol/v1/run_pb";
import { ClientMessageSchema, ErrorCode } from "@delino/byoa-protocol/v1/wire_pb";
import { createStdioTransport } from "./transport.ts";

type Request = MessageInitShape<typeof ClientMessageSchema>["request"];

const directory = process.cwd();
let next = 1;
const send = (request: Request) =>
  connection.send(create(ClientMessageSchema, { id: String(next++), request }));

const connection = await createStdioTransport("byoa", [directory]).connect({
  onClose: (reason) => console.error(`connection: ${reason}`),
  onMessage: ({ requestId, message }) => {
    if (message.case === "error") {
      console.error(ErrorCode[message.value.code], message.value.message);
      void connection.close();
    } else if (message.case === "run") {
      void connection.close();
    } else if (message.case === "runEvent") {
      const { event } = message.value;
      if (event.case === "messageChunk") {
        process.stdout.write(event.value.text);
      } else if (event.case === "permissionRequest") {
        const option = event.value.options.find(
          ({ kind }) => kind === PermissionOptionKind.REJECT_ONCE,
        );
        void send({
          case: "answerPermission",
          value: {
            runId: requestId,
            permissionRequestId: event.value.permissionRequestId,
            optionId: option?.optionId,
          },
        });
      }
    }
  },
});

await send({
  case: "hello",
  value: { protocolVersion: { major: 1, minor: 0 }, clientName: "example" },
});
await send({
  case: "startRun",
  value: {
    agent: Agent.CODEX,
    prompt: "Explain this repository",
    workingDirectory: directory,
    permissionMode: PermissionMode.ASK,
  },
});
```

Speichern Sie das Programm als `run.ts` und starten Sie es mit `node run.ts` unter Node.js 24 oder höher.

Führen Sie diesen Code in einer Anwendung mit Weboberfläche, etwa Electron, im Hauptprozess aus. Die Webinhalte dürfen weder den Befehl noch die Verzeichnisse festlegen.

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/byoa/security) beschreibt die Grenze zwischen Ihrem Code und den Webinhalten.
- [Fehlerbehebung](/de/guide/byoa/troubleshooting) listet die Fehlercodes auf.
