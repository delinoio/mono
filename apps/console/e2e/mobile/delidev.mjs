// SPDX-License-Identifier: Apache-2.0
export const isTauri = () => true;
export class Channel {}

const session = {
  sessionId: "review",
  label: "Review tests",
  state: "SESSION_STATE_WAITING_FOR_INPUT",
};
const replies = {
  ListOrganizations: {
    organizations: [{ organizationId: "org", name: "Acme Robotics" }],
  },
  ListSessions: { sessions: [session] },
  GetSession: { session },
  ListSessionEvents: {
    events: [
      {
        sequence: "1",
        agentMessageChunk: { content: { text: "Ready to review." } },
      },
    ],
  },
  ListRunnerProfiles: {
    profiles: [
      {
        runnerProfileId: "qa",
        name: "Builder",
        selectable: true,
        allowed: true,
      },
    ],
  },
  ListRequests: {
    requests: [
      { requestId: "build", state: "REQUEST_STATE_QUEUED", startAttempts: 1 },
    ],
  },
  ListDevices: {
    devices: [
      {
        name: "Builder",
        deviceId: "device",
        hostOs: "HOST_OS_MACOS",
        state: "DEVICE_STATE_ONLINE",
      },
    ],
  },
  ListSandboxes: {
    sandboxes: [
      { sandboxId: "box", state: "SANDBOX_STATE_PAUSED", deviceId: "device" },
    ],
  },
};

export async function invoke(command, { path, body } = {}) {
  switch (command) {
    case "app_info":
      return {
        version: "0.0.1",
        runtime: "wry",
        platform: "mobile",
        os: import.meta.env.platform,
      };
    case "telemetry_read":
      return { answered: true, analytics: false, errorReports: false };
    case "telemetry_record":
    case "telemetry_report":
    case "sand_console":
      return null;
    case "sand_status":
      return { configured: true, session: "alice" };
    case "sand_rpc": {
      const method = path.split("/").at(-1);
      if (
        method === "ListSessionEvents" &&
        BigInt(body?.afterSequence ?? 0) >= 1n
      )
        return { status: 200, body: JSON.stringify({ events: [] }) };
      if (Object.hasOwn(replies, method))
        return { status: 200, body: JSON.stringify(replies[method]) };
      break;
    }
  }
  throw new Error(`Unsupported QA command: ${path ?? command}`);
}
