// SPDX-License-Identifier: Apache-2.0
export const isTauri = () => true;
export class Channel {}

const memory = {
  memoryId: "plan",
  title: "Launch plan",
  original: "Review the mobile release on Friday.",
};
const briefing = {
  briefingId: "launch",
  taskId: "review",
  text: "The release checklist is ready.",
  memoryIds: [memory.memoryId],
};
const home = {
  userId: "alice",
  settings: {
    dailyModelTurns: 50,
    dailyResearchTurns: 2,
    maxConcurrent: 2,
    timeZone: "UTC",
  },
  messages: [
    {
      messageId: "welcome",
      role: "ROLE_LINO",
      text: "Welcome back, Alice.",
      memoryIds: [memory.memoryId],
    },
  ],
  tasks: [
    {
      taskId: "review",
      condition: "Check the release checklist every Friday",
      status: "TASK_STATUS_ACTIVE",
    },
  ],
  briefings: [briefing],
};

export async function invoke(command, { procedure, message } = {}) {
  if (command === "lino_status")
    return {
      configured: true,
      sessionId: "alice",
      platform: import.meta.env.platform,
    };
  if (command === "lino_share") return null;
  if (command === "lino_rpc") {
    switch (procedure.split("/").at(-1)) {
      case "GetHome":
        return home;
      case "ListMemories":
        return {
          memories: [memory].filter((item) =>
            item.title
              .toLowerCase()
              .includes((message.query ?? "").toLowerCase()),
          ),
        };
      case "GetMemory":
        return { memory };
      case "MarkRead":
        briefing.read = true;
        return {};
      case "SendMessage": {
        const sent = {
          messageId: message.requestId,
          role: "ROLE_USER",
          text: message.text,
        };
        home.messages.push(sent);
        return { message: sent };
      }
    }
  }
  throw new Error(`Unsupported QA command: ${procedure ?? command}`);
}
