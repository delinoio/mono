# Protocole et transports

`byoa serve --stdio` communique avec une application via l’entrée et la sortie standard. Utilisez directement le protocole si vous n’utilisez pas Tauri, par exemple dans Electron, dans une extension d’éditeur ou dans un programme écrit dans un autre langage.

La version du protocole est `1.1`. `byoa` 0.2.6 et les versions antérieures utilisent `1.0`. Le nom du paquet des messages est `delino.byoa.v1`. Les [définitions des messages](https://github.com/delinoio/mono/tree/byoa%400.3.2/protos/delino/byoa/v1) sont des fichiers Protocol Buffers.

## Démarrer le serveur

```sh
byoa serve --stdio --allow-dir /home/user/project
```

- `--allow-dir` autorise les exécutions dans un répertoire et ses sous-répertoires. Le chemin doit être absolu et le répertoire doit exister. Répétez l’option pour autoriser d’autres répertoires. Sans cette option, aucune exécution ne peut démarrer.
- `--allow-auto-approve` autorise les exécutions avec approbation automatique.
- `--allow-codex-persistent-rules` propose des options d’approbation permanente des préfixes de commandes Codex.
- `--agent-path <agent>=<path>` sélectionne l’exécutable d’un agent.

Ces arguments définissent la politique. Aucun message ne peut les modifier. Ne laissez jamais du code non fiable les choisir.

`byoa` écrit uniquement des messages sur la sortie standard. Il écrit ses journaux sur la sortie d’erreur standard, à raison d’un objet JSON par ligne. Lisez la sortie d’erreur standard ou redirigez-la vers le périphérique nul pour éviter qu’elle ne se remplisse.

## Format des messages

- Chaque message est un objet JSON en UTF-8 sur une seule ligne qui se termine par un saut de ligne. Vous écrivez un `ClientMessage` et `byoa` écrit un `ServerMessage`.
- Le JSON respecte le format JSON standard de Protocol Buffers : noms de champs en lowerCamelCase, valeurs d’énumération sous leur nom complet et horodatages sous forme de chaînes RFC 3339.
- Les champs dont la valeur est vide ou égale à zéro sont omis. Les espaces dans le JSON peuvent varier, utilisez donc un analyseur JSON.
- Une ligne ne peut pas dépasser 4 Mio. Si une ligne est plus longue, `byoa` répond par `ERROR_CODE_INVALID_REQUEST`.
- Ignorez les champs, les valeurs d’énumération et les messages que vous ne connaissez pas. Une version mineure ultérieure peut en ajouter.

## Requêtes

Chaque requête possède un `id` que vous choisissez. Il est unique pour la connexion et ne dépasse pas 128 octets. Chaque réponse reprend cette valeur dans `requestId`. Les requêtes peuvent s’exécuter simultanément et leurs réponses peuvent s’entrelacer.

Chaque requête reçoit exactement un message final : sa réponse ou `error`. Seules les requêtes `login` et `startRun` reçoivent des messages de progression avant le message final.

| Requête            | Champs                                                                        | Progression     | Message final      |
| ------------------ | ----------------------------------------------------------------------------- | --------------- | ------------------ |
| `hello`            | `protocolVersion` (`major`, `minor`), `clientName`, `clientVersion`           | Aucune          | `hello`            |
| `listAgents`       | Aucun                                                                         | Aucune          | `listAgents`       |
| `login`            | `agent`, `method`                                                             | `loginProgress` | `login`            |
| `logout`           | `agent`                                                                       | Aucune          | `logout`           |
| `startRun`         | `agent`, `prompt`, `workingDirectory`, `permissionMode`, `sessionId`, `model` | `runEvent`      | `run`              |
| `answerPermission` | `runId`, `permissionRequestId`, `optionId`                                    | Aucune          | `answerPermission` |
| `cancel`           | `targetId`                                                                    | Aucune          | `cancel`           |

- `hello` doit être la première requête. `byoa` rejette toute requête qui la précède.
- `runId` et `targetId` correspondent à l’`id` de la requête `startRun` ou `login`.
- Après une requête `cancel`, la requête ciblée se termine par `ERROR_CODE_CANCELLED`, sauf si elle s’est terminée avant l’annulation.
- `requestId` n’est absent d’une erreur que si `byoa` n’a pas pu utiliser l’identifiant de votre ligne.

## Exemple

Ces lignes démarrent une exécution et autorisent une commande. `>` indique une ligne que vous écrivez et `<` une ligne écrite par `byoa` :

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

## État des agents {#agent-status}

`listAgents` renvoie une entrée dans `agents` pour chaque agent pris en charge, même s’il n’est pas installé :

| Champ            | Valeurs                                                                                                           |
| ---------------- | ----------------------------------------------------------------------------------------------------------------- |
| `agent`          | `AGENT_CODEX`, `AGENT_CLAUDE_CODE`, `AGENT_GROK`, `AGENT_ANTIGRAVITY`, `AGENT_OPENCODE`                           |
| `installState`   | `INSTALL_STATE_NOT_INSTALLED`, `INSTALL_STATE_INCOMPATIBLE`, `INSTALL_STATE_INSTALLED`                            |
| `version`        | La version installée. Champ omis si elle est inconnue.                                                            |
| `minimumVersion` | La plus ancienne version prise en charge par `byoa`.                                                              |
| `loginState`     | `LOGIN_STATE_LOGGED_OUT`, `LOGIN_STATE_LOGGED_IN`, `LOGIN_STATE_UNKNOWN`                                          |
| `account`        | `kind` (`ACCOUNT_KIND_SUBSCRIPTION`, `ACCOUNT_KIND_API_KEY` ou `ACCOUNT_KIND_OTHER`), `displayName` et `planName` |
| `loginMethods`   | `LOGIN_METHOD_BROWSER`, `LOGIN_METHOD_DEVICE_CODE`. Champ omis si l’utilisateur se connecte via l’agent lui-même. |
| `capabilities`   | `AGENT_CAPABILITY_PERMISSION_REQUESTS`, `AGENT_CAPABILITY_RESUME_SESSION`, `AGENT_CAPABILITY_LOGOUT`              |

Un agent est prêt lorsqu’il est installé et connecté. `byoa` n’envoie aucun message en cas de changement d’état. Interrogez-le à nouveau après une action de l’utilisateur.

Un message `loginProgress` contient l’une des étapes suivantes. Chaque nouvelle étape remplace la précédente :

- `browser` avec `url` et `openedByAgent`. Ouvrez la page, sauf si l’agent l’a déjà ouverte.
- `deviceCode` avec `verificationUrl`, `userCode` et, si l’agent le fournit, `expireTime`.

## Événements d’exécution

Chaque `runEvent` contient un numéro `sequence`, qui commence à 1 et progresse sans interruption, un horodatage `time` et l’un des événements suivants :

| Événement            | Contenu                                                                                                  |
| -------------------- | -------------------------------------------------------------------------------------------------------- |
| `started`            | `sessionId` et `model`. Premier événement d’une exécution dont la requête est parvenue à l’agent.        |
| `messageChunk`       | `textId` et `text`. Concaténez les fragments qui ont le même `textId`.                                   |
| `reasoningChunk`     | `textId` et `text` du raisonnement.                                                                      |
| `toolCall`           | État actuel complet d’un appel d’outil. Il remplace l’état précédent ayant le même `toolCallId`.         |
| `permissionRequest`  | `permissionRequestId`, `toolCall`, `reason` et `options`. Envoyez `answerPermission` avec un `optionId`. |
| `permissionResolved` | La demande est close. `optionId` est omis si elle a été close sans réponse.                              |

Un événement `toolCall` contient `toolCallId`, `title`, `kind`, `status`, `command`, `paths`, `diffs` (`path` et `unifiedDiff`), `output` et `truncated`.

Depuis le protocole `1.1`, un `toolCall` de type `TOOL_KIND_EXECUTE` peut aussi contenir `workingDirectory` et `workingDirectoryOutsideRun`. Les pilotes de Grok Build, d’Antigravity CLI et d’OpenCode les renseignent lorsque l’agent signale un emplacement. `workingDirectoryOutsideRun` vaut `true` lorsque le répertoire est situé hors du répertoire d’exécution ou que `byoa` ne peut pas le résoudre.

- `kind` : `TOOL_KIND_READ`, `TOOL_KIND_EDIT`, `TOOL_KIND_SEARCH`, `TOOL_KIND_EXECUTE`, `TOOL_KIND_FETCH` ou `TOOL_KIND_OTHER`
- `status` : `TOOL_CALL_STATUS_PENDING`, `TOOL_CALL_STATUS_IN_PROGRESS`, `TOOL_CALL_STATUS_COMPLETED` ou `TOOL_CALL_STATUS_FAILED`

`permissionMode` doit avoir pour valeur `PERMISSION_MODE_ASK` ou `PERMISSION_MODE_AUTO_APPROVE`. Il n’y a pas de valeur par défaut.

Le champ `outcome` du message final `run` vaut `RUN_OUTCOME_COMPLETED`, `RUN_OUTCOME_REFUSED`, `RUN_OUTCOME_LIMIT_REACHED` ou `RUN_OUTCOME_REJECTED`. Une exécution qui échoue ou qui est annulée se termine par `error`. Ce message contient un `code`, un `message` destiné aux développeurs et, si l’agent le fournit, un `retryTime`. Consultez [tous les codes d’erreur](/fr/guide/byoa/troubleshooting#error-codes).

## Processus des agents

- Codex, Grok, Antigravity et OpenCode disposent chacun d’un processus pour toutes les sessions d’une connexion. OpenCode dispose d’un second processus pour l’approbation automatique. Claude Code dispose d’un processus par exécution.
- `byoa` arrête tout processus resté inactif pendant 5 minutes. L’exécution suivante le redémarre.
- Lorsqu’un processus se termine de manière inattendue, ses autres exécutions et opérations de connexion en cours se terminent par `ERROR_CODE_AGENT_FAILED`.
- `listAgents` redémarre un processus d’agent inactif pour qu’il détecte une connexion ou une déconnexion effectuée depuis un autre programme.

## Fermer la connexion

Fermez l’entrée standard. `byoa` annule alors les exécutions et les opérations de connexion, arrête les agents et se termine en 25 secondes au maximum. Cela se produit également si votre application plante.

Continuez à lire la sortie standard tant que la connexion est ouverte. Si vous ne la lisez pas et que vous envoyez de nombreuses requêtes, `byoa` s’arrête au bout de 30 secondes.

## Écrire un transport

`@delino/byoa-react` fonctionne avec tout objet qui implémente `Transport`. Un transport ouvre une connexion, envoie les messages dans l’ordre et signale la fin de la connexion :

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

- Si la connexion ne peut pas s’ouvrir, rejetez la promesse de `connect` avec une erreur `TransportError` et n’appelez aucun gestionnaire.
- Appelez `onClose` exactement une fois pour chaque connexion ouverte. Ne transmettez plus aucun message après cet appel.
- Rejetez la promesse de `send` lorsque la connexion est fermée.

| `TransportCloseReason` | Quand l’utiliser                                     | Affichage dans `AgentSetup` |
| ---------------------- | ---------------------------------------------------- | --------------------------- |
| `CommandNotFound`      | L’exécutable `byoa` est introuvable.                 | **BYOA is not installed**   |
| `StartFailed`          | `byoa` n’a pas démarré.                              | **BYOA stopped**            |
| `UnexpectedExit`       | La connexion a pris fin sans que vous l’ayez fermée. | **BYOA stopped**            |
| `Closed`               | Votre code a appelé `close`.                         | Rien                        |

### Exemple pour Node.js

Installez les paquets. La version de `@bufbuild/protobuf` doit être identique à celle utilisée dans les paquets BYOA :

```sh
npm install --save-exact @delino/byoa-protocol@0.1.7 @bufbuild/protobuf@2.16.0
```

Ce fichier, `transport.ts`, démarre `byoa` en tant que processus enfant :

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

Ce programme utilise le transport sans React. Il affiche la réponse de Codex et refuse chaque demande d’autorisation :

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

Enregistrez-le sous le nom `run.ts`, puis lancez-le avec `node run.ts` dans Node.js 24 ou une version ultérieure.

Dans une application dotée d’une interface web, comme Electron, conservez ce code dans le processus principal. Le contenu web ne doit pas choisir la commande ni les répertoires.

## Étapes suivantes

- [Sécurité et données](/fr/guide/byoa/security) décrit la frontière entre votre code et le contenu web.
- [Dépannage](/fr/guide/byoa/troubleshooting) répertorie les codes d’erreur.
