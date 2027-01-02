// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { AgentVersionPolicyMode } from "@delino/ownsand-protos/v1/common_pb";
import {
  DeviceService,
  type GetAgentVersionPolicyResponse,
  type UpdateAgentVersionPolicyRequest,
} from "@delino/ownsand-protos/v1/device_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings`;
const WAIT = { timeout: 10_000 };
const PIN = "Pin a version";
const HOLD = "Hold updates";
const DEFAULT = "Follow the default version";
const VERSION_ERROR = "Enter the agent version to pin, for example 1.4.2.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
  rs.useRealTimers();
});

function controlPlane() {
  const mock = createMockTransport();
  const server = createClient(DeviceService, mock);
  const readPolicy = DeviceService.method.getAgentVersionPolicy;
  const emptyPolicy = createRouterTransport((router) =>
    router.rpc(readPolicy, () => ({})),
  );
  const state = {
    omitPolicy: false,
    failReadback: false,
    failSaves: false,
    // The next policy read is answered with this older snapshot, as a read
    // that began before a save committed would be.
    staleRead: undefined as GetAgentVersionPolicyResponse | undefined,
    staleReads: 0,
    // While set, a save request waits before the server applies it.
    holdBeforeSave: undefined as Promise<void> | undefined,
    // While set, a save response is held after the server applied the save.
    holdSaves: undefined as Promise<void> | undefined,
    saves: [] as UpdateAgentVersionPolicyRequest[],
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === readPolicy.name && state.omitPolicy) {
        return emptyPolicy.unary(method, ...rest);
      }
      if (method.name === readPolicy.name && state.failReadback) {
        throw new ConnectError("the policy readback failed", Code.Unavailable);
      }
      if (method.name === "UpdateAgentVersionPolicy") {
        state.saves.push(rest[3] as UpdateAgentVersionPolicyRequest);
        if (state.failSaves) {
          throw new ConnectError("the save failed", Code.Unavailable);
        }
      }
      if (method.name === "UpdateAgentVersionPolicy" && state.holdBeforeSave) {
        await state.holdBeforeSave;
      }
      const response = await mock.unary(method, ...rest);
      if (method.name === "UpdateAgentVersionPolicy" && state.holdSaves) {
        await state.holdSaves;
      }
      if (method.name === readPolicy.name && state.staleRead !== undefined) {
        const stale = state.staleRead;
        state.staleRead = undefined;
        state.staleReads += 1;
        return { ...response, message: stale } as unknown as typeof response;
      }
      return response;
    },
  };
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });

  const serverChange = (mode: AgentVersionPolicyMode, pinnedVersion = "") =>
    server.updateAgentVersionPolicy({
      organizationId: MOCK_IDS.acme,
      mode,
      pinnedVersion,
    });

  const refresh = async () => {
    await act(async () => {
      await queryClient.invalidateQueries();
    });
  };

  return {
    render: () => renderConsole(SETTINGS, { transport, queryClient }),
    refresh,
    server,
    serverChange,
    state,
  };
}

const selected = (label: string) =>
  screen.getByRole("radio", { name: label }).getAttribute("aria-checked");
const input = () => screen.getByLabelText("Pinned version") as HTMLInputElement;
const saveButton = () =>
  screen.getByRole("button", { name: "Save policy" }) as HTMLButtonElement;

async function selectMode(label: string) {
  await act(async () => {
    fireEvent.click(screen.getByRole("radio", { name: label }));
  });
}

async function editVersion(version: string) {
  await act(async () => {
    fireEvent.input(input(), { target: { value: version } });
    fireEvent.blur(input());
  });
}

async function save() {
  await act(async () => {
    fireEvent.click(saveButton());
  });
}

async function openSection(name: string) {
  await act(async () => {
    fireEvent.click(screen.getByRole("radio", { name }));
  });
}

const openBilling = () => openSection("Billing & Usage");
const openGeneral = () => openSection("General & Policy");

describe("agent version policy during a refresh", () => {
  test("hides the editor until the response includes a policy", async () => {
    const { render, refresh, serverChange, state } = controlPlane();
    state.omitPolicy = true;
    render();

    await screen.findByText(
      "Agent version policy details are unavailable.",
      {},
      WAIT,
    );
    const policy = within(
      screen.getByRole("region", { name: "Agent version policy" }),
    );
    expect(policy.queryAllByRole("radio")).toHaveLength(0);
    expect(policy.queryByRole("button", { name: "Save policy" })).toBeNull();

    await serverChange(AgentVersionPolicyMode.PIN, "1.4.2");
    state.omitPolicy = false;
    await refresh();
    await screen.findByRole("button", { name: "Save policy" }, WAIT);
    expect(
      policy.queryByText("Agent version policy details are unavailable."),
    ).toBeNull();
    expect(selected(PIN)).toBe("true");
    expect(input().value).toBe("1.4.2");
    expect(state.saves).toHaveLength(0);
  });

  test(
    "focuses the invalid pinned version after each blank save",
    async () => {
      const { render, state } = controlPlane();
      render();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await selectMode(PIN);
      expect(document.activeElement).not.toBe(input());

      await save();
      expect(input().getAttribute("aria-invalid")).toBe("true");
      expect(document.activeElement).toBe(input());
      expect(state.saves).toHaveLength(0);

      // A repeated attempt leaves the state as it is and still moves the focus.
      saveButton().focus();
      await save();
      expect(document.activeElement).toBe(input());
      expect(state.saves).toHaveLength(0);

      // Typing and a later render keep the focus where the user put it.
      await editVersion("1.4.2");
      saveButton().focus();
      await act(async () => {
        await Promise.resolve();
      });
      expect(document.activeElement).toBe(saveButton());
    },
    2 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keeps both edited values, sends them on save and clears the saved draft",
    async () => {
      const { render, refresh, serverChange, state } = controlPlane();
      render();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await selectMode(PIN);
      await editVersion(" 1.4.2 ");

      await serverChange(AgentVersionPolicyMode.HOLD);
      await refresh();
      await screen.findByText(/^Last changed /, {}, WAIT);
      expect(selected(PIN)).toBe("true");
      expect(input().value).toBe(" 1.4.2 ");
      expect(state.saves).toHaveLength(0);

      await save();
      await screen.findByText("Agent version policy saved.", {}, WAIT);
      expect(state.saves).toHaveLength(1);
      expect(state.saves[0]).toMatchObject({
        mode: AgentVersionPolicyMode.PIN,
        pinnedVersion: "1.4.2",
      });
      await waitFor(() => expect(input().value).toBe("1.4.2"), WAIT);
      expect(saveButton().disabled).toBe(false);

      await serverChange(AgentVersionPolicyMode.PIN, "2.0.0");
      await refresh();
      await waitFor(() => expect(input().value).toBe("2.0.0"), WAIT);
      await serverChange(AgentVersionPolicyMode.HOLD);
      await refresh();
      await waitFor(() => expect(selected(HOLD)).toBe("true"), WAIT);
    },
    6 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "follows successive server policies while the form is untouched",
    async () => {
      const { render, refresh, serverChange } = controlPlane();
      render();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);

      await serverChange(AgentVersionPolicyMode.PIN, "2.0.0");
      await refresh();
      await waitFor(() => {
        expect(selected(PIN)).toBe("true");
        expect(input().value).toBe("2.0.0");
      }, WAIT);

      await serverChange(AgentVersionPolicyMode.FOLLOW_DEFAULT);
      await refresh();
      await waitFor(() => {
        expect(selected(DEFAULT)).toBe("true");
        expect(screen.queryByLabelText("Pinned version")).toBeNull();
      }, WAIT);
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keeps a mode edit and updates the untouched version and its validation",
    async () => {
      const { render, refresh, serverChange, state } = controlPlane();
      const invalidVersionInput = () =>
        screen.queryByRole("textbox", {
          name: "Pinned version",
          description: (description) => description.includes(VERSION_ERROR),
        });
      render();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await selectMode(PIN);
      await save();
      expect(invalidVersionInput()).toBe(input());
      expect(state.saves).toHaveLength(0);

      await serverChange(AgentVersionPolicyMode.HOLD);
      await refresh();
      await screen.findByText(/^Last changed /, {}, WAIT);
      expect(selected(PIN)).toBe("true");
      expect(input().value).toBe("");
      expect(invalidVersionInput()).toBe(input());

      await serverChange(AgentVersionPolicyMode.PIN, "2.0.0");
      await refresh();
      await waitFor(() => expect(input().value).toBe("2.0.0"), WAIT);
      expect(invalidVersionInput()).toBeNull();

      await editVersion("");
      expect(invalidVersionInput()).toBeNull();
      await save();
      expect(invalidVersionInput()).toBe(input());
      await editVersion("1.4.2");
      expect(invalidVersionInput()).toBeNull();
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "follows an untouched mode and keeps an edited version when pinning returns",
    async () => {
      const { render, refresh, serverChange } = controlPlane();
      await serverChange(AgentVersionPolicyMode.PIN, "2.0.0");
      render();
      await screen.findByLabelText("Pinned version", {}, WAIT);
      await editVersion("1.4.2");

      await serverChange(AgentVersionPolicyMode.HOLD);
      await refresh();
      await waitFor(() => {
        expect(selected(HOLD)).toBe("true");
        expect(screen.queryByLabelText("Pinned version")).toBeNull();
      }, WAIT);

      await serverChange(AgentVersionPolicyMode.PIN, "3.0.0");
      await refresh();
      await waitFor(() => {
        expect(selected(PIN)).toBe("true");
        expect(input().value).toBe("1.4.2");
      }, WAIT);
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "shows the confirmed policy when a successful save has a failed readback",
    async () => {
      const { render, state } = controlPlane();
      render();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await selectMode(PIN);
      await editVersion(" 1.4.2 ");

      state.failReadback = true;
      await save();
      await screen.findByText("Agent version policy saved.", {}, WAIT);
      expect(screen.getByText(/The last refresh failed/)).toBeTruthy();
      expect(selected(PIN)).toBe("true");
      expect(input().value).toBe("1.4.2");
      expect(saveButton().disabled).toBe(false);
    },
    2 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keeps the confirmed policy when a readback returns an older revision",
    async () => {
      const { render, refresh, server, serverChange, state } = controlPlane();
      await serverChange(AgentVersionPolicyMode.PIN, "1.0.0");
      await serverChange(AgentVersionPolicyMode.PIN, "1.1.0");
      await serverChange(AgentVersionPolicyMode.PIN, "1.2.3");
      const previous = await server.getAgentVersionPolicy({
        organizationId: MOCK_IDS.acme,
      });
      expect(previous.policy?.revision).toBe(3n);
      expect(previous.policy?.pinnedVersion).toBe("1.2.3");

      render();
      await waitFor(() => {
        expect(selected(PIN)).toBe("true");
        expect(input().value).toBe("1.2.3");
      }, WAIT);

      await editVersion("5.6.7");
      state.staleRead = previous;
      await save();
      await screen.findByText("Agent version policy saved.", {}, WAIT);

      expect(state.saves).toHaveLength(1);
      expect(state.saves[0]).toMatchObject({
        mode: AgentVersionPolicyMode.PIN,
        pinnedVersion: "5.6.7",
      });
      expect(state.staleReads).toBe(1);
      const confirmed = await server.getAgentVersionPolicy({
        organizationId: MOCK_IDS.acme,
      });
      expect(confirmed.policy?.revision).toBe(4n);
      expect(selected(PIN)).toBe("true");
      expect(input().value).toBe("5.6.7");
      expect(input().disabled).toBe(false);
      expect(saveButton().disabled).toBe(false);

      await serverChange(AgentVersionPolicyMode.PIN, "6.0.0");
      await refresh();
      await waitFor(() => expect(input().value).toBe("6.0.0"), WAIT);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  // The server never moves `update_time` back, so two commits can share it. A
  // frozen clock gives the mock the same time for both.
  // The server never moves `update_time` back, so two commits can share it. A
  // frozen clock gives the mock the same time for both.
  test.each([
    { name: "a later update time", sameTime: false },
    { name: "the same update time", sameTime: true },
  ])(
    "keeps a newer cached policy with $name when a delayed save response arrives",
    async ({ sameTime }) => {
      if (sameTime) rs.useFakeTimers({ toFake: ["Date"] });
      const { render, refresh, serverChange, state } = controlPlane();
      render();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await selectMode(PIN);
      await editVersion("1.4.2");

      let release: () => void = () => {};
      state.holdSaves = new Promise<void>((resolve) => {
        release = resolve;
      });
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);

      // Another admin changes the policy after the held save. The timestamps
      // have millisecond precision, so wait until the later change is newer.
      if (!sameTime) {
        await new Promise((resolve) => setTimeout(resolve, 20));
      }
      state.holdSaves = undefined;
      await serverChange(AgentVersionPolicyMode.HOLD);
      await refresh();
      await waitFor(
        () => expect(screen.queryByText(/^Last changed /)).not.toBeNull(),
        WAIT,
      );

      // The readback after the save fails, so the form shows the cached
      // policy. It must be the newer HOLD policy, not the delayed PIN reply.
      state.failReadback = true;
      await act(async () => {
        release();
      });
      await screen.findByText("Agent version policy saved.", {}, WAIT);
      expect(screen.getByText(/The last refresh failed/)).toBeTruthy();
      expect(selected(HOLD)).toBe("true");
      expect(screen.queryByLabelText("Pinned version")).toBeNull();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "shows the confirmed policy that has the update time of the cached one when the readback fails",
    async () => {
      rs.useFakeTimers({ toFake: ["Date"] });
      const { render, serverChange, state } = controlPlane();
      await serverChange(AgentVersionPolicyMode.HOLD);
      render();
      await screen.findByText(/^Last changed /, {}, WAIT);
      await selectMode(PIN);
      await editVersion("1.4.2");

      state.failReadback = true;
      await save();
      await screen.findByText("Agent version policy saved.", {}, WAIT);
      expect(screen.getByText(/The last refresh failed/)).toBeTruthy();
      expect(selected(PIN)).toBe("true");
      expect(input().value).toBe("1.4.2");
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keeps the draft through a failed save and another refresh for a retry",
    async () => {
      const { render, refresh, serverChange, state } = controlPlane();
      render();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await selectMode(PIN);
      await editVersion("1.4.2");

      state.failSaves = true;
      await save();
      await screen.findByText(
        "OwnSand is not available right now. Try again in a moment.",
        {},
        WAIT,
      );
      await waitFor(() => expect(saveButton().disabled).toBe(false), WAIT);
      expect(input().value).toBe("1.4.2");

      await serverChange(AgentVersionPolicyMode.HOLD);
      await refresh();
      await screen.findByText(/^Last changed /, {}, WAIT);
      expect(selected(PIN)).toBe("true");
      expect(input().value).toBe("1.4.2");

      state.failSaves = false;
      await save();
      await screen.findByText("Agent version policy saved.", {}, WAIT);
      expect(state.saves).toHaveLength(2);
      for (const request of state.saves) {
        expect(request).toMatchObject({
          mode: AgentVersionPolicyMode.PIN,
          pinnedVersion: "1.4.2",
        });
      }
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test.each([
    { name: "a leading nonbreaking space", pinned: "\u00a01.4.2" },
    { name: "a trailing nonbreaking space", pinned: "1.4.2\u00a0" },
  ])(
    "preserves a stored pin with $name when saving an untouched policy",
    async ({ pinned }) => {
      const { render, serverChange, state } = controlPlane();
      await serverChange(AgentVersionPolicyMode.PIN, pinned);
      render();
      await screen.findByRole("radio", { name: PIN }, WAIT);
      expect(selected(PIN)).toBe("true");
      expect(input().value).toBe(pinned);

      await save();
      await screen.findByText("Agent version policy saved.", {}, WAIT);
      expect(state.saves).toHaveLength(1);
      expect(state.saves[0]?.pinnedVersion).toBe(pinned);
      expect(input().value).toBe(pinned);
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("agent version policy across settings sections", () => {
  test(
    "keeps the unsaved mode and version while another section is open",
    async () => {
      const { render, state } = controlPlane();
      render();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await selectMode(PIN);
      await editVersion("1.2.3");

      await openBilling();
      await screen.findByRole("heading", { name: "Billing" }, WAIT);
      expect(screen.queryByLabelText("Pinned version")).toBeNull();
      await openGeneral();

      expect(selected(PIN)).toBe("true");
      expect(input().value).toBe("1.2.3");
      expect(state.saves).toHaveLength(0);
    },
    2 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keeps one pending save while another section is open",
    async () => {
      const { render, state } = controlPlane();
      render();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await selectMode(PIN);
      await editVersion("1.2.3");

      let release: () => void = () => {};
      state.holdSaves = new Promise<void>((resolve) => {
        release = resolve;
      });
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);

      await openBilling();
      await openGeneral();
      expect(input().value).toBe("1.2.3");
      expect(input().disabled).toBe(true);
      await waitFor(() => expect(saveButton().disabled).toBe(true), WAIT);
      await save();
      expect(state.saves).toHaveLength(1);

      // The save finishes while the form is not shown.
      await openBilling();
      await act(async () => {
        release();
      });
      await screen.findByText("Agent version policy saved.", {}, WAIT);
      await openGeneral();
      await waitFor(() => expect(saveButton().disabled).toBe(false), WAIT);
      expect(input().value).toBe("1.2.3");
      expect(state.saves).toHaveLength(1);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "drops the unsaved values when the user leaves Settings",
    async () => {
      const { render } = controlPlane();
      render();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await selectMode(PIN);
      await editVersion("1.2.3");

      await act(async () => {
        fireEvent.click(screen.getByRole("link", { name: "Members" }));
      });
      await screen.findByRole("heading", { name: "Members" }, WAIT);
      await act(async () => {
        fireEvent.click(screen.getByRole("link", { name: "Settings" }));
      });

      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      expect(selected(DEFAULT)).toBe("true");
      expect(screen.queryByLabelText("Pinned version")).toBeNull();
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("agent version policy across navigation", () => {
  test(
    "keeps one pending save disabled after leaving Settings and returning",
    async () => {
      const { render, serverChange, state } = controlPlane();
      await serverChange(AgentVersionPolicyMode.PIN, "1.0.0");
      render();
      await screen.findByRole("radio", { name: PIN }, WAIT);
      await waitFor(() => expect(input().value).toBe("1.0.0"), WAIT);
      await editVersion("1.0.1");

      let release: () => void = () => {};
      state.holdBeforeSave = new Promise<void>((resolve) => {
        release = resolve;
      });
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);

      // Leave Settings and return in the same organization. The return
      // discards the draft but keeps the form locked until the save settles.
      await act(async () => {
        fireEvent.click(screen.getByRole("link", { name: "Devices" }));
      });
      await screen.findByRole("heading", { level: 1, name: "Devices" }, WAIT);
      await act(async () => {
        fireEvent.click(screen.getByRole("link", { name: "Settings" }));
      });
      await screen.findByRole("radio", { name: PIN }, WAIT);
      expect(input().value).toBe("1.0.0");
      expect(input().disabled).toBe(true);
      expect(saveButton().disabled).toBe(true);

      // Even a form submission that bypasses the disabled controls sends
      // nothing while the first save is pending.
      await act(async () => {
        fireEvent.submit(input().closest("form")!);
      });
      expect(state.saves).toHaveLength(1);

      await act(async () => {
        release();
      });
      await screen.findByText("Agent version policy saved.", {}, WAIT);
      await waitFor(() => expect(input().value).toBe("1.0.1"), WAIT);
      await waitFor(() => {
        expect(input().disabled).toBe(false);
        expect(saveButton().disabled).toBe(false);
      }, WAIT);
      expect(state.saves).toHaveLength(1);
      expect(state.saves[0]).toMatchObject({
        mode: AgentVersionPolicyMode.PIN,
        pinnedVersion: "1.0.1",
      });
    },
    6 * WAIT.timeout + TEST_SETUP_MS,
  );
});
