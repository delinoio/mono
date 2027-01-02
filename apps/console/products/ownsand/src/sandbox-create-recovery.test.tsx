// SPDX-License-Identifier: Apache-2.0
// Recovery of a create request whose dialog was dismissed before its outcome.
import { create } from "@bufbuild/protobuf";
import { createConnectQueryKey } from "@connectrpc/connect-query";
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
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import type { Transport } from "@connectrpc/connect";
import {
  BillingPhase,
  BillingService,
  type GetBillingStatusResponse,
} from "@delino/ownsand-protos/v1/billing_pb";
import {
  BaseImage,
  BillingReason,
  ErrorCode,
  ErrorDetailSchema,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type CreateSandboxRequest,
  type CreateSandboxResponse,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { createQueryClient } from "./api.ts";
import { ACCOUNTS_URL } from "./config.ts";
import englishMessages from "../i18n/messages/en.json";
import germanMessages from "../i18n/messages/de.json";
import koreanMessages from "../i18n/messages/ko.json";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import {
  MOCK_IDS,
  MockBillingState,
  createMockTransport,
} from "./mock/mock-api.ts";
import {
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
  TEST_SETUP_MS,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  document.documentElement.lang = "en";
});

const SANDBOXES = `/orgs/${MOCK_IDS.acme}/sandboxes`;
const RESERVATION_MS = 24 * 60 * 60 * 1000;

/** How the reply of one CreateSandbox call ends after the mock handled it. */
type Reply = (error?: Error) => void;

/**
 * Lets the mock handle every CreateSandbox call, so a reservation is made,
 * and holds each reply until the test ends it with `replies[n]`. Passing an
 * error loses the reply.
 */
function holdCreateReplies(rejections: ReadonlyMap<number, Error> = new Map()) {
  const { transport: base, seen } = holdingTransport([]);
  const requests: CreateSandboxRequest[] = [];
  const sandboxIds: string[] = [];
  const replies: Reply[] = [];
  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      if (method.name !== "CreateSandbox") return base.unary(method, ...args);
      requests.push(args[3] as CreateSandboxRequest);
      const rejection = rejections.get(requests.length - 1);
      if (rejection) throw rejection;
      const handled = base.unary(method, ...args);
      await handled.then(
        ({ message }) => {
          const { sandbox } = message as unknown as CreateSandboxResponse;
          sandboxIds.push(sandbox!.sandboxId);
        },
        // The held reply reports the rejection below.
        () => {},
      );
      const error = await new Promise<Error | undefined>((resolve) => {
        replies.push(resolve);
      });
      if (error !== undefined) throw error;
      return handled;
    },
  };
  onFixtureTeardown(() => {
    for (const reply of replies)
      reply(new ConnectError("ended", Code.Canceled));
  });
  const reserved = async (label: string) => {
    const list = await createClient(SandboxService, base).listSandboxes({
      organizationId: MOCK_IDS.acme,
    });
    return list.sandboxes.filter((sandbox) => sandbox.labels.team === label);
  };
  return { transport, requests, sandboxIds, replies, reserved, seen };
}

const lost = () => new ConnectError("Response lost", Code.Unavailable);

function createDialog() {
  return screen.queryByRole("dialog", { name: "Create a sandbox" });
}

async function openForm() {
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }),
    );
  });
  return within(
    await screen.findByRole("dialog", { name: "Create a sandbox" }),
  );
}

async function click(dialog: ReturnType<typeof within>, name: string) {
  await act(async () => {
    fireEvent.click(
      dialog.getByRole("button", {
        name:
          name === "Review earlier request" ? /Review earlier request/ : name,
      }),
    );
  });
}

async function cancel(dialog: ReturnType<typeof within>) {
  await click(dialog, "Cancel");
  await settle();
  expect(createDialog()).toBeNull();
}

function typeLabels(dialog: ReturnType<typeof within>, value: string) {
  return act(async () => {
    fireEvent.input(dialog.getByLabelText("Labels"), { target: { value } });
  });
}

function typeNumber(
  dialog: ReturnType<typeof within>,
  label: string,
  value: string,
) {
  return act(async () => {
    fireEvent.input(dialog.getByLabelText(label), { target: { value } });
  });
}

/** Submits a create for `team` and dismisses the dialog while it is pending. */
async function submitAndDismiss(team: string) {
  const dialog = await openForm();
  await typeLabels(dialog, `team=${team}`);
  await click(dialog, "Create");
  await settle();
  await cancel(dialog);
}

async function end(reply: Reply | undefined, error?: Error) {
  await act(async () => reply!(error));
  await settle();
}

const EARLIER = /The result of an earlier request .* was never confirmed/;
const EARLIER_EXPIRED = /An earlier request .* its retry window has ended/;

describe("create sandbox recovery after dismissal", () => {
  for (const outcome of ["confirmed", "lost"] as const) {
    test(`replaces a pending device inventory after a ${outcome} create reply`, async () => {
      const api = holdCreateReplies();
      let releaseInventory!: () => void;
      const inventoryGate = new Promise<void>((resolve) => {
        releaseInventory = resolve;
      });
      onFixtureTeardown(releaseInventory);
      const transport: Transport = {
        ...api.transport,
        async unary(method, ...args) {
          const response = await api.transport.unary(method, ...args);
          if (method.name === "ListDevices" && api.seen.ListDevices === 1) {
            // Hold the response so it still contains the pre-create allocation.
            await inventoryGate;
          }
          return response;
        },
      };
      renderConsole(SANDBOXES, { transport, queryClient: createQueryClient() });
      await submitAndDismiss("allocation");
      expect(api.seen.ListDevices).toBe(1);
      expect(api.sandboxIds).toHaveLength(1);
      await end(api.replies[0], outcome === "lost" ? lost() : undefined);
      await act(async () => releaseInventory());
      await settle();
      await act(async () => {
        fireEvent.click(screen.getByRole("link", { name: "Devices" }));
      });
      const device = await screen.findByRole("link", { name: "build-box-1" });
      const row = within(device.closest("tr")!);
      expect(api.seen.ListDevices).toBe(2);
      expect(row.getByText("12 of 24 (16 × 1.5)")).toBeTruthy();
      expect(row.getByText("24 GiB of 64 GiB")).toBeTruthy();
      expect(row.getByText("100 of 500 GiB")).toBeTruthy();
      expect(api.requests).toHaveLength(1);
    });
  }

  test("distinguishes two unresolved requests with the same source and send time", async () => {
    const api = holdCreateReplies();
    const wallStart = Date.now();
    const wall = rs.spyOn(Date, "now").mockReturnValue(wallStart);
    try {
      renderConsole(SANDBOXES, { transport: api.transport });

      let dialog = await openForm();
      await typeLabels(dialog, "team=first");
      await click(dialog, "Create");
      await settle();
      await end(api.replies[0], lost());
      await cancel(dialog);

      dialog = await openForm();
      await typeLabels(dialog, "team=second");
      await click(dialog, "Create");
      await settle();
      await end(api.replies[1], lost());
      await cancel(dialog);

      dialog = await openForm();
      const firstId = api.requests[0]!.idempotencyKey;
      const secondId = api.requests[1]!.idempotencyKey;
      expect(firstId).not.toBe(secondId);
      expect(
        dialog.getByText(`Labels: team=first. Request ID: ${firstId}.`),
      ).toBeTruthy();
      expect(
        dialog.getByText(`Labels: team=second. Request ID: ${secondId}.`),
      ).toBeTruthy();
      expect(
        dialog.getByRole("button", {
          name: `Review earlier request ${firstId}`,
        }),
      ).toBeTruthy();
      expect(
        dialog.getByRole("button", {
          name: `Review earlier request ${secondId}`,
        }),
      ).toBeTruthy();

      await click(dialog, `Review earlier request ${firstId}`);
      expect(dialog.getByLabelText<HTMLTextAreaElement>("Labels").value).toBe(
        "team=first",
      );
    } finally {
      wall.mockRestore();
    }
  });

  test("replays the original request and key after the reply was lost", async () => {
    const api = holdCreateReplies();
    renderConsole(SANDBOXES, { transport: api.transport });
    await submitAndDismiss("recover");
    await end(api.replies[0], lost());

    const dialog = await openForm();
    // The new draft stays untouched until the user asks for the request.
    expect(dialog.getByText(EARLIER)).toBeTruthy();
    expect(dialog.queryByRole("alert")).toBeNull();
    const labels = dialog.getByLabelText<HTMLTextAreaElement>("Labels");
    expect(labels.value).toBe("");
    expect(labels.disabled).toBe(false);

    await click(dialog, "Review earlier request");
    expect(document.activeElement?.textContent).toContain(
      "The sandbox may have been created.",
    );
    expect(labels.value).toBe("team=recover");
    expect(labels.disabled).toBe(true);
    expect(dialog.queryByText(EARLIER)).toBeNull();
    await click(dialog, "Retry original request");
    await settle();
    await end(api.replies[1]);

    expect(api.requests).toEqual([api.requests[0], api.requests[0]]);
    expect(api.sandboxIds).toEqual([api.sandboxIds[0], api.sandboxIds[0]]);
    expect(await api.reserved("recover")).toHaveLength(1);
    expect(window.location.pathname).toBe(`${SANDBOXES}/${api.sandboxIds[0]}`);
  });

  test("shows the saved resources while reviewing over invalid draft values", async () => {
    const api = holdCreateReplies();
    renderConsole(SANDBOXES, { transport: api.transport });
    await submitAndDismiss("resources");
    await end(api.replies[0], lost());

    const dialog = await openForm();
    await typeNumber(dialog, "vCPUs", "0");
    await typeNumber(dialog, "Memory (MiB)", "-1");
    await typeNumber(dialog, "Maximum TTL (hours)", "999");

    await click(dialog, "Review earlier request");
    const vcpus = dialog.getByLabelText<HTMLInputElement>("vCPUs");
    const memory = dialog.getByLabelText<HTMLInputElement>("Memory (MiB)");
    const maxTtl = dialog.getByLabelText<HTMLInputElement>(
      "Maximum TTL (hours)",
    );
    expect([vcpus.value, memory.value, maxTtl.value]).toEqual([
      "2",
      "4,096",
      "24",
    ]);
    expect([vcpus.disabled, memory.disabled, maxTtl.disabled]).toEqual([
      true,
      true,
      true,
    ]);

    await click(dialog, "Back to draft");
    expect([vcpus.value, memory.value, maxTtl.value]).toEqual([
      "0",
      "-1",
      "999",
    ]);
    await click(dialog, "Review earlier request");
    await click(dialog, "Retry original request");
    await settle();
    await end(api.replies[1]);
    expect(api.requests).toEqual([api.requests[0], api.requests[0]]);
    const resources = api.requests[0]!.resources;
    expect(resources?.vcpuCount).toBe(2);
    expect(resources?.memoryMib).toBe(4096n);
    expect(api.requests[0]!.maxTtl?.seconds).toBe(24n * 3600n);
  });

  test("returns from the reviewed request to the intact draft", async () => {
    const api = holdCreateReplies();
    renderConsole(SANDBOXES, { transport: api.transport });
    await submitAndDismiss("review");
    await end(api.replies[0], lost());

    const dialog = await openForm();
    await typeLabels(dialog, "draft=hello");
    const labels = dialog.getByLabelText<HTMLTextAreaElement>("Labels");
    await click(dialog, "Review earlier request");
    expect(labels.value).toBe("team=review");
    await click(dialog, "Back to draft");

    expect(labels.value).toBe("draft=hello");
    expect(labels.disabled).toBe(false);
    expect(dialog.getByText(EARLIER)).toBeTruthy();
    expect(document.activeElement).toBe(
      dialog.getByRole("button", {
        name: `Review earlier request ${api.requests[0]!.idempotencyKey}`,
      }),
    );
    expect(dialog.queryByRole("button", { name: "Back to draft" })).toBeNull();
    expect(dialog.getByRole("button", { name: "Create" })).toBeTruthy();
    expect(api.requests).toHaveLength(1);

    // The saved request stays reviewable, and a replay has no way back while
    // it is in flight.
    await click(dialog, "Review earlier request");
    await click(dialog, "Retry original request");
    await settle();
    expect(dialog.queryByRole("button", { name: "Back to draft" })).toBeNull();
    await end(api.replies[1], lost());
    await click(dialog, "Back to draft");
    expect(labels.value).toBe("draft=hello");
  });

  test("keeps the request across pages, only for its organization", async () => {
    const api = holdCreateReplies();
    renderConsole(SANDBOXES, { transport: api.transport });
    await submitAndDismiss("elsewhere");
    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Devices" }));
    });
    await settle();
    await end(api.replies[0], lost());

    const otherOrganization = `/orgs/${MOCK_IDS.northwind}/sandboxes`;
    await act(async () => {
      window.history.pushState(null, "", otherOrganization);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await settle();
    const other = await openForm();
    expect(other.queryByText(EARLIER)).toBeNull();
    await cancel(other);

    await act(async () => {
      window.history.pushState(null, "", SANDBOXES);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await settle();
    const dialog = await openForm();
    await click(dialog, "Review earlier request");
    await click(dialog, "Retry original request");
    await settle();
    await end(api.replies[1]);
    expect(api.requests).toEqual([api.requests[0], api.requests[0]]);
    expect(await api.reserved("elsewhere")).toHaveLength(1);
  });

  test("keeps a newer draft when the late outcome is uncertain", async () => {
    const api = holdCreateReplies();
    renderConsole(SANDBOXES, { transport: api.transport });
    await submitAndDismiss("older");
    const dialog = await openForm();
    await typeLabels(dialog, "team=newer");
    expect(dialog.queryByText(EARLIER)).toBeNull();
    expect(screen.queryByText("team=older")).toBeNull();

    await end(api.replies[0], lost());
    // The list shows the committed sandbox without a reload or another create.
    expect(screen.getByText("team=older")).toBeTruthy();
    expect(api.requests).toHaveLength(1);
    expect(window.location.pathname).toBe(SANDBOXES);
    expect(dialog.getByText(EARLIER)).toBeTruthy();
    expect(dialog.queryByRole("alert")).toBeNull();
    expect(dialog.getByLabelText<HTMLTextAreaElement>("Labels").value).toBe(
      "team=newer",
    );

    // The newer draft is its own request with its own key.
    await click(dialog, "Create");
    await settle();
    await end(api.replies[1]);
    expect(api.requests[1]?.idempotencyKey).not.toBe(
      api.requests[0]?.idempotencyKey,
    );
    expect(api.requests[1]?.labels).toEqual({ team: "newer" });
    // The newer success does not forget the earlier request.
    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Sandboxes" }));
    });
    await settle();
    expect((await openForm()).getByText(EARLIER)).toBeTruthy();
  });

  test("leaves the draft and the route alone after a late success", async () => {
    const api = holdCreateReplies();
    renderConsole(SANDBOXES, { transport: api.transport });
    await submitAndDismiss("late-success");
    const dialog = await openForm();
    await typeLabels(dialog, "team=newer");

    await end(api.replies[0]);
    expect(window.location.pathname).toBe(SANDBOXES);
    expect(createDialog()).not.toBeNull();
    expect(dialog.getByLabelText<HTMLTextAreaElement>("Labels").value).toBe(
      "team=newer",
    );
    expect(dialog.queryByText(EARLIER)).toBeNull();
    expect(screen.getByText("team=late-success")).toBeTruthy();
  });

  test("forgets a request that the service rejected after dismissal", async () => {
    const api = holdCreateReplies();
    renderConsole(SANDBOXES, { transport: api.transport });
    await submitAndDismiss("rejected");
    const listReads = api.seen.ListSandboxes;
    await end(
      api.replies[0],
      new ConnectError("Change the team label.", Code.InvalidArgument),
    );
    // A rejection reserves nothing, so the list is not read again.
    expect(api.seen.ListSandboxes).toBe(listReads);

    const dialog = await openForm();
    expect(dialog.queryByText(EARLIER)).toBeNull();
    expect(dialog.queryByText("Change the team label.")).toBeNull();
    await typeLabels(dialog, "team=corrected");
    await click(dialog, "Create");
    await settle();
    expect(api.requests[1]?.idempotencyKey).not.toBe(
      api.requests[0]?.idempotencyKey,
    );
  });

  test("shows the reason of a rejected replay with the uncertainty notice", async () => {
    const api = holdCreateReplies(
      new Map([
        [1, new ConnectError("Change the team label.", Code.InvalidArgument)],
      ]),
    );
    renderConsole(SANDBOXES, { transport: api.transport });
    await submitAndDismiss("rejected-replay");
    await end(api.replies[0], lost());

    const dialog = await openForm();
    await click(dialog, "Review earlier request");
    await click(dialog, "Retry original request");
    await settle();

    const alert = dialog.getByRole("alert");
    expect(alert.textContent).toContain("The sandbox may have been created.");
    expect(alert.textContent).toContain("Change the team label.");
    expect(dialog.getByLabelText<HTMLTextAreaElement>("Labels").disabled).toBe(
      true,
    );
    expect(api.requests).toEqual([api.requests[0], api.requests[0]]);

    // A later replay outcome clears the previous reason.
    await click(dialog, "Retry original request");
    await settle();
    await end(api.replies[1]);
    expect(createDialog()).toBeNull();
  });

  test("keeps the uncertain request and links the billing reason of a rejected replay", async () => {
    const allowed = createMockTransport();
    const blocked = createMockTransport({
      billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
    });
    const serverMessage = "the control plane billing message";
    const billingRejection = () =>
      new ConnectError(serverMessage, Code.ResourceExhausted, undefined, [
        {
          desc: ErrorDetailSchema,
          value: create(ErrorDetailSchema, {
            code: ErrorCode.RESOURCE_EXHAUSTED,
            message: serverMessage,
            billingReason: BillingReason.ACCOUNT_REQUIRED,
          }),
        },
      ]);
    let blockedStatus = false;
    let statusReads = 0;
    let createCalls = 0;
    const requests: CreateSandboxRequest[] = [];
    const transport: Transport = {
      ...allowed,
      async unary(method, ...rest) {
        if (method.name === "GetBillingStatus") {
          statusReads += 1;
          return (blockedStatus ? blocked : allowed).unary(method, ...rest);
        }
        if (method.name === "CreateSandbox") {
          requests.push(rest[3] as CreateSandboxRequest);
          createCalls += 1;
          if (createCalls === 1 || createCalls === 3) {
            throw billingRejection();
          }
          throw new ConnectError("internal", Code.Internal);
        }
        return allowed.unary(method, ...rest);
      },
    };
    const { queryClient } = renderConsole(SANDBOXES, { transport });
    const expectBillingPhase = async (phase: BillingPhase) => {
      await waitFor(() => {
        const status = queryClient.getQueryCache().find({
          queryKey: createConnectQueryKey({
            schema: BillingService.method.getBillingStatus,
            cardinality: "finite",
          }),
          exact: false,
        })?.state.data as GetBillingStatusResponse | undefined;
        expect(status?.billing?.phase).toBe(phase);
      }, WAIT);
    };
    await screen.findByRole("button", { name: "Create sandbox" }, WAIT);
    await waitFor(() => expect(statusReads).toBe(1), WAIT);
    await settle();

    // Control: a first submission shows the reason and one billing link.
    blockedStatus = true;
    const dialog = await openForm();
    await typeLabels(dialog, "team=control");
    await click(dialog, "Create");
    await settle();
    const controlAlert = dialog.getByRole("alert");
    expect(controlAlert.textContent).toContain(
      "No billing account is linked to this organization.",
    );
    expect(controlAlert.textContent).not.toContain(serverMessage);
    expect(
      within(controlAlert)
        .getAllByRole("link")
        .map((link) => link.getAttribute("href")),
    ).toEqual([ACCOUNTS_URL]);
    await expectBillingPhase(BillingPhase.BLOCKED);

    // Restore the allowed status, then start a new uncertain request.
    blockedStatus = false;
    await act(async () => {
      await queryClient.invalidateQueries({
        queryKey: createConnectQueryKey({
          schema: BillingService.method.getBillingStatus,
          cardinality: undefined,
        }),
      });
    });
    await expectBillingPhase(BillingPhase.ALLOWED);
    await typeLabels(dialog, "team=replay");
    await click(dialog, "Create");
    await settle();
    expect(dialog.getByRole("alert").textContent).toContain(
      "The sandbox may have been created.",
    );
    expect(dialog.getByRole("alert").textContent).not.toContain(
      "No billing account is linked",
    );
    expect(requests).toHaveLength(2);
    expect(requests[1]!.idempotencyKey).not.toBe(requests[0]!.idempotencyKey);

    // A billing rejection of the replay keeps the request and shows the
    // localized reason and billing link in the locked dialog.
    blockedStatus = true;
    await click(dialog, "Retry original request");
    await settle();
    await expectBillingPhase(BillingPhase.BLOCKED);
    const alert = dialog.getByRole("alert");
    expect(alert.textContent).toContain("The sandbox may have been created.");
    expect(alert.textContent).toContain(
      "No billing account is linked to this organization.",
    );
    expect(alert.textContent).not.toContain(serverMessage);
    expect(
      within(alert)
        .getAllByRole("link")
        .map((link) => link.getAttribute("href")),
    ).toEqual([ACCOUNTS_URL]);
    expect(dialog.getByLabelText<HTMLTextAreaElement>("Labels").disabled).toBe(
      true,
    );
    expect(dialog.getByLabelText<HTMLTextAreaElement>("Labels").value).toBe(
      "team=replay",
    );
    expect(
      dialog.getByRole<HTMLButtonElement>("button", {
        name: "Retry original request",
      }).disabled,
    ).toBe(false);
    expect(requests).toHaveLength(3);
    expect(requests[2]!.idempotencyKey).toBe(requests[1]!.idempotencyKey);
  });

  test("keeps a replay that fails after another dismissal", async () => {
    const api = holdCreateReplies();
    renderConsole(SANDBOXES, { transport: api.transport });
    await submitAndDismiss("twice");
    await end(api.replies[0], lost());

    const first = await openForm();
    await click(first, "Review earlier request");
    await click(first, "Retry original request");
    await settle();
    await cancel(first);
    // The replay in flight is not offered again until it settles.
    const during = await openForm();
    expect(during.queryByText(EARLIER)).toBeNull();
    await cancel(during);
    // A rejected replay cannot rule out the first reservation.
    await end(
      api.replies[1],
      new ConnectError("Rejected", Code.InvalidArgument),
    );

    const second = await openForm();
    await click(second, "Review earlier request");
    await click(second, "Retry original request");
    await settle();
    await end(api.replies[2]);
    expect(api.requests).toEqual([
      api.requests[0],
      api.requests[0],
      api.requests[0],
    ]);
    expect(await api.reserved("twice")).toHaveLength(1);
  });

  test("does not show a newer draft rejection while reviewing an earlier request", async () => {
    const api = holdCreateReplies(
      new Map([
        [
          1,
          new ConnectError(
            "Wrong configuration for draft two",
            Code.InvalidArgument,
          ),
        ],
      ]),
    );
    renderConsole(SANDBOXES, { transport: api.transport });
    await submitAndDismiss("first");
    await end(api.replies[0], lost());

    const dialog = await openForm();
    await typeLabels(dialog, "team=second");
    await click(dialog, "Create");
    await settle();

    expect(dialog.getByRole("alert").textContent).toContain(
      "Wrong configuration for draft two",
    );
    await click(dialog, "Review earlier request");

    expect(dialog.getByLabelText<HTMLTextAreaElement>("Labels").value).toBe(
      "team=first",
    );
    expect(dialog.queryByText("Wrong configuration for draft two")).toBeNull();
    expect(dialog.getByRole("alert").textContent).toMatch(
      /sandbox may have been created/i,
    );
  });

  for (const clock of ["wall", "monotonic"] as const) {
    test(`sends no replay once the ${clock} deadline passed`, async () => {
      const api = holdCreateReplies();
      const wallStart = Date.now();
      const wall = rs.spyOn(Date, "now").mockReturnValue(wallStart);
      const monotonic = rs.spyOn(performance, "now").mockReturnValue(0);
      try {
        renderConsole(SANDBOXES, { transport: api.transport });
        await submitAndDismiss("expired");
        await end(api.replies[0], lost());

        if (clock === "wall") {
          wall.mockReturnValue(wallStart + RESERVATION_MS);
        } else {
          monotonic.mockReturnValue(RESERVATION_MS);
        }
        const dialog = await openForm();
        expect(dialog.getByText(EARLIER_EXPIRED)).toBeTruthy();
        expect(
          dialog.queryByRole("button", { name: /Review earlier request/ }),
        ).toBeNull();
        expect(
          dialog.queryByRole("button", { name: "Retry original request" }),
        ).toBeNull();
        expect(api.requests).toHaveLength(1);

        // The user was told once; the next opening is a plain new form.
        await cancel(dialog);
        const next = await openForm();
        expect(next.queryByText(EARLIER_EXPIRED)).toBeNull();
      } finally {
        wall.mockRestore();
        monotonic.mockRestore();
      }
    });
  }

  test("shows the expiry notice of a request hidden behind a later locked result", async () => {
    const api = holdCreateReplies();
    const wallStart = Date.now();
    const wall = rs.spyOn(Date, "now").mockReturnValue(wallStart);
    const monotonic = rs.spyOn(performance, "now").mockReturnValue(0);
    try {
      renderConsole(SANDBOXES, { transport: api.transport });

      // The first request stays in flight after the dialog is dismissed.
      let dialog = await openForm();
      await typeLabels(dialog, "team=first");
      await click(dialog, "Create");
      await settle();
      await cancel(dialog);

      // A minute later the second request opens its locked view.
      wall.mockReturnValue(wallStart + 60_000);
      monotonic.mockReturnValue(60_000);
      dialog = await openForm();
      await typeLabels(dialog, "team=second");
      await click(dialog, "Create");
      await settle();
      await end(api.replies[1], lost());
      await end(api.replies[0], lost());

      // Only the first request's retry window ends while the second locked
      // view stays open.
      wall.mockReturnValue(wallStart + RESERVATION_MS);
      monotonic.mockReturnValue(RESERVATION_MS);
      await cancel(dialog);

      const firstId = api.requests[0]!.idempotencyKey;
      const secondId = api.requests[1]!.idempotencyKey;
      dialog = await openForm();
      const expiredNotice = dialog.getByText(EARLIER_EXPIRED);
      expect(expiredNotice.textContent).toContain(
        "Check the sandbox list before creating another sandbox.",
      );
      expect(
        dialog.getByText(`Labels: team=first. Request ID: ${firstId}.`),
      ).toBeTruthy();
      expect(
        dialog.queryByRole("button", {
          name: `Review earlier request ${firstId}`,
        }),
      ).toBeNull();
      expect(
        dialog.getByRole("button", {
          name: `Review earlier request ${secondId}`,
        }),
      ).toBeTruthy();

      // The expiry notice shows once, and the later request stays reviewable.
      await cancel(dialog);
      dialog = await openForm();
      expect(dialog.queryByText(EARLIER_EXPIRED)).toBeNull();
      await click(dialog, `Review earlier request ${secondId}`);
      expect(dialog.getByLabelText<HTMLTextAreaElement>("Labels").value).toBe(
        "team=second",
      );
    } finally {
      wall.mockRestore();
      monotonic.mockRestore();
    }
  });

  test("ends the retry when the deadline passes in the reviewed request", async () => {
    const api = holdCreateReplies();
    const start = Date.now();
    const now = rs.spyOn(Date, "now").mockReturnValue(start);
    try {
      renderConsole(SANDBOXES, { transport: api.transport });
      await submitAndDismiss("cutoff");
      await end(api.replies[0], lost());
      const dialog = await openForm();
      await click(dialog, "Review earlier request");

      // The UI timer has not run. The submit handler must enforce expiry.
      now.mockReturnValue(start + RESERVATION_MS);
      await click(dialog, "Retry original request");
      expect(api.requests).toHaveLength(1);
      expect(dialog.getByText(/the retry window has ended/)).toBeTruthy();
      expect(
        dialog.getByRole<HTMLButtonElement>("button", {
          name: "Retry original request",
        }).disabled,
      ).toBe(true);
    } finally {
      now.mockRestore();
    }
  });
});

describe.each([
  { lang: "ko", option: "한국어", messages: koreanMessages },
  { lang: "de", option: "Deutsch", messages: germanMessages },
] as const)(
  "create sandbox earlier request notice language ($lang)",
  ({ lang, option, messages }) => {
    test(
      "translates the Linux base image in the earlier request notice",
      async () => {
        const api = holdCreateReplies(
          new Map([[0, new ConnectError("internal", Code.Internal)]]),
        );
        const initial = await loadInitialLanguage(["en"]);
        renderConsole(SANDBOXES, {
          transport: api.transport,
          wrap: (console) => (
            <I18nProvider initial={initial}>{console}</I18nProvider>
          ),
        });

        let dialog = await openForm();
        await typeLabels(dialog, "team=notice-language");
        await click(dialog, "Create");
        await settle();
        expect(api.requests).toHaveLength(1);
        expect(api.requests[0]!.source).toEqual({
          source: { case: "baseImage", value: BaseImage.LINUX },
        });
        const requestId = api.requests[0]!.idempotencyKey;
        await cancel(dialog);

        await act(async () => {
          fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
        });
        await act(async () => {
          fireEvent.click(
            await screen.findByRole("option", { name: option }, WAIT),
          );
        });
        const createButton = await screen.findByRole(
          "button",
          { name: messages["sandboxes.create"] },
          WAIT,
        );
        expect(document.documentElement.lang).toBe(lang);

        await act(async () => {
          fireEvent.click(createButton);
        });
        const dialogElement = await screen.findByRole(
          "dialog",
          { name: messages["sandboxes.createDialog.title"] },
          WAIT,
        );
        dialog = within(dialogElement);
        const translatedSource = messages["sandboxes.source.baseImage"].replace(
          "{image}",
          messages["labels.baseImage.linux"],
        );
        const englishSource = englishMessages[
          "sandboxes.source.baseImage"
        ].replace("{image}", englishMessages["labels.baseImage.linux"]);
        const notice = dialogElement.querySelector<HTMLElement>(
          `[data-attempt="${requestId}"]`,
        );
        expect(notice).not.toBeNull();
        expect(notice!.textContent).toContain(translatedSource);
        expect(notice!.textContent).not.toContain(englishSource);

        const draftSource = await dialog.findByRole(
          "combobox",
          { name: messages["sandboxes.createDialog.source"] },
          WAIT,
        );
        expect(draftSource.textContent).toContain(translatedSource);

        await act(async () => {
          fireEvent.click(
            dialog.getByRole("button", {
              name: messages["sandboxes.createDialog.reviewEarlier"].replace(
                "{requestId}",
                requestId,
              ),
            }),
          );
        });
        await settle();
        const reviewSource = dialog.getByRole("combobox", {
          name: messages["sandboxes.createDialog.source"],
        });
        expect(reviewSource.textContent).toContain(translatedSource);
      },
      4 * WAIT.timeout + TEST_SETUP_MS,
    );
  },
);
