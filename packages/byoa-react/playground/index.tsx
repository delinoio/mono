// SPDX-License-Identifier: Apache-2.0
import { TransportCloseReason } from "@delino/byoa-protocol/transport";
import { Agent } from "@delino/byoa-protocol/v1/agent_pb";
import {
  PermissionOptionKind,
  RunOutcome,
  ToolCallStatus,
  ToolKind,
} from "@delino/byoa-protocol/v1/run_pb";
import {
  type ClientMessage,
  ErrorCode,
} from "@delino/byoa-protocol/v1/wire_pb";
import { useState } from "react";
import { createRoot } from "react-dom/client";
import { AgentSetup, ByoaProvider, RunView, useRun } from "../src/index.ts";
import "../src/styles.css";
import {
  FakeByoa,
  loggedOutAgent,
  readyAgent,
} from "../src/testing/fake-byoa.ts";
import "./playground.css";

const pause = (time: number) =>
  new Promise((resolve) => setTimeout(resolve, time));

/** Answers the requests like a real `byoa`. */
async function respond({ id, request }: ClientMessage, byoa: FakeByoa) {
  switch (request.case) {
    case "login":
      await pause(400);
      byoa.answer(id, {
        case: "loginProgress",
        value: {
          step: {
            case: "deviceCode",
            value: {
              verificationUrl: "https://example.com/device",
              userCode: "WXYZ-1234",
            },
          },
        },
      });
      await pause(8000);
      byoa.answer(id, {
        case: "login",
        value: { status: readyAgent(request.value.agent) },
      });
      break;
    case "logout":
      await pause(400);
      byoa.answer(id, {
        case: "logout",
        value: { status: loggedOutAgent(request.value.agent) },
      });
      break;
    case "startRun":
      await exampleRun(id, request.value.prompt, byoa);
      break;
    case "answerPermission":
      await finishExample(request.value.runId, request.value.optionId, byoa);
      break;
  }
}

async function exampleRun(id: string, prompt: string, byoa: FakeByoa) {
  byoa.event(id, {
    case: "started",
    value: { sessionId: "example", model: "example-model" },
  });
  await pause(300);
  if (prompt === "limit") {
    byoa.fail(id, ErrorCode.USAGE_LIMIT_REACHED, new Date(Date.now() + 3.6e6));
    return;
  }
  byoa.event(id, {
    case: "reasoningChunk",
    value: { textId: "r", text: "The parser ignores the zone argument." },
  });
  for (const text of [
    "The date test fails because the parser ",
    "drops the time zone. I will fix the parser and run the tests.",
  ]) {
    byoa.event(id, { case: "messageChunk", value: { textId: "1", text } });
    await pause(200);
  }
  byoa.event(id, {
    case: "toolCall",
    value: {
      toolCallId: "edit",
      title: "Edit",
      kind: ToolKind.EDIT,
      status: ToolCallStatus.COMPLETED,
      paths: ["/work/src/date.ts"],
      diffs: [
        {
          path: "/work/src/date.ts",
          unifiedDiff:
            "@@ -12,3 +12,3 @@\n export function parse(value: string, zone: string) {\n-  return new Date(value);\n+  return parseWithZone(value, zone);\n }\n",
        },
      ],
    },
  });
  await pause(200);
  byoa.event(id, {
    case: "permissionRequest",
    value: {
      permissionRequestId: "1",
      toolCall: {
        toolCallId: "test",
        kind: ToolKind.EXECUTE,
        command: "pnpm test src/date.test.ts",
      },
      reason:
        "Requested access: write /data/test cache\n\nRun the date parser tests.",
      options: [
        {
          optionId: "once",
          label: "Allow once",
          kind: PermissionOptionKind.ALLOW_ONCE,
        },
        {
          optionId: "always",
          label: "Always allow in this session",
          kind: PermissionOptionKind.ALLOW_ALWAYS,
        },
        {
          optionId: "reject",
          label: "Reject and stop",
          kind: PermissionOptionKind.REJECT_ONCE,
        },
      ],
    },
  });
}

async function finishExample(id: string, optionId: string, byoa: FakeByoa) {
  if (optionId === "reject") {
    byoa.answer(id, { case: "run", value: { outcome: RunOutcome.REJECTED } });
    return;
  }
  const call = {
    toolCallId: "test",
    title: "",
    kind: ToolKind.EXECUTE,
    command: "pnpm test src/date.test.ts",
  };
  byoa.event(id, {
    case: "toolCall",
    value: { ...call, status: ToolCallStatus.IN_PROGRESS },
  });
  await pause(800);
  byoa.event(id, {
    case: "toolCall",
    value: {
      ...call,
      status: ToolCallStatus.COMPLETED,
      output: "✓ keeps the time zone (3 ms)\nTests  12 passed",
    },
  });
  byoa.event(id, {
    case: "messageChunk",
    value: {
      textId: "2",
      text: "The parser now keeps the time zone, and all 12 tests pass.",
    },
  });
  byoa.answer(id, { case: "run", value: { outcome: RunOutcome.COMPLETED } });
}

function createByoa(failure?: TransportCloseReason) {
  const byoa = new FakeByoa();
  byoa.failure = failure;
  byoa.onRequest = (message) => void respond(message, byoa);
  return byoa;
}

const working = createByoa();
const missing = createByoa(TransportCloseReason.CommandNotFound);

function RunExample() {
  const run = useRun();
  const start = (prompt: string) =>
    run.start({ agent: Agent.CODEX, prompt, workingDirectory: "/work" });
  return (
    <>
      <div className="controls">
        <button type="button" onClick={() => start("fix")}>
          Run
        </button>
        <button type="button" onClick={() => start("limit")}>
          Run without usage left
        </button>
      </div>
      <RunView run={run} />
    </>
  );
}

function Playground() {
  const [agent, setAgent] = useState<Agent>(Agent.CODEX);
  return (
    <main>
      <ByoaProvider transport={working}>
        <AgentSetup value={agent} onValueChange={setAgent} />
        <div>
          <RunExample />
        </div>
      </ByoaProvider>
      <ByoaProvider transport={missing} installCommand="install byoa">
        <AgentSetup />
      </ByoaProvider>
    </main>
  );
}

const root = document.getElementById("root");
if (root) createRoot(root).render(<Playground />);
