// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  GetHomeResponseSchema,
  LinoService,
  RateLimitDetailSchema,
} from "@delino/lino-protos/v1/lino_pb";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import {
  cleanup,
  configure,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { StrictMode } from "react";
import source from "../i18n/messages/en.json";
import { App, notifyUrgent } from "./App.tsx";
import { linkOnly, sharedLink } from "./Chat.tsx";
import { Computer } from "./Computer.tsx";
import { I18nProvider } from "./i18n.ts";
import { linoTransport, uuidV7 } from "./ipc.ts";
import type { useOnboarding } from "./onboarding/index.ts";
import {
  initialState,
  type DeviceStatus,
  type Limits,
  type SetupState,
} from "./onboarding/types.ts";
import { httpsUrl } from "./shared.tsx";

configure({ asyncUtilTimeout: 5000 });
beforeEach(() => {
  Object.assign(globalThis, { isTauri: true });
  localStorage.clear();
});
afterEach(async () => {
  cleanup();
  await Promise.resolve();
  clearMocks();
  Reflect.deleteProperty(globalThis, "isTauri");
});

type Call = {
  sessionId: string;
  procedure: string;
  message: Record<string, unknown>;
};
const home = {
  userId: "owner",
  settings: {
    dailyModelTurns: 50,
    dailyResearchTurns: 2,
    maxConcurrent: 2,
    timeZone: "UTC",
  },
  execution: { organizationId: "workspace" },
};

const resourceExhausted = { code: "resource_exhausted" };
const rateLimited = {
  ...resourceExhausted,
  details: [{ type: RateLimitDetailSchema.typeName, value: "" }],
};
const limitCases = [
  { error: rateLimited, message: source["common.rateLimited"] },
  { error: resourceExhausted, message: source["common.failed"] },
];

function mount(
  rpc: (name: string, message: Call["message"]) => unknown,
  cmd?: (name: string, args: unknown) => unknown,
  platform = "macos",
) {
  mockIPC(
    (name, args) => {
      if (name === "lino_status")
        return { configured: true, sessionId: "session", platform };
      if (name !== "lino_rpc") return cmd?.(name, args);
      const { sessionId, procedure, message } = args as Call;
      expect(sessionId).toBe("session");
      expect(procedure.startsWith("/delino.")).toBe(true);
      return rpc(procedure.slice(procedure.lastIndexOf("/") + 1), message);
    },
    { shouldMockEvents: true },
  );
  render(
    <StrictMode>
      <I18nProvider initial={{ lang: "en", messages: source }}>
        <App />
      </I18nProvider>
    </StrictMode>,
  );
}

test.each(["ios", "android", "linux"])(
  "%s opens chat without computer setup",
  async (platform) => {
    const calls: string[] = [];
    mount(
      (name) => {
        calls.push(name);
        return {
          ...home,
          execution: undefined,
          briefings: [{ briefingId: "urgent", urgent: true }],
        };
      },
      (name) => {
        calls.push(name);
        return null;
      },
      platform,
    );
    await screen.findByRole("heading", { name: "Chat" });
    expect(screen.queryByText("My computer")).toBeNull();
    expect(screen.queryByText(source["chat.setup"])).toBeNull();
    if (platform === "linux") {
      await waitFor(() => expect(calls).toContain("lino_notify"));
      expect(document.querySelector(".lino-mobile")).toBeNull();
    }
    expect(new Set(calls)).toEqual(
      new Set([
        "GetHome",
        ...(platform === "ios" ? ["lino_share"] : []),
        ...(platform === "linux" ? ["lino_notify"] : []),
      ]),
    );
  },
);

test("mobile sign-in returns from the browser without a verification code", async () => {
  const pending = Promise.withResolvers<string>();
  mockIPC(
    (name, args) => {
      if (name === "lino_status")
        return { configured: true, sessionId: null, platform: "android" };
      if (name === "lino_sign_in") return pending.promise;
      if (name === "lino_rpc" && (args as Call).sessionId === "returned")
        return home;
    },
    { shouldMockEvents: true },
  );
  render(
    <I18nProvider initial={{ lang: "en", messages: source }}>
      <App />
    </I18nProvider>,
  );
  fireEvent.click(await screen.findByText(source["auth.signIn"]));
  await screen.findByText(source["auth.continueInBrowser"]);
  pending.resolve("returned");
  await screen.findByRole("button", { name: source["nav.settings"] });
});

test("failed mobile sign-out offers a storage retry before another sign-in", async () => {
  mount(
    () => home,
    (name) => {
      if (name === "lino_sign_out") throw "unavailable";
    },
    "android",
  );
  fireEvent.click(
    await screen.findByRole("button", { name: source["nav.settings"] }),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: source["auth.signOut"] }),
  );
  await screen.findByText(source["common.failed"]);
  await screen.findByRole("button", { name: source["common.retry"] });
  expect(
    screen.queryByRole("button", { name: source["auth.signIn"] }),
  ).toBeNull();
});

test.each(limitCases)(
  "iOS share reviews the draft and retries after $message",
  async ({ error, message }) => {
    let pending = true;
    const actions: unknown[] = [];
    mount(
      (name) => {
        expect(name).toBe("GetHome");
        return home;
      },
      (name, args) => {
        if (name === "lino_share")
          return pending
            ? {
                id: "draft",
                items: ["note", "https://example.org/", "photo.png"],
              }
            : null;
        actions.push(args);
        if (actions.length === 1) throw error;
        pending = false;
      },
      "ios",
    );
    await screen.findByText("Save shared items to owner?");
    expect(screen.getByText("photo.png")).toBeTruthy();
    expect(
      screen.queryByRole("link", { name: "https://example.org/" }),
    ).toBeNull();
    expect(actions).toEqual([]);
    const save = within(screen.getByText("note").closest("section")!).getByText(
      source["chat.save"],
    );
    fireEvent.click(save);
    await screen.findByText(message);
    expect(screen.getByText("photo.png")).toBeTruthy();
    expect(actions).toHaveLength(1);
    fireEvent.click(save);
    await screen.findByText(source["chat.saved"]);
    expect(actions).toEqual(
      Array(2).fill({
        sessionId: "session",
        account: "owner",
        id: "draft",
        save: true,
      }),
    );
  },
);

test.each(limitCases)(
  "sending a message preserves the draft and request ID after $message",
  async ({ error, message }) => {
    const sent: Call["message"][] = [];
    mount((method, request) => {
      if (method === "GetHome") return home;
      expect(method).toBe("SendMessage");
      sent.push(request);
      if (sent.length === 1) throw error;
      return {};
    });
    fireEvent.click(
      await screen.findByRole("button", { name: source["nav.chat"] }),
    );
    const input = await screen.findByLabelText(source["chat.prompt"]);
    fireEvent.input(input, { target: { value: "Find a route" } });
    const send = screen.getByRole("button", { name: source["chat.send"] });
    fireEvent.click(send);
    await screen.findByText(message);
    expect(screen.getByDisplayValue("Find a route")).toBeTruthy();
    expect(sent).toHaveLength(1);
    fireEvent.click(send);
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[0].requestId).toBeTruthy();
    expect(sent[1]).toEqual(sent[0]);
  },
);

test.each(limitCases)(
  "opening an original offers a manual retry after $message",
  async ({ error, message }) => {
    let reads = 0;
    const memory = {
      memoryId: "one",
      title: "Test original",
      original: "Receipt",
    };
    mount((method) => {
      if (method === "GetHome") return home;
      if (method === "ListMemories") return { memories: [memory] };
      expect(method).toBe("GetMemory");
      if (++reads === 1) throw error;
      return { memory };
    });
    fireEvent.click(
      await screen.findByRole("button", { name: source["nav.memory"] }),
    );
    fireEvent.click(await screen.findByText(memory.title));
    await screen.findByText(message);
    expect(reads).toBe(1);
    fireEvent.click(
      screen.getByRole("button", { name: source["common.retry"] }),
    );
    await screen.findByText(memory.original);
    expect(reads).toBe(2);
  },
);

test.each(limitCases)(
  "refresh preserves stale results after $message",
  async ({ error }) => {
    let reads = 0;
    mount((method) => {
      expect(method).toBe("GetHome");
      if (++reads === 2) throw error;
      return home;
    });
    const refresh = await screen.findByRole("button", {
      name: source["common.refresh"],
    });
    const input = screen.getByLabelText(source["chat.prompt"]);
    fireEvent.input(input, { target: { value: "My draft" } });
    fireEvent.click(refresh);
    await screen.findByText(
      error === rateLimited
        ? source["common.rateLimited"]
        : source["common.stale"],
    );
    expect(screen.getByDisplayValue("My draft")).toBeTruthy();
    expect(reads).toBe(2);
    fireEvent.click(refresh);
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    expect(reads).toBe(3);
  },
);

test("iOS checks for new shares on return and confirms discard", async () => {
  let pending = false;
  const actions: unknown[] = [];
  mount(
    () => home,
    (name, args) => {
      if (name === "lino_share")
        return pending ? { id: "draft", items: ["note"] } : null;
      actions.push(args);
      pending = false;
    },
    "ios",
  );
  await screen.findByRole("heading", { name: "Chat" });
  pending = true;
  window.dispatchEvent(new Event("visibilitychange"));
  await screen.findByText("note");
  fireEvent.click(screen.getByText(source["common.delete"]));
  expect(actions).toEqual([]);
  fireEvent.click(
    within(screen.getByRole("dialog")).getByText(source["common.delete"]),
  );
  await waitFor(() => expect(screen.queryByText("note")).toBeNull());
  expect(actions).toEqual([
    { sessionId: "session", account: "owner", id: "draft", save: false },
  ]);
});

test("Connect JSON uses the native session and preserves typed errors", async () => {
  let sent: unknown;
  mockIPC((_name, args) => {
    sent = args;
    throw { code: "permission_denied", message: "denied" };
  });
  const api = createClient(LinoService, linoTransport("handle"));
  const result = await api
    .getMemory({ memoryId: "m" })
    .catch((e) => e as ConnectError);
  expect(result).toBeInstanceOf(ConnectError);
  expect((result as ConnectError).code).toEqual(Code.PermissionDenied);
  expect(sent).toEqual({
    sessionId: "handle",
    procedure: "/delino.lino.v1.LinoService/GetMemory",
    message: { memoryId: "m" },
  });
});

async function withoutNewWebKitBuiltIns(
  run: () => Promise<void>,
  hasAbortReason = true,
) {
  const properties: [object, string][] = [
    [Response, "json"],
    [AbortSignal.prototype, "throwIfAborted"],
    [Array.prototype, "at"],
    [Array.prototype, "toReversed"],
  ];
  if (!hasAbortReason) properties.push([AbortSignal.prototype, "reason"]);
  const descriptors = properties.map(([target, name]) =>
    Object.getOwnPropertyDescriptor(target, name),
  );
  try {
    for (const [target, name] of properties)
      Reflect.deleteProperty(target, name);
    await run();
  } finally {
    properties.forEach(([target, name], index) => {
      const descriptor = descriptors[index];
      if (descriptor) Object.defineProperty(target, name, descriptor);
    });
  }
}

test("iOS loads Chat, Tasks and Briefing without newer WebKit built-ins", async () => {
  await withoutNewWebKitBuiltIns(async () => {
    let sessionExpired = false;
    mount(
      (method) => {
        if (method === "GetMemory")
          throw { ...rateLimited, message: "Try again later" };
        if (sessionExpired) throw { code: "unauthenticated" };
        return {
          ...home,
          messages: [
            { messageId: "m1", text: "Chat first", role: "ROLE_USER" },
            { messageId: "m2", text: "Chat second", role: "ROLE_ASSISTANT" },
          ],
          tasks: [
            {
              taskId: "t1",
              condition: "Task first",
              history: [
                { event: "History first" },
                { event: "History second" },
              ],
            },
            { taskId: "t2", condition: "Task second" },
          ],
          briefings: [
            { briefingId: "b1", text: "Finding first" },
            { briefingId: "b-urgent", text: "Finding urgent", urgent: true },
            { briefingId: "b2", text: "Finding second" },
          ],
        };
      },
      () => null,
      "ios",
    );
    const chat = await screen.findByRole("log", { name: "Chat" });
    expect(
      within(chat)
        .getAllByText(/^Chat /)
        .map((node) => node.textContent),
    ).toEqual(["Chat first", "Chat second"]);

    fireEvent.click(screen.getByRole("button", { name: "Tasks" }));
    expect(
      screen
        .getAllByText(/^Task (first|second)$/)
        .map((node) => node.textContent),
    ).toEqual(["Task second", "Task first"]);
    expect(
      screen.getAllByText(/^History /).map((node) => node.textContent),
    ).toEqual(["History second", "History first"]);

    fireEvent.click(screen.getByRole("button", { name: /^Briefing/ }));
    expect(
      screen.getAllByText(/^Finding /).map((node) => node.textContent),
    ).toEqual(["Finding urgent", "Finding second", "Finding first"]);

    const api = createClient(LinoService, linoTransport("session"));
    const error = await api
      .getMemory({ memoryId: "missing" })
      .catch(ConnectError.from);
    expect(error).toBeInstanceOf(ConnectError);
    if (!(error instanceof ConnectError))
      throw new Error("Expected a Connect error");
    expect(error.code).toBe(Code.ResourceExhausted);
    expect(error.rawMessage).toBe("Try again later");
    expect(error.findDetails(RateLimitDetailSchema)).toHaveLength(1);

    sessionExpired = true;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await screen.findByText(source["auth.expired"]);
    expect(screen.queryByText("Finding urgent")).toBeNull();
  });
});

test.each([true, false])(
  "cancels native RPC without throwIfAborted (has reason: %s)",
  async (hasAbortReason) => {
    await withoutNewWebKitBuiltIns(async () => {
      const reply = Promise.withResolvers<unknown>();
      let calls = 0;
      mockIPC(() => {
        calls++;
        return reply.promise;
      });
      const api = createClient(LinoService, linoTransport("session"));
      const reason = new Error("Stop loading");
      const controller = new AbortController();
      const result = api
        .getHome({}, { signal: controller.signal })
        .catch(ConnectError.from);
      await waitFor(() => expect(calls).toBe(1));
      controller.abort(reason);
      reply.reject({ code: "unauthenticated" });
      const error = await result;
      expect(error).toMatchObject({ code: Code.Canceled });
      if (hasAbortReason) expect((error as ConnectError).cause).toBe(reason);
    }, hasAbortReason);
  },
);

test("request IDs are v7, link-only saves do not make executable links", () => {
  expect(uuidV7(1)).toMatch(
    /^00000000-0001-7[\da-f]{3}-[89ab][\da-f]{3}-[\da-f]{12}$/,
  );
  expect(linkOnly("https://example.com/one\n")).toBe(true);
  expect(linkOnly("please check https://example.com")).toBe(false);
  expect(httpsUrl("javascript:alert(1)")).toBeUndefined();
  expect(httpsUrl("https://someone:password@example.com/")).toBeUndefined();
  expect(httpsUrl("https://example.com")).toBe("https://example.com/");
  expect(sharedLink("#Kyoto\r\nhttps://example.com/onsen")).toEqual({
    title: "Kyoto",
    url: "https://example.com/onsen",
  });
  expect(
    sharedLink("https://example.com/one\nhttps://example.com/two"),
  ).toBeUndefined();
});

test("a link alone is saved without starting work and retries keep the request ID", async () => {
  const calls: Call["message"][] = [];
  mount((method, message) => {
    if (method === "GetHome") return home;
    calls.push({ method, ...message });
    if (calls.length === 1) throw { code: "unavailable" };
    return { memory: { memoryId: "saved", title: "Link" } };
  });
  fireEvent.click(await screen.findByRole("button", { name: "Chat" }));
  const input = await screen.findByLabelText(source["chat.prompt"]);
  fireEvent.input(input, { target: { value: "https://example.com/kyoto" } });
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByRole("alert");
  fireEvent.click(screen.getByRole("button", { name: "Save only" }));
  await screen.findByText(source["chat.saved"]);
  expect(calls).toHaveLength(2);
  expect(calls[0]).toMatchObject({
    method: "SaveMemory",
    url: "https://example.com/kyoto",
  });
  expect(calls[0].requestId).toBeTruthy();
  expect(calls[1]).toEqual(calls[0]);
});

test("Enter used to commit a WebKit IME composition does not submit the chat", async () => {
  const calls: string[] = [];
  mount((method) => {
    if (method === "GetHome") return home;
    calls.push(method);
    return {};
  });
  fireEvent.click(await screen.findByRole("button", { name: "Chat" }));
  const input = await screen.findByLabelText(source["chat.prompt"]);
  fireEvent.input(input, { target: { value: "日本語" } });

  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, {
    key: "Enter",
    keyCode: 13,
    isComposing: false,
  });

  expect(calls).toEqual([]);
  expect((input as HTMLTextAreaElement).value).toBe("日本語");

  fireEvent.compositionEnd(input);
  fireEvent.keyDown(input, { key: "Enter", keyCode: 229 });
  expect(calls).toEqual([]);

  fireEvent.keyDown(input, { key: "Enter", keyCode: 13 });
  await waitFor(() => expect(calls).toEqual(["SendMessage"]));
});

test("a dropped original is saved before a message and the same reference survives retry", async () => {
  const sent: Call["message"][] = [];
  mount((method, message) => {
    if (method === "GetHome") return home;
    sent.push({ method, ...message });
    if (method === "SaveMemory") return { memory: { memoryId: "memory-1" } };
    if (sent.length === 2) throw { code: "unavailable" };
    return {};
  });
  fireEvent.click(await screen.findByRole("button", { name: "Chat" }));
  const input = await screen.findByLabelText(source["chat.prompt"]);
  fireEvent.drop(input, {
    dataTransfer: {
      files: [new File(["abc"], "Tokyo.txt", { type: "text/plain" })],
    },
  });
  fireEvent.input(input, { target: { value: "Find a route" } });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await screen.findByRole("alert");
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await waitFor(() => expect(sent).toHaveLength(4));
  expect(sent[0]).toMatchObject({
    method: "SaveMemory",
    name: "Tokyo.txt",
    content: "YWJj",
  });
  expect(sent[1]).toMatchObject({
    method: "SendMessage",
    memoryIds: ["memory-1"],
    text: "Find a route",
  });
  expect(sent[2]).toEqual(sent[0]);
  expect(sent[3]).toEqual(sent[1]);
});

test("show failed checks separately and confirm stop without deleting memory", async () => {
  const actions: unknown[] = [];
  mount((method, message) => {
    if (method === "GetHome")
      return {
        ...home,
        tasks: [
          {
            taskId: "task",
            condition: "Price below 300",
            status: "TASK_STATUS_ACTIVE",
            blockedReason: "Computer offline",
            lastResult: "320",
            lastSuccess: "2026-03-01T12:00:00Z",
          },
        ],
      };
    actions.push([method, message]);
    return {};
  });
  fireEvent.click(await screen.findByRole("button", { name: "Tasks" }));
  expect(screen.getByText("Computer offline")).toBeTruthy();
  expect(screen.getByText("320")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Stop" }));
  const dialog = await screen.findByRole("dialog");
  expect(actions).toHaveLength(0);
  fireEvent.click(within(dialog).getByRole("button", { name: "Stop" }));
  await waitFor(() =>
    expect(actions).toEqual([
      ["UpdateTask", { taskId: "task", action: "TASK_ACTION_STOP" }],
    ]),
  );
});

test("older iOS webviews can cancel or confirm a task stop without showModal", async () => {
  const descriptor = Object.getOwnPropertyDescriptor(
    HTMLDialogElement.prototype,
    "showModal",
  )!;
  Reflect.deleteProperty(HTMLDialogElement.prototype, "showModal");
  try {
    const stops: unknown[] = [];
    mount(
      (method, message) => {
        if (method === "UpdateTask") {
          stops.push(message);
          return {};
        }
        return {
          ...home,
          tasks: [
            {
              taskId: "task",
              condition: "Watch prices",
              status: "TASK_STATUS_ACTIVE",
            },
          ],
        };
      },
      () => null,
      "ios",
    );
    fireEvent.click(await screen.findByRole("button", { name: "Tasks" }));
    const opener = screen.getByRole("button", { name: "Stop" });
    // A WebKit tap can open the dialog without focusing the button.
    expect(document.activeElement).not.toBe(opener);
    fireEvent.click(opener);
    fireEvent.click(
      within(screen.getByRole("dialog")).getByRole("button", {
        name: "Cancel",
      }),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(opener);
    expect(stops).toHaveLength(0);

    fireEvent.click(opener);
    const dialog = screen.getByRole("dialog");
    const cancel = within(dialog).getByRole("button", { name: "Cancel" });
    const stop = within(dialog).getByRole("button", { name: "Stop" });
    expect(document.activeElement).toBe(cancel);
    fireEvent.keyDown(cancel, { key: "Tab", shiftKey: true });
    expect(document.activeElement).toBe(stop);
    fireEvent.keyDown(stop, { key: "Tab" });
    expect(document.activeElement).toBe(cancel);
    fireEvent.keyDown(cancel, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(opener);
    expect(stops).toHaveLength(0);

    fireEvent.click(opener);
    fireEvent.click(
      within(screen.getByRole("dialog")).getByRole("button", { name: "Stop" }),
    );
    await waitFor(() =>
      expect(stops).toEqual([{ taskId: "task", action: "TASK_ACTION_STOP" }]),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
  } finally {
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", descriptor);
  }
});

test("urgent alerts contain no content and are deduplicated per account", async () => {
  const alerts: unknown[] = [];
  mockIPC((name, args) => {
    if (name === "lino_notify") alerts.push(args);
  });
  const data = create(GetHomeResponseSchema, {
    userId: "one",
    briefings: [
      { briefingId: "urgent", text: "private detail", urgent: true },
      { briefingId: "read", urgent: true, read: true },
      { briefingId: "routine" },
    ],
  });
  notifyUrgent(data, "Alert");
  notifyUrgent(data, "Alert");
  notifyUrgent({ ...data, userId: "two" }, "Alert");
  expect(alerts).toEqual([
    { title: "Lino", body: "Alert" },
    { title: "Lino", body: "Alert" },
  ]);
  await waitFor(() => expect(localStorage.length).toBe(2));
});

test("a refresh retries failed urgent alerts without repeating delivered ones", async () => {
  let attempts = 0;
  let requests = 0;
  const data = {
    ...home,
    briefings: [{ briefingId: "retry", urgent: true }],
  };
  mount(
    (method) => {
      if (method !== "GetHome") return {};
      requests++;
      return data;
    },
    (name) => {
      if (name === "lino_notify" && ++attempts === 1)
        return Promise.reject("temporarily unavailable");
    },
  );
  const refresh = await screen.findByRole("button", { name: "Refresh" });
  await waitFor(() => expect(attempts).toBe(1));
  fireEvent.click(refresh);
  const key = JSON.stringify(["lino.notified", home.userId, "retry"]);
  await waitFor(() => expect(localStorage.getItem(key)).toBe("1"));
  const previous = requests;
  fireEvent.click(refresh);
  await waitFor(() => expect(requests).toBeGreaterThan(previous));
  expect(attempts).toBe(2);
});

test("a mismatched registration only offers chat and never enrolls", async () => {
  const actions: unknown[] = [];
  mount(
    (method) =>
      method === "GetHome"
        ? { ...home, execution: undefined }
        : { organizations: [] },
    (name, args) => {
      if (name !== "ownsand") return;
      actions.push(args);
      return {
        supported: true,
        installed: true,
        organizationId: "someone-else",
        deviceId: "old",
      };
    },
  );
  fireEvent.click(
    await screen.findByRole("button", { name: source["setup.both"] }),
  );
  await screen.findByText(source["setup.conflict"]);
  fireEvent.click(screen.getByRole("button", { name: source["setup.chat"] }));
  await screen.findByLabelText(source["chat.prompt"]);
  expect(actions).toEqual([{ action: "status" }]);
});

test("an expired session discards the draft and does not show the previous user's data", async () => {
  let expired = false;
  mount(() => {
    if (expired) throw { code: "unauthenticated" };
    return {
      ...home,
      messages: [
        { messageId: "m", text: "Private transcript", role: "ROLE_USER" },
      ],
    };
  });
  fireEvent.click(await screen.findByRole("button", { name: "Chat" }));
  const input = screen.getByLabelText(source["chat.prompt"]);
  fireEvent.input(input, { target: { value: "private draft" } });
  expired = true;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText(source["auth.expired"]);
  expect(screen.queryByText("Private transcript")).toBeNull();
  expect(screen.queryByDisplayValue("private draft")).toBeNull();
});

test("Refresh loads mobile shares and external changes without losing local edits", async () => {
  let memory = {
    memoryId: "travel",
    title: "Phone share",
    original: "Photo",
    userNote: "Initial note",
  };
  let shared = false;
  mount((method) => {
    if (method === "GetHome") return home;
    if (method === "ListMemories") return { memories: shared ? [memory] : [] };
    return { memory };
  });
  fireEvent.click(await screen.findByRole("button", { name: "Memories" }));
  await screen.findByText(source["memory.empty"]);
  const refresh = screen.getByRole("button", { name: "Refresh" });
  shared = true;
  fireEvent.click(refresh);
  fireEvent.click(await screen.findByText("Phone share"));
  fireEvent.input(await screen.findByLabelText("Your note"), {
    target: { value: "My unsaved draft" },
  });
  memory = { ...memory, title: "Other computer", userNote: "Remote note" };
  fireEvent.click(refresh);
  await screen.findByRole("heading", { name: "Other computer" });
  expect(screen.getByDisplayValue("Other computer")).toBeTruthy();
  expect(screen.getByDisplayValue("My unsaved draft")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "← Memories" }));
  expect(await screen.findByText("Other computer")).toBeTruthy();
  expect(screen.getByText("Remote note")).toBeTruthy();
});

test("memory edits keep the source separate and unlink only the selected related record", async () => {
  const memory = {
    title: "Trip",
    memoryId: "one",
    original: "Original note",
    userNote: "Corrected note",
    inference: "Past price",
    relatedIds: ["two"],
  };
  let update: unknown;
  mount((method, message) => {
    if (method === "GetHome") return home;
    if (method === "ListMemories")
      return { memories: [memory, { memoryId: "two", title: "Other trip" }] };
    if (method === "UpdateMemory") update = message;
    return { memory };
  });
  fireEvent.click(await screen.findByRole("button", { name: "Memories" }));
  fireEvent.click(await screen.findByText("Trip"));
  expect(await screen.findByText("Original note")).toBeTruthy();
  expect(screen.getByText("Past price")).toBeTruthy();
  fireEvent.input(screen.getByLabelText("Your note"), {
    target: { value: "New note" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Unlink" }));
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(update).toEqual({
      memoryId: "one",
      title: "Trip",
      text: "New note",
    }),
  );
});

test("saving only a memory title keeps the latest note, inference and links", async () => {
  let memory = {
    memoryId: "y",
    title: "Trip",
    userNote: "Initial note",
    inference: "Initial inference",
    relatedIds: ["a"],
  };
  const updates: Call["message"][] = [];
  mount((method, message) => {
    if (method === "GetHome") return home;
    if (method === "ListMemories") return { memories: [memory] };
    if (method === "UpdateMemory") {
      updates.push(message);
      memory = {
        ...memory,
        title: message.title as string,
        userNote: message.text as string,
        inference: message.text === memory.userNote ? memory.inference : "",
        relatedIds: message.relatedIds as string[],
      };
    }
    return { memory };
  });
  fireEvent.click(await screen.findByRole("button", { name: "Memories" }));
  fireEvent.click(await screen.findByText("Trip"));
  fireEvent.input(await screen.findByLabelText("Title"), {
    target: { value: "Local title" },
  });
  memory = {
    ...memory,
    userNote: "Latest note",
    inference: "Latest inference",
    relatedIds: ["a", "g"],
  };
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(updates).toEqual([
      {
        memoryId: "y",
        title: "Local title",
        text: "Latest note",
        relatedIds: ["a", "g"],
      },
    ]),
  );
  await screen.findByText("Latest inference");
});

test.each([
  { name: "unlinking", add: false, refresh: false, expected: ["g"] },
  { name: "linking", add: true, refresh: false, expected: ["a", "g", "b"] },
  {
    name: "unlinking then refreshing",
    add: false,
    refresh: true,
    expected: ["g"],
  },
])(
  "$name keeps new links from the assistant",
  async ({ add, refresh, expected }) => {
    let memory = { memoryId: "y", title: "Trip", relatedIds: ["a"] };
    const updates: Call["message"][] = [];
    mount((method, message) => {
      if (method === "GetHome") return home;
      if (method === "ListMemories")
        return { memories: [memory, { memoryId: "b", title: "Local link" }] };
      if (method === "UpdateMemory") updates.push(message);
      return { memory };
    });
    fireEvent.click(await screen.findByRole("button", { name: "Memories" }));
    fireEvent.click(await screen.findByText("Trip"));
    if (add) {
      fireEvent.change(await screen.findByLabelText("Link another memory"), {
        target: { value: "b" },
      });
    } else {
      fireEvent.click(await screen.findByRole("button", { name: "Unlink" }));
    }
    memory = { ...memory, title: "Latest title", relatedIds: ["a", "g"] };
    if (refresh) {
      fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
      await screen.findByRole("heading", { name: "Latest title" });
    }
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(updates).toEqual([
        { memoryId: "y", title: "Latest title", relatedIds: expected },
      ]),
    );
  },
);

test("a failed memory read during save keeps edits and sends no update", async () => {
  const memory = { memoryId: "y", title: "Trip", userNote: "Initial note" };
  let readFailed = false;
  const updates: Call["message"][] = [];
  mount((method, message) => {
    if (method === "GetHome") return home;
    if (method === "ListMemories") return { memories: [memory] };
    if (method === "GetMemory" && readFailed) throw { code: "unavailable" };
    if (method === "UpdateMemory") updates.push(message);
    return { memory };
  });
  fireEvent.click(await screen.findByRole("button", { name: "Memories" }));
  fireEvent.click(await screen.findByText("Trip"));
  fireEvent.input(await screen.findByLabelText("Your note"), {
    target: { value: "Local note" },
  });
  readFailed = true;
  const save = screen.getByRole<HTMLButtonElement>("button", { name: "Save" });
  fireEvent.click(save);
  await screen.findByText(source["common.failed"]);
  expect(updates).toEqual([]);
  expect(screen.getByDisplayValue("Local note")).toBeTruthy();
  expect(save.disabled).toBe(false);
});

test("a failed refresh after saving does not make confirmed memory edits dirty again", async () => {
  let memory = {
    memoryId: "y",
    title: "Trip",
    userNote: "Initial note",
    relatedIds: ["a"],
  };
  let failedRefreshes = 0;
  const updates: Call["message"][] = [];
  mount((method, message) => {
    if (method === "GetHome") return home;
    if (method === "ListMemories") return { memories: [memory] };
    if (method === "GetMemory" && updates.length === 1 && !failedRefreshes) {
      failedRefreshes++;
      throw { code: "unavailable" };
    }
    if (method === "UpdateMemory") {
      updates.push(message);
      memory = {
        ...memory,
        title: message.title as string,
        userNote: message.text as string,
        relatedIds: (message.relatedIds as string[] | undefined) ?? [],
      };
    }
    return { memory };
  });
  fireEvent.click(await screen.findByRole("button", { name: "Memories" }));
  fireEvent.click(await screen.findByText("Trip"));
  fireEvent.input(await screen.findByLabelText("Title"), {
    target: { value: "Saved title" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Unlink" }));
  const save = screen.getByRole<HTMLButtonElement>("button", { name: "Save" });
  fireEvent.click(save);
  await waitFor(() => expect(failedRefreshes).toBe(1));

  memory = { ...memory, title: "Other device title", relatedIds: ["a", "g"] };
  fireEvent.input(screen.getByLabelText("Your note"), {
    target: { value: "New note" },
  });
  await waitFor(() => expect(save.disabled).toBe(false));
  fireEvent.click(save);
  await waitFor(() =>
    expect(updates).toEqual([
      { memoryId: "y", title: "Saved title", text: "Initial note" },
      {
        memoryId: "y",
        title: "Other device title",
        text: "New note",
        relatedIds: ["a", "g"],
      },
    ]),
  );
});

test("an immediate refresh after saving adopts the newer title for the next save", async () => {
  let memory = { memoryId: "y", title: "Trip", userNote: "Initial note" };
  const updates: Call["message"][] = [];
  mount((method, message) => {
    if (method === "GetHome") return home;
    if (method === "ListMemories") return { memories: [memory] };
    if (method !== "UpdateMemory") return { memory };
    updates.push(message);
    const saved = {
      ...memory,
      title: message.title as string,
      userNote: message.text as string,
    };
    memory =
      updates.length === 1 ? { ...saved, title: "Other device title" } : saved;
    return { memory: saved };
  });
  fireEvent.click(await screen.findByRole("button", { name: "Memories" }));
  fireEvent.click(await screen.findByText("Trip"));
  fireEvent.input(await screen.findByLabelText("Title"), {
    target: { value: "Saved title" },
  });
  const save = screen.getByRole<HTMLButtonElement>("button", { name: "Save" });
  fireEvent.click(save);
  await screen.findByRole("heading", { name: "Other device title" });
  fireEvent.input(screen.getByLabelText("Your note"), {
    target: { value: "New note" },
  });
  await waitFor(() => expect(save.disabled).toBe(false));
  fireEvent.click(save);
  await waitFor(() =>
    expect(updates).toEqual([
      { memoryId: "y", title: "Saved title", text: "Initial note" },
      { memoryId: "y", title: "Other device title", text: "New note" },
    ]),
  );
});

test("unlinking during a pending memory save stays in the draft after a failed refresh", async () => {
  let memory = { memoryId: "y", title: "Trip", relatedIds: [] as string[] };
  const linked = { memoryId: "a", title: "Local link" };
  const pending = Promise.withResolvers<{ memory: typeof memory }>();
  const updates: Call["message"][] = [];
  let failRefresh = false;
  mount((method, message) => {
    if (method === "GetHome") return home;
    if (method === "ListMemories") return { memories: [memory, linked] };
    if (method === "GetMemory" && failRefresh) {
      failRefresh = false;
      throw { code: "unavailable" };
    }
    if (method === "UpdateMemory") {
      updates.push(message);
      if (updates.length === 1) return pending.promise;
      memory = { ...memory, relatedIds: [] };
    }
    return { memory };
  });
  fireEvent.click(await screen.findByRole("button", { name: "Memories" }));
  fireEvent.click(await screen.findByText("Trip"));
  fireEvent.change(await screen.findByLabelText("Link another memory"), {
    target: { value: "a" },
  });
  const save = screen.getByRole<HTMLButtonElement>("button", { name: "Save" });
  fireEvent.click(save);
  await waitFor(() => expect(updates).toHaveLength(1));
  fireEvent.click(screen.getByRole("button", { name: "Unlink" }));
  memory = { ...memory, relatedIds: ["a"] };
  failRefresh = true;
  pending.resolve({ memory });

  await waitFor(() => expect(save.disabled).toBe(false));
  expect(screen.queryByRole("button", { name: "Unlink" })).toBeNull();
  fireEvent.click(save);
  await waitFor(() =>
    expect(updates).toEqual([
      { memoryId: "y", title: "Trip", relatedIds: ["a"] },
      { memoryId: "y", title: "Trip" },
    ]),
  );
});

test("Refresh replaces saved settings and keeps only unsaved fields on the next save", async () => {
  let settings: Call["message"] = home.settings;
  const saves: unknown[] = [];
  mount((method, message) => {
    if (method === "GetHome") return { ...home, settings };
    if (method === "UpdateSettings") {
      settings = message.settings as Call["message"];
      saves.push(settings);
      return { settings };
    }
    return {};
  });
  fireEvent.click(await screen.findByRole("button", { name: "Settings" }));
  const proactive = screen.getByLabelText<HTMLInputElement>(
    source["settings.proactive"],
  );
  const model = screen.getByLabelText<HTMLInputElement>(
    source["settings.model"],
  );
  const topics = screen.getByLabelText<HTMLTextAreaElement>(
    source["settings.topics"],
  );
  const zone = screen.getByRole<HTMLInputElement>("textbox", {
    name: /Time zone/,
  });
  const concurrent = screen.getByLabelText<HTMLInputElement>(
    source["settings.concurrent"],
  );
  const save = screen.getByRole("button", { name: "Save" });
  fireEvent.click(proactive);
  fireEvent.input(model, { target: { value: "75" } });
  fireEvent.input(topics, { target: { value: "Local topic" } });
  fireEvent.input(zone, { target: { value: "Asia/Seoul" } });
  fireEvent.click(save);
  await screen.findByText("Saved");
  expect(saves[0]).toMatchObject({ proactive: true, dailyModelTurns: 75 });

  fireEvent.input(concurrent, { target: { value: "4" } });
  settings = {
    dailyModelTurns: 10,
    dailyResearchTurns: 0,
    maxConcurrent: 3,
    proactive: false,
    topics: ["New topic", "Other topic"],
    timeZone: "Europe/Paris",
  };
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(proactive.checked).toBe(false));
  expect(model.value).toBe("10");
  expect(topics.value).toBe("New topic\nOther topic");
  expect(zone.value).toBe("Europe/Paris");
  expect(concurrent.value).toBe("4");
  fireEvent.click(save);
  await screen.findByText("Saved");
  // Proto3 omits the disabled proactive flag and zero research budget.
  expect(saves[1]).toEqual({
    dailyModelTurns: 10,
    maxConcurrent: 4,
    topics: ["New topic", "Other topic"],
    timeZone: "Europe/Paris",
  });
});

test("settings keep a confirmed opt-out when the following refresh fails", async () => {
  let saved = false;
  mount((method) => {
    if (method === "GetHome") {
      if (saved) throw { code: "unavailable" };
      return { ...home, settings: { ...home.settings, proactive: true } };
    }
    if (method === "UpdateSettings") {
      saved = true;
      return { settings: home.settings };
    }
    return {};
  });
  fireEvent.click(await screen.findByRole("button", { name: "Settings" }));
  const proactive = screen.getByLabelText<HTMLInputElement>(
    source["settings.proactive"],
  );
  fireEvent.click(proactive);
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByText("Saved");
  expect(proactive.checked).toBe(false);
});

test("settings can stop autonomous work and apply zero model budgets", async () => {
  let value: unknown;
  mount((method, message) => {
    if (method === "GetHome")
      return { ...home, settings: { ...home.settings, proactive: true } };
    if (method === "UpdateSettings") value = message.settings;
    return {};
  });
  fireEvent.click(await screen.findByRole("button", { name: "Settings" }));
  fireEvent.click(screen.getByLabelText(source["settings.proactive"]));
  for (const label of ["settings.model", "settings.research"] as const) {
    fireEvent.input(screen.getByLabelText(source[label]), {
      target: { value: "0" },
    });
  }
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByText("Saved");
  // Proto3 leaves false and zero at their implicit defaults.
  expect(value).toEqual({ maxConcurrent: 2, timeZone: "UTC" });
});

test("opting out after a failed upload never resends recognized text", async () => {
  const saved: Call["message"][] = [];
  let recognized = 0;
  mount(
    (method, message) => {
      if (method === "GetHome") return home;
      saved.push(message);
      if (saved.length === 1) throw { code: "unavailable" };
      return { memory: { memoryId: "photo" } };
    },
    (name) => {
      if (name === "lino_recognize") {
        recognized++;
        return "Recognized words";
      }
    },
  );
  fireEvent.click(await screen.findByRole("button", { name: "Chat" }));
  const input = screen.getByLabelText(source["chat.prompt"]);
  fireEvent.drop(input, {
    dataTransfer: {
      files: [new File(["photo"], "Kyoto.png", { type: "image/png" })],
    },
  });
  const toggle = (await screen.findByRole("checkbox")) as HTMLInputElement;
  expect(toggle.checked).toBe(false);
  fireEvent.click(toggle);
  fireEvent.click(screen.getByRole("button", { name: "Save only" }));
  await screen.findByRole("alert");
  fireEvent.click(toggle);
  fireEvent.click(screen.getByRole("button", { name: "Save only" }));
  await screen.findByText(source["chat.saved"]);
  expect(recognized).toBe(1);
  expect(saved[0].extractedText).toBe("Recognized words");
  expect(saved[1].extractedText).toBeUndefined();
  expect(saved[1].requestId).not.toBe(saved[0].requestId);
});

test("desktop removal waits for confirmation and preserves the service", async () => {
  const changes: string[] = [];
  mount(
    () => home,
    (name) => {
      if (name === "ownsand" || name === "lino_uninstall") changes.push(name);
    },
  );
  const uninstall = await screen.findByText(source["setup.uninstall"], {
    selector: "summary",
  });
  fireEvent.click(uninstall);
  fireEvent.click(
    screen.getByRole("button", { name: source["setup.uninstall"] }),
  );
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }),
  );
  expect(changes).toEqual([]);
  fireEvent.click(
    screen.getByRole("button", { name: source["setup.uninstall"] }),
  );
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: source["setup.keepAction"],
    }),
  );
  await waitFor(() => expect(changes).toEqual(["lino_uninstall"]));
});

test("briefing highlights urgent findings with evidence and marks items read", async () => {
  const marked: unknown[] = [];
  mount((method, message) => {
    if (method === "GetHome")
      return {
        ...home,
        briefings: [
          {
            briefingId: "b-urgent",
            text: "Rail pass reservations opened",
            evidence: "JR West booking table updated",
            urgent: true,
            read: false,
            taskId: "t-1",
            memoryIds: ["m-1"],
          },
          {
            briefingId: "b-read",
            text: "Hotel booking checked",
            urgent: false,
            read: true,
          },
        ],
        tasks: [
          {
            taskId: "t-1",
            condition: "Watch rail pass dates",
            status: "TASK_STATUS_ACTIVE",
            checkCount: 4,
          },
        ],
      };
    if (method === "MarkRead") marked.push(message);
    return {};
  });
  fireEvent.click(
    await screen.findByRole("button", {
      name: new RegExp(source["nav.briefing"]),
    }),
  );
  expect(screen.getByText(source["brief.urgent"])).toBeTruthy();
  expect(screen.getByText("JR West booking table updated")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: source["brief.read"] }));
  await waitFor(() => expect(marked).toEqual([{ briefingId: "b-urgent" }]));
  fireEvent.click(screen.getByRole("button", { name: source["brief.task"] }));
  expect(await screen.findByText("Watch rail pass dates")).toBeTruthy();
});

test("settings stepper controls adjust numeric budgets within bounds", async () => {
  mount((method) => {
    if (method === "GetHome") return home;
    return {};
  });
  fireEvent.click(await screen.findByRole("button", { name: "Settings" }));
  const concurrent = screen.getByLabelText<HTMLInputElement>(
    source["settings.concurrent"],
  );
  expect(concurrent.value).toBe("2");
  fireEvent.click(
    screen.getByRole("button", { name: `+ ${source["settings.concurrent"]}` }),
  );
  expect(concurrent.value).toBe("3");
  fireEvent.click(
    screen.getByRole("button", { name: `- ${source["settings.concurrent"]}` }),
  );
  expect(concurrent.value).toBe("2");
});

const managedDevice: DeviceStatus = {
  installed: true,
  needsRepair: false,
  version: "1.0",
  organizationId: "workspace",
  deviceId: "device-1",
  connected: true,
  newWorkPaused: false,
  sandboxes: 0,
  snapshots: 0,
  images: 1,
  linuxReady: true,
  cpuCount: 8,
  memoryMib: 16384,
  freeDiskBytes: 128 * 2 ** 30,
  supported: true,
  sandboxIds: [],
  confirmation: "",
};

function makeSetup(
  patch: Partial<SetupState>,
  overrides: Partial<Omit<ReturnType<typeof useOnboarding>, "state">> = {},
): ReturnType<typeof useOnboarding> {
  const noop = async () => {};
  return {
    state: {
      ...initialState,
      mode: "both",
      organizationId: "workspace",
      runnerOrganizationId: "runner",
      organizations: [{ id: "workspace", name: "Personal" }],
      device: managedDevice,
      ...patch,
    },
    start: noop,
    chooseOrganization: noop,
    linkBilling: noop,
    retry: noop,
    refresh: noop,
    pause: noop,
    resume: noop,
    setLimits: noop,
    inspectRemoval: noop,
    confirmRemoval: noop,
    cancelRemoval: () => {},
    ...overrides,
  };
}

test("computer setup opens Console for access and the selected SandCrew settings for credentials", () => {
  const view = (step: "organization" | "vendor") => (
    <I18nProvider initial={{ lang: "en", messages: source }}>
      <Computer
        setup={makeSetup({ step, organizations: [] })}
        chat={() => {}}
      />
    </I18nProvider>
  );
  const { rerender } = render(view("organization"));
  expect(screen.getByText(source["setup.warning"])).toBeTruthy();
  expect(
    screen.getByRole("button", { name: source["setup.console"] }).title,
  ).toBe("https://console.delino.io/");
  rerender(view("vendor"));
  expect(
    screen.getByRole("button", { name: source["setup.openVendor"] }).title,
  ).toBe("https://console.delino.io/orgs/runner/sandcrew/settings");
});

test("computer resource limits allow arbitrary valid integers while nudging by 512 MiB and 4 GiB", () => {
  let saved: Limits | undefined;
  const setup = makeSetup(
    {
      step: "ready",
      limits: { vcpuCount: 2, memoryMib: 5000, diskGib: 33 },
    },
    {
      setLimits: async (limits) => {
        saved = limits;
      },
    },
  );
  render(
    <StrictMode>
      <I18nProvider initial={{ lang: "en", messages: source }}>
        <Computer setup={setup} chat={() => {}} />
      </I18nProvider>
    </StrictMode>,
  );
  const cpu = screen.getByLabelText<HTMLInputElement>(source["setup.cpu"]);
  const ram = screen.getByLabelText<HTMLInputElement>(source["setup.ram"]);
  const disk = screen.getByLabelText<HTMLInputElement>(source["setup.disk"]);
  expect(ram.step).toBe("1");
  expect(disk.step).toBe("1");
  expect(ram.validity.stepMismatch).toBe(false);
  expect(disk.validity.stepMismatch).toBe(false);
  expect(cpu.form?.checkValidity()).toBe(true);

  fireEvent.click(
    screen.getByRole("button", { name: `+ ${source["setup.cpu"]}` }),
  );
  expect(cpu.value).toBe("3");
  fireEvent.click(screen.getByRole("button", { name: source["common.save"] }));
  expect(saved).toEqual({ vcpuCount: 3, memoryMib: 5000, diskGib: 33 });

  fireEvent.click(
    screen.getByRole("button", { name: `+ ${source["setup.ram"]}` }),
  );
  expect(ram.value).toBe("5512");
  fireEvent.click(
    screen.getByRole("button", { name: `+ ${source["setup.disk"]}` }),
  );
  expect(disk.value).toBe("37");
});

test("computer setup keeps Resume available when a managed device is paused in error state", () => {
  let resumed = 0;
  const setup = makeSetup(
    {
      mode: "worker",
      step: "error",
      error: "paused",
      device: { ...managedDevice, newWorkPaused: true },
    },
    {
      resume: async () => {
        resumed++;
      },
    },
  );
  render(
    <StrictMode>
      <I18nProvider initial={{ lang: "en", messages: source }}>
        <Computer setup={setup} chat={() => {}} />
      </I18nProvider>
    </StrictMode>,
  );
  expect(screen.getByRole("alert").textContent).toContain(
    source["setup.paused"],
  );
  expect(screen.queryByRole("button", { name: source["nav.chat"] })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: source["setup.resume"] }));
  expect(resumed).toBe(1);
});
