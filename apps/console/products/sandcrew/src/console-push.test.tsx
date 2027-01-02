// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { Role } from "@delino/sandcrew-protos/v1/common_pb";
import {
  DeletePushSubscriptionResponseSchema,
  ListPushSubscriptionsResponseSchema,
  NotificationService,
  PushSubscriptionSchema,
} from "@delino/sandcrew-protos/v1/notification_pb";
import { OrganizationSchema } from "@delino/sandcrew-protos/v1/organization_pb";
import { create } from "@bufbuild/protobuf";
import type { Window as HappyDOMWindow } from "happy-dom";
import { TimestampSchema } from "@bufbuild/protobuf/wkt";
import { shortIdText } from "delino-ui/short-id";
import { ToastRegion } from "delino-ui/toast";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import { QUERY_STALE_TIME_MS } from "../../../src/shared/query-client.ts";
import { AuthContextProvider } from "./auth.tsx";
import { OrgContextProvider } from "./components/shell.tsx";
import { createMockTransport, MOCK_USER } from "./mock/mock-api.ts";
import { UserSettingsPage } from "./pages/settings-user.tsx";
import { RouterProvider } from "./router.tsx";
import { bytesToBase64Url, type PushEnvironment } from "./web-push.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  ACME,
  auth,
  click,
  holdResponse,
  isDisabled,
  queryClients,
  recording,
  settle,
  testQueryClient,
} from "./console-test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("web push opt-in", () => {
  function renderSettings(
    env: PushEnvironment,
    transport = createMockTransport({ agentStepMs: 5 }),
    queryClient?: QueryClient,
    showToasts = false,
  ) {
    const organization = create(OrganizationSchema, {
      organizationId: ACME,
      name: "Acme Robotics",
      callerRole: Role.OWNER,
    });
    return render(
      <AuthContextProvider value={auth()}>
        <TransportProvider transport={transport}>
          <QueryClientProvider
            client={queryClients.track(queryClient ?? testQueryClient())}
          >
            <RouterProvider>
              <OrgContextProvider
                value={{
                  organizationId: ACME,
                  organization,
                  role: Role.OWNER,
                  userId: MOCK_USER,
                  leaveOnNotFound: () => false,
                }}
              >
                <UserSettingsPage pushEnvironment={env} />
                {showToasts ? <ToastRegion aria-label="Notifications" /> : null}
              </OrgContextProvider>
            </RouterProvider>
          </QueryClientProvider>
        </TransportProvider>
      </AuthContextProvider>,
    );
  }

  test("registers the rotated subscription and reuses it after an RPC failure", async () => {
    let vapidPublicKey = "AQ";
    let subscription: PushSubscription | null = null;
    let removals = 0;
    const base = createMockTransport({ vapidPublicKey: () => vapidPublicKey });
    let failRegistration = false;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...args) {
        if (
          method.name ===
            NotificationService.method.registerPushSubscription.name &&
          failRegistration
        ) {
          throw new ConnectError(
            "The notification service is unavailable.",
            Code.Unavailable,
          );
        }
        return base.unary(method, ...args);
      },
    });
    renderSettings(
      {
        hasPushManager: true,
        notification: {
          permission: "granted",
          requestPermission: async () => "granted",
        },
        serviceWorker: {
          register: async () =>
            ({
              active: {},
              pushManager: {
                getSubscription: async () => subscription,
                subscribe: async ({
                  applicationServerKey,
                }: PushSubscriptionOptionsInit) => {
                  const key = (applicationServerKey as Uint8Array<ArrayBuffer>)
                    .buffer;
                  if (subscription !== null) {
                    if (
                      bytesToBase64Url(
                        subscription.options.applicationServerKey,
                      ) !== bytesToBase64Url(key)
                    ) {
                      throw new DOMException(
                        "Push options conflict",
                        "InvalidStateError",
                      );
                    }
                    return subscription;
                  }
                  subscription = {
                    endpoint: `https://push.example.com/send/${removals}`,
                    options: {
                      applicationServerKey: key,
                      userVisibleOnly: true,
                    },
                    getKey: (name: PushEncryptionKeyName) =>
                      new Uint8Array([name === "auth" ? 1 : 2, removals])
                        .buffer,
                    unsubscribe: async () => {
                      subscription = null;
                      removals++;
                      return true;
                    },
                  } as PushSubscription;
                  return subscription;
                },
              },
            }) as unknown as ServiceWorkerRegistration,
        },
      },
      transport,
    );

    const button = await screen.findByRole("button", {
      name: "Turn on notifications on this browser",
    });
    await click(button);
    vapidPublicKey = "Ag";
    failRegistration = true;
    await click(button);
    expect(
      await screen.findByText(
        "SandCrew is not available right now. Try again in a moment. (unavailable)",
      ),
    ).toBeTruthy();
    expect(removals).toBe(1);

    failRegistration = false;
    await click(button);
    const requests = calls.filter(
      (call) => call.method === "RegisterPushSubscription",
    );
    expect(requests).toHaveLength(3);
    expect(requests[0]?.input).toMatchObject({
      endpoint: "https://push.example.com/send/0",
      p256dhKey: "AgA",
      authKey: "AQA",
    });
    expect(requests[1]?.input).toMatchObject({
      endpoint: "https://push.example.com/send/1",
      p256dhKey: "AgE",
      authKey: "AQE",
    });
    expect(requests[2]?.input).toEqual(requests[1]?.input);
    expect(removals).toBe(1);
  });

  test("keeps a pending opt-in across settings category changes", async () => {
    window.history.replaceState(null, "", `/orgs/${ACME}/settings`);
    const base = createMockTransport({ agentStepMs: 5 });
    const heldConfig = holdResponse();
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "GetWebPushConfig") await heldConfig.promise;
        return base.unary(method, ...rest);
      },
    });
    let permissionRequests = 0;
    let workerRegistrations = 0;
    let subscribeAttempts = 0;
    const env: PushEnvironment = {
      hasPushManager: true,
      notification: {
        permission: "default",
        requestPermission: async () => {
          permissionRequests++;
          return "granted";
        },
      },
      serviceWorker: {
        register: async () => {
          workerRegistrations++;
          return {
            active: {},
            pushManager: {
              getSubscription: async () => null,
              subscribe: async () => {
                subscribeAttempts++;
                return {
                  endpoint: "https://push.example.com/send/pending",
                  getKey: (name: PushEncryptionKeyName) =>
                    new Uint8Array([name === "auth" ? 1 : 2]).buffer,
                };
              },
            },
          } as unknown as ServiceWorkerRegistration;
        },
      },
    };
    const configCalls = () =>
      calls.filter((call) => call.method === "GetWebPushConfig");
    const registrations = () =>
      calls.filter((call) => call.method === "RegisterPushSubscription");

    renderSettings(env, transport);
    await click(
      await screen.findByRole("button", {
        name: "Turn on notifications on this browser",
      }),
    );
    await waitFor(() => expect(configCalls()).toHaveLength(1));

    const tabs = screen.getByRole("radiogroup", {
      name: "Settings category",
    });
    await click(within(tabs).getByRole("radio", { name: "Session secrets" }));
    expect(screen.queryByRole("heading", { name: "Notifications" })).toBeNull();
    await click(within(tabs).getByRole("radio", { name: "Notifications" }));
    const returned = await screen.findByRole("button", {
      name: "Turn on notifications on this browser",
    });
    expect(isDisabled(returned)).toBe(true);
    await click(returned);
    await settle();
    expect(permissionRequests).toBe(1);
    expect(configCalls()).toHaveLength(1);
    expect(workerRegistrations).toBe(0);
    expect(subscribeAttempts).toBe(0);
    expect(registrations()).toHaveLength(0);

    try {
      await act(async () => heldConfig.resolve());
      await settle();
      const list = await screen.findByRole("list", {
        name: "Notification subscriptions",
      });
      expect(within(list).getByText(/https:\/\/push.example.com/)).toBeTruthy();
      expect(registrations()[0]?.input).toMatchObject({
        endpoint: "https://push.example.com/send/pending",
      });
      await waitFor(() => expect(isDisabled(returned)).toBe(false));
      expect(permissionRequests).toBe(1);
      expect(configCalls()).toHaveLength(1);
      expect(workerRegistrations).toBe(1);
      expect(subscribeAttempts).toBe(1);
      expect(registrations()).toHaveLength(1);
    } finally {
      heldConfig.resolve();
    }
  });

  test("asks for permission only after the click and lists the subscription", async () => {
    let asked = 0;
    const env: PushEnvironment = {
      hasPushManager: true,
      notification: {
        permission: "default",
        requestPermission: async () => {
          asked++;
          return "granted";
        },
      },
      serviceWorker: {
        register: async () =>
          ({
            pushManager: {
              getSubscription: async () => null,
              subscribe: async () => ({
                endpoint: "https://push.example.com/send/abc",
                getKey: () => new Uint8Array([1, 2, 3]).buffer,
              }),
            },
          }) as unknown as ServiceWorkerRegistration,
      },
    };
    renderSettings(env);
    const button = await screen.findByRole("button", {
      name: "Turn on notifications on this browser",
    });
    expect(asked).toBe(0);
    await click(button);
    expect(asked).toBe(1);
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    expect(within(list).getByText(/https:\/\/push.example.com/)).toBeTruthy();
    await click(
      within(list).getByRole("button", { name: /Turn off notifications/ }),
    );
    const dialog = await screen.findByRole("alertdialog");
    await click(within(dialog).getByRole("button", { name: "Turn off" }));
    expect(
      await screen.findByText("No browsers receive notifications"),
    ).toBeTruthy();
  });

  test("keeps a confirmed registration and removal when the list refresh fails", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let failList = false;
    const listTransport: Transport = {
      ...base,
      async unary(method, ...args) {
        if (method.name === "ListPushSubscriptions" && failList) {
          throw new ConnectError(
            "The notification service is unavailable.",
            Code.Unavailable,
          );
        }
        return base.unary(method, ...args);
      },
    };
    const { transport, calls } = recording(listTransport);
    renderSettings(
      {
        hasPushManager: true,
        notification: {
          permission: "granted",
          requestPermission: async () => "granted",
        },
        serviceWorker: {
          register: async () =>
            ({
              active: {},
              pushManager: {
                getSubscription: async () => null,
                subscribe: async () => ({
                  endpoint: "https://push.example.com/send/abc",
                  getKey: () => new Uint8Array([1, 2, 3]).buffer,
                }),
              },
            }) as unknown as ServiceWorkerRegistration,
        },
      },
      transport,
    );

    expect(
      await screen.findByText("No browsers receive notifications"),
    ).toBeTruthy();
    failList = true;
    await click(
      screen.getByRole("button", {
        name: "Turn on notifications on this browser",
      }),
    );
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    expect(
      within(
        await screen.findByRole("list", {
          name: "Notification subscriptions",
        }),
      ).getAllByRole("listitem"),
    ).toHaveLength(1);
    expect(
      screen.getByRole("button", { name: /^Turn off notifications for / }),
    ).toHaveProperty("disabled", false);
    expect(screen.queryByText("No browsers receive notifications")).toBeNull();

    failList = false;
    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    );
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    expect(within(list).getAllByRole("listitem")).toHaveLength(1);

    await click(
      within(list).getByRole("button", {
        name: /^Turn off notifications for /,
      }),
    );
    const dialog = await screen.findByRole("alertdialog");
    failList = true;
    await click(within(dialog).getByRole("button", { name: "Turn off" }));
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(screen.queryByText("https://push.example.com")).toBeNull();
    expect(
      screen.queryByRole("button", { name: /^Turn off notifications for / }),
    ).toBeNull();
    expect(screen.getByText("No browsers receive notifications")).toBeTruthy();

    failList = false;
    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    );
    expect(screen.getByText("No browsers receive notifications")).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "DeletePushSubscription"),
    ).toHaveLength(1);
  });

  test("names an unlabeled subscription without claiming it is this browser", async () => {
    const transport = createMockTransport({ agentStepMs: 5 });
    const registered = await createClient(
      NotificationService,
      transport,
    ).registerPushSubscription({
      endpoint: "https://push.example.com/send/elsewhere",
      p256dhKey: "AgA",
      authKey: "AQA",
      label: "",
    });
    const shortId = shortIdText(registered.subscription!.pushSubscriptionId);
    renderSettings(
      {
        hasPushManager: false,
        notification: undefined,
        serviceWorker: undefined,
      },
      transport,
    );
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    expect(within(list).getByText("Browser")).toBeTruthy();
    await click(
      within(list).getByRole("button", {
        name: `Turn off notifications for Browser (${shortId})`,
      }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText(
        `Turn off notifications for Browser (${shortId})?`,
      ),
    ).toBeTruthy();
    expect(within(dialog).queryByText(/this browser/i)).toBeNull();
    await click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(within(list).getByText("Browser")).toBeTruthy();
  });

  test("distinguishes identically labeled subscriptions when turning one off", async () => {
    const ids = [
      "0193b000-0000-7000-8000-0000000000b1",
      "0193b000-0000-7000-8000-0000000000b2",
    ];
    const createdAt = create(TimestampSchema, { seconds: 1798535700n });
    const subscriptions = ids.map((pushSubscriptionId) =>
      create(PushSubscriptionSchema, {
        pushSubscriptionId,
        label: "Chrome on Linux",
        endpointOrigin: "https://push.example.com",
        createdAt,
      }),
    );
    const base = createMockTransport({ agentStepMs: 5 });
    const listTransport: Transport = {
      ...base,
      async unary(method, ...args) {
        if (method.name === "ListPushSubscriptions") {
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(ListPushSubscriptionsResponseSchema, {
              subscriptions,
            }),
          } as never;
        }
        if (method.name === "DeletePushSubscription") {
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(DeletePushSubscriptionResponseSchema, {}),
          } as never;
        }
        return base.unary(method, ...args);
      },
    };
    const { transport, calls } = recording(listTransport);
    renderSettings(
      {
        hasPushManager: false,
        notification: undefined,
        serviceWorker: undefined,
      },
      transport,
    );
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    const rows = within(list).getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(rows[0]?.textContent).not.toBe(rows[1]?.textContent);
    expect(within(list).getByText(shortIdText(ids[0]!))).toBeTruthy();
    expect(within(list).getByText(shortIdText(ids[1]!))).toBeTruthy();
    const name = `Chrome on Linux (${shortIdText(ids[0]!)})`;
    await click(
      within(list).getByRole("button", {
        name: `Turn off notifications for ${name}`,
      }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText(`Turn off notifications for ${name}?`),
    ).toBeTruthy();
    expect(dialog.textContent).toContain("https://push.example.com");
    expect(within(dialog).getByText(/Added /)).toBeTruthy();
    await click(within(dialog).getByRole("button", { name: "Turn off" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    const deletes = calls.filter(
      (call) => call.method === "DeletePushSubscription",
    );
    expect(deletes).toHaveLength(1);
    expect(deletes[0]?.input).toMatchObject({
      pushSubscriptionId: ids[0],
    });
  });

  test("moves focus to a surviving browser action after turning off notifications", async () => {
    const ids = [
      "0193b000-0000-7000-8000-0000000000c1",
      "0193b000-0000-7000-8000-0000000000c2",
      "0193b000-0000-7000-8000-0000000000c3",
      "0193b000-0000-7000-8000-0000000000c4",
    ];
    const createdAt = [1798535700n, 1798622100n, 1798708500n, 1798794900n];
    const rows = [
      { label: "Chrome on Linux", at: createdAt[0]! },
      { label: "Chrome on Linux", at: createdAt[1]! },
      { label: "", at: createdAt[2]! },
      { label: "", at: createdAt[3]! },
    ].map(({ label, at }, index) =>
      create(PushSubscriptionSchema, {
        pushSubscriptionId: ids[index]!,
        label,
        endpointOrigin: "https://push.example.com",
        createdAt: create(TimestampSchema, { seconds: at }),
      }),
    );
    let subscriptions = rows;
    const base = createMockTransport({ agentStepMs: 5 });
    const listTransport: Transport = {
      ...base,
      async unary(method, ...args) {
        if (method.name === "ListPushSubscriptions") {
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(ListPushSubscriptionsResponseSchema, {
              subscriptions,
            }),
          } as never;
        }
        if (method.name === "DeletePushSubscription") {
          const input = args[3] as { pushSubscriptionId?: string };
          subscriptions = subscriptions.filter(
            (subscription) =>
              subscription.pushSubscriptionId !== input.pushSubscriptionId,
          );
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(DeletePushSubscriptionResponseSchema, {}),
          } as never;
        }
        return base.unary(method, ...args);
      },
    };
    renderSettings(
      {
        hasPushManager: true,
        notification: {
          permission: "granted",
          requestPermission: async () => "granted",
        },
        serviceWorker: {
          register: async () => {
            throw new Error("not called");
          },
        },
      },
      listTransport,
    );
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    const buttons = within(list).getAllByRole("button", {
      name: /^Turn off notifications for /,
    });
    expect(buttons).toHaveLength(4);
    const second = buttons[1]!;
    const third = buttons[2]!;
    act(() => second.focus());
    await act(async () => {
      fireEvent.keyDown(second, { key: "Enter" });
      fireEvent.click(second);
    });
    await settle();
    const dialog = await screen.findByRole("alertdialog");
    // Escape returns focus to the row action that opened the prompt.
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(second));

    // A successful keyboard confirmation removes the row; focus stays in the
    // notification section on the surviving adjacent action.
    await act(async () => {
      fireEvent.keyDown(second, { key: "Enter" });
      fireEvent.click(second);
    });
    await settle();
    const opened = await screen.findByRole("alertdialog");
    const confirm = within(opened).getByRole("button", { name: "Turn off" });
    act(() => confirm.focus());
    await act(async () => {
      fireEvent.keyDown(confirm, { key: "Enter" });
      fireEvent.click(confirm);
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(within(list).queryByText(shortIdText(ids[1]!))).toBeNull();
    await waitFor(() => expect(document.activeElement).toBe(third));
  });

  test("follows the selected registration and closes the removal prompt when it disappears", async () => {
    const id = "0193b000-0000-7000-8000-0000000000d1";
    const createdAt = create(TimestampSchema, { seconds: 1798535700n });
    const registration = (label: string) =>
      create(PushSubscriptionSchema, {
        pushSubscriptionId: id,
        label,
        endpointOrigin: "https://push.example.com",
        createdAt,
      });
    const shortId = shortIdText(id);
    let subscriptions = [registration("Chrome on Linux")];
    let deleteCalls = 0;
    const base = createMockTransport({ agentStepMs: 5 });
    const listTransport: Transport = {
      ...base,
      async unary(method, ...args) {
        if (method.name === "ListPushSubscriptions") {
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(ListPushSubscriptionsResponseSchema, {
              subscriptions,
            }),
          } as never;
        }
        if (method.name === "DeletePushSubscription") {
          deleteCalls++;
          throw new ConnectError("subscription not found", Code.NotFound);
        }
        return base.unary(method, ...args);
      },
    };
    let now = 1_700_000_000_000;
    using _now = rs.spyOn(Date, "now").mockImplementation(() => now);
    renderSettings(
      {
        hasPushManager: false,
        notification: undefined,
        serviceWorker: undefined,
      },
      listTransport,
      createQueryClient(),
    );
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    await click(
      within(list).getByRole("button", {
        name: `Turn off notifications for Chrome on Linux (${shortId})`,
      }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText(
        `Turn off notifications for Chrome on Linux (${shortId})?`,
      ),
    ).toBeTruthy();

    // A background refresh relabels the registration; the open prompt shows
    // the latest list entry.
    now += QUERY_STALE_TIME_MS + 1;
    subscriptions = [registration("Firefox on Linux")];
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() =>
      expect(
        within(screen.getByRole("alertdialog")).getByText(
          `Turn off notifications for Firefox on Linux (${shortId})?`,
        ),
      ).toBeTruthy(),
    );

    // A later refresh removes the registration; the prompt closes instead of
    // offering a deletion for the removed registration.
    now += QUERY_STALE_TIME_MS + 1;
    subscriptions = [];
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(
      await screen.findByText("No browsers receive notifications"),
    ).toBeTruthy();
    expect(deleteCalls).toBe(0);
  });

  test.each([1280, 320])(
    "keeps keyboard focus on the retry action when notification configuration fails at %ipx",
    async (width) => {
      // The happy-dom Window exposes its viewport controls on window.happyDOM.
      const viewport = (window as unknown as HappyDOMWindow).happyDOM;
      const originalWidth = window.innerWidth;
      viewport.setViewport({ width });
      try {
        const notification = {
          permission: "denied" as NotificationPermission,
          requestPermission: async () => "granted" as NotificationPermission,
        };
        let registerCalls = 0;
        const env: PushEnvironment = {
          hasPushManager: true,
          notification,
          serviceWorker: {
            register: async () => {
              registerCalls++;
              throw new Error("not called");
            },
          },
          watchPermission: (onChange) => {
            document.addEventListener("visibilitychange", onChange);
            return () =>
              document.removeEventListener("visibilitychange", onChange);
          },
        };
        const config = holdResponse();
        let configCalls = 0;
        const base = createMockTransport({ agentStepMs: 5 });
        const transport: Transport = {
          ...base,
          async unary(method, ...args) {
            if (
              method.name === NotificationService.method.getWebPushConfig.name
            ) {
              configCalls++;
              await config.promise;
              throw new Error("GetWebPushConfig did not reject");
            }
            return base.unary(method, ...args);
          },
        };
        renderSettings(env, transport);
        expect(
          await screen.findByText(
            "Notifications are blocked for this site. Allow them in the browser settings to turn them on.",
          ),
        ).toBeTruthy();
        expect(
          await screen.findByText("No browsers receive notifications"),
        ).toBeTruthy();

        // Allow notifications in the browser settings, then return to the tab.
        notification.permission = "granted";
        await act(async () => {
          document.dispatchEvent(new Event("visibilitychange"));
        });
        const turnOn = await screen.findByRole<HTMLButtonElement>("button", {
          name: turnOnName,
        });
        await act(async () => {
          turnOn.focus();
          fireEvent.keyDown(turnOn, { key: "Enter" });
          // A click event is what Enter on a native button produces.
          fireEvent.click(turnOn);
        });
        await waitFor(() => expect(configCalls).toBe(1));
        expect(turnOn.getAttribute("aria-busy")).toBe("true");
        // A browser moves focus to the page body when the focused button
        // becomes disabled. happy-dom keeps focus, so mirror the browser.
        if (turnOn.disabled) {
          await act(async () => {
            const other = document.createElement("button");
            document.body.append(other);
            other.focus();
            other.remove();
          });
        }
        await act(async () => {
          config.reject(
            new ConnectError(
              "The notification service is unavailable.",
              Code.Unavailable,
            ),
          );
        });
        const alert = await screen.findByRole("alert");
        expect(alert.textContent).toContain(
          "SandCrew is not available right now. Try again in a moment. (unavailable)",
        );
        expect(turnOn.disabled).toBe(false);
        expect(document.activeElement).toBe(turnOn);
        expect(registerCalls).toBe(0);
      } finally {
        viewport.setViewport({ width: originalWidth });
      }
    },
  );

  test("tells the user to retry from the page after dismissing the permission prompt", async () => {
    renderSettings({
      hasPushManager: true,
      notification: {
        permission: "default",
        requestPermission: async () => "default",
      },
      serviceWorker: {
        register: async () => {
          throw new Error("not called");
        },
      },
    });
    await click(
      await screen.findByRole("button", {
        name: "Turn on notifications on this browser",
      }),
    );
    expect(
      await screen.findByText(
        /permission was not granted.*try again from this page/i,
      ),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: "Turn on notifications on this browser",
      }),
    ).toBeTruthy();
    expect(screen.queryByText(/browser settings/i)).toBeNull();
  });

  test("explains denied permission with how to allow notifications", async () => {
    renderSettings({
      hasPushManager: true,
      notification: {
        permission: "default",
        requestPermission: async () => "denied",
      },
      serviceWorker: {
        register: async () => {
          throw new Error("not called");
        },
      },
    });
    await click(
      await screen.findByRole("button", {
        name: "Turn on notifications on this browser",
      }),
    );
    expect(
      await screen.findByText(
        /Notifications are blocked for this site\..*browser settings/i,
      ),
    ).toBeTruthy();
  });

  test("tells a blocked browser how to allow notifications", async () => {
    renderSettings({
      hasPushManager: true,
      notification: {
        permission: "denied",
        requestPermission: async () => "denied",
      },
      serviceWorker: {
        register: async () => {
          throw new ConnectError("x");
        },
      },
    });
    expect(
      await screen.findByText(/Notifications are blocked for this site/),
    ).toBeTruthy();
    expect(
      screen.queryByRole("button", {
        name: "Turn on notifications on this browser",
      }),
    ).toBeNull();
  });

  function watchedEnvironment(
    permission: NotificationPermission,
    requested: NotificationPermission = "granted",
  ) {
    const listeners = new Set<() => void>();
    const calls: string[] = [];
    const notification = {
      permission,
      requestPermission: async () => {
        calls.push("requestPermission");
        return requested;
      },
    };
    const env: PushEnvironment = {
      hasPushManager: true,
      notification,
      serviceWorker: {
        register: async () => {
          calls.push("register");
          throw new Error("not called");
        },
      },
      watchPermission: (onChange) => {
        listeners.add(onChange);
        return () => listeners.delete(onChange);
      },
    };
    const change = (next: NotificationPermission) => {
      notification.permission = next;
      act(() => {
        for (const listener of [...listeners]) listener();
      });
    };
    return { env, listeners, calls, change };
  }

  const turnOnName = "Turn on notifications on this browser";

  test("shows the opt-in button after the user allows a blocked site", async () => {
    const { env, calls, change } = watchedEnvironment("denied");
    renderSettings(env);
    expect(
      await screen.findByText(/Notifications are blocked for this site/),
    ).toBeTruthy();
    // Let the subscription list settle so that no other render can help.
    expect(
      await screen.findByText("No browsers receive notifications"),
    ).toBeTruthy();
    change("default");
    expect(
      await screen.findByRole("button", { name: turnOnName }),
    ).toBeTruthy();
    expect(
      screen.queryByText(/Notifications are blocked for this site/),
    ).toBeNull();
    expect(calls).toEqual([]);
  });

  test("shows the blocked notice after the user blocks the site", async () => {
    const { env, calls, change } = watchedEnvironment("default");
    renderSettings(env);
    expect(
      await screen.findByRole("button", { name: turnOnName }),
    ).toBeTruthy();
    change("denied");
    expect(
      await screen.findByText(/Notifications are blocked for this site/),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: turnOnName })).toBeNull();
    expect(calls).toEqual([]);
  });

  test.each([1280, 320])(
    "does not confirm notifications are on when permission is revoked during registration at %ipx",
    async (width) => {
      // The happy-dom Window exposes its viewport controls on window.happyDOM.
      const viewport = (window as unknown as HappyDOMWindow).happyDOM;
      const originalWidth = window.innerWidth;
      viewport.setViewport({ width });
      const held = holdResponse();
      try {
        const listeners = new Set<() => void>();
        let permissionRequests = 0;
        const notification = {
          permission: "granted" as NotificationPermission,
          requestPermission: async () => {
            permissionRequests++;
            return "granted" as NotificationPermission;
          },
        };
        const env: PushEnvironment = {
          hasPushManager: true,
          notification,
          serviceWorker: {
            register: async () =>
              ({
                active: {},
                pushManager: {
                  getSubscription: async () => null,
                  subscribe: async () => ({
                    endpoint: "https://push.example.com/send/revoked",
                    getKey: () => new Uint8Array([1, 2, 3]).buffer,
                  }),
                },
              }) as unknown as ServiceWorkerRegistration,
          },
          watchPermission: (onChange) => {
            listeners.add(onChange);
            return () => listeners.delete(onChange);
          },
        };
        let registrationRequested = false;
        const base = createMockTransport({ agentStepMs: 5 });
        const transport: Transport = {
          ...base,
          async unary(method, ...args) {
            if (
              method.name ===
              NotificationService.method.registerPushSubscription.name
            ) {
              // The browser step is complete; hold the registration reply
              // until the test revokes the permission.
              registrationRequested = true;
              await held.promise;
            }
            return base.unary(method, ...args);
          },
        };
        renderSettings(env, transport, undefined, true);
        expect(
          await screen.findByText("No browsers receive notifications"),
        ).toBeTruthy();
        await click(screen.getByRole("button", { name: turnOnName }));
        await waitFor(() => expect(registrationRequested).toBe(true));
        notification.permission = "denied";
        await act(async () => {
          for (const listener of [...listeners]) listener();
        });
        await act(async () => {
          held.resolve();
        });
        await settle();
        expect(
          await screen.findByText(/Notifications are blocked for this site/),
        ).toBeTruthy();
        const list = await screen.findByRole("list", {
          name: "Notification subscriptions",
        });
        expect(
          within(list).getByText(/https:\/\/push.example.com/),
        ).toBeTruthy();
        expect(screen.queryByRole("button", { name: turnOnName })).toBeNull();
        expect(
          screen.queryByText("Notifications are on for this browser"),
        ).toBeNull();
        expect(permissionRequests).toBe(1);
      } finally {
        held.resolve();
        viewport.setViewport({ width: originalWidth });
      }
    },
  );

  test("replaces a dismissed opt-in warning when the user blocks the site", async () => {
    const { env, change } = watchedEnvironment("default", "default");
    renderSettings(env);
    await click(await screen.findByRole("button", { name: turnOnName }));
    expect(
      await screen.findByText(/Notifications were not turned on/),
    ).toBeTruthy();
    change("denied");
    expect(
      await screen.findByText(/Notifications are blocked for this site/),
    ).toBeTruthy();
    expect(screen.queryByText(/Notifications were not turned on/)).toBeNull();
    expect(screen.queryByRole("button", { name: turnOnName })).toBeNull();
  });

  test("clears a dismissed opt-in warning after the user allows the site", async () => {
    const { env, change } = watchedEnvironment("default", "default");
    renderSettings(env);
    await click(await screen.findByRole("button", { name: turnOnName }));
    expect(
      await screen.findByText(/Notifications were not turned on/),
    ).toBeTruthy();
    change("granted");
    await waitFor(() => {
      expect(screen.queryByText(/Notifications were not turned on/)).toBeNull();
    });
    expect(screen.getByRole("button", { name: turnOnName })).toBeTruthy();
  });

  test("stops watching the permission when the page closes", async () => {
    const { env, listeners } = watchedEnvironment("default");
    const view = renderSettings(env);
    await screen.findByRole("button", { name: turnOnName });
    expect(listeners.size).toBe(1);
    view.unmount();
    expect(listeners.size).toBe(0);
  });

  test("does not watch the permission in an unsupported browser", async () => {
    let watched = 0;
    renderSettings({
      hasPushManager: false,
      notification: undefined,
      serviceWorker: undefined,
      watchPermission: () => {
        watched++;
        return () => {};
      },
    });
    expect(
      await screen.findByText(/does not support notifications/),
    ).toBeTruthy();
    expect(watched).toBe(0);
  });
});
