// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
  settle,
  type,
} from "./test-support.tsx";

const ORG = MOCK_IDS.acme;
const SAVE_ERROR = "Something went wrong. Try again.";

let errorToast: ReturnType<typeof rs.spyOn>;

beforeEach(() => {
  toast.dismiss();
  beforeEachConsoleTest();
  errorToast = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  toast.dismiss();
  errorToast.mockRestore();
  await afterEachConsoleTest();
});

/**
 * Opens Settings for an organization whose confirmed limit is 5 and holds
 * every limit update until the test settles it.
 */
async function openLimitSettings() {
  const mock = createMockTransport({ fillAcmeRoster: false });
  const client = createClient(OrganizationService, mock);
  await client.updateOrganizationSettings({
    organizationId: ORG,
    settings: { maxDevSessionsPerUser: 5 },
    updateMask: { paths: ["max_dev_sessions_per_user"] },
  });
  const calls: { input: unknown; settle(error?: ConnectError): void }[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (
        method.name ===
        OrganizationService.method.updateOrganizationSettings.name
      ) {
        const error = await new Promise<ConnectError | undefined>((resolve) => {
          calls.push({ input: args[3], settle: resolve });
        });
        if (error) throw error;
      }
      return mock.unary(method, ...args);
    },
  };
  const queryClient = renderConsole(`/orgs/${ORG}/settings`, { transport });
  const input = await screen.findByRole<HTMLInputElement>("textbox", {
    name: "Limit per user",
  });
  expect(input.value).toBe("5");
  const save = screen.getByRole<HTMLButtonElement>("button", {
    name: "Save limit",
  });
  return {
    input,
    save,
    calls,
    queryClient,
    async startSave(limit: string) {
      await type(input, limit);
      await click(save);
      await waitFor(() => expect(calls).toHaveLength(1));
    },
    async reject(error: ConnectError) {
      await act(async () => calls.at(-1)!.settle(error));
      await settle();
    },
    async settleSave(error?: ConnectError) {
      await act(async () => calls.at(-1)!.settle(error));
      await settle();
    },
    async settleCall(index: number, error?: ConnectError) {
      await act(async () => calls[index]!.settle(error));
      await settle();
    },
  };
}

async function openProfiles() {
  await click(screen.getByRole("link", { name: "Runner profiles" }));
  await screen.findByRole("heading", { name: "Runner profiles", level: 1 });
  await screen.findByRole("list", { name: "Runner profiles" });
}

async function openSettings() {
  await click(screen.getByRole("link", { name: "Settings" }));
  await screen.findByRole("heading", { name: "Settings", level: 1 });
  return screen.findByRole<HTMLInputElement>("textbox", {
    name: "Limit per user",
  });
}

const failure = () => new ConnectError("Settings save failed", Code.Internal);

describe("a dev session limit save that fails after navigation", () => {
  test("reports the failure on Runner profiles and restores the rejected edit on Settings", async () => {
    const page = await openLimitSettings();
    await page.startSave("8");
    await openProfiles();

    await page.reject(failure());
    await waitFor(() =>
      expect(errorToast).toHaveBeenCalledExactlyOnceWith(SAVE_ERROR),
    );
    expect(
      screen.getByRole("heading", { name: "Runner profiles", level: 1 }),
    ).toBeTruthy();

    const input = await openSettings();
    await waitFor(() => expect(input.value).toBe("8"));
    expect(screen.getByText(SAVE_ERROR)).toBeTruthy();
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save limit",
    });
    expect(save.disabled).toBe(false);

    // The restored edit is the retry, and its success clears the failure.
    await click(save);
    await waitFor(() => expect(page.calls).toHaveLength(2));
    expect(page.calls[1]!.input).toMatchObject({
      organizationId: ORG,
      settings: { maxDevSessionsPerUser: 8 },
      updateMask: { paths: ["max_dev_sessions_per_user"] },
    });
    await page.settleSave();
    await waitFor(() => expect(screen.queryByText(SAVE_ERROR)).toBeNull());
    await waitFor(() => expect(input.value).toBe("8"));
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Save limit" })
        .disabled,
    ).toBe(true);
    expect(errorToast).toHaveBeenCalledTimes(1);
  });

  test("restores the rejected edit when the save fails just after returning to Settings", async () => {
    const page = await openLimitSettings();
    await page.startSave("8");
    await openProfiles();
    const input = await openSettings();
    expect(input.value).toBe("5");
    expect(errorToast).not.toHaveBeenCalled();

    await page.reject(failure());
    await waitFor(() => expect(input.value).toBe("8"));
    expect(screen.getByText(SAVE_ERROR)).toBeTruthy();
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Save limit" })
        .disabled,
    ).toBe(false);
    expect(errorToast).not.toHaveBeenCalled();
  });

  test("discards an older rejection after a newer save on the reopened page succeeds", async () => {
    const page = await openLimitSettings();
    await page.startSave("8");
    await openProfiles();
    const input = await openSettings();
    await type(input, "9");
    // Bypass the overlapping-save guard to reproduce a stale response that
    // arrives after a newer submission succeeded. The generation check must
    // still discard the obsolete rejection.
    const allowOverlap = rs
      .spyOn(page.queryClient, "isMutating")
      .mockReturnValue(0);
    try {
      await act(async () => {
        fireEvent.submit(input.form!);
      });
      await waitFor(() => expect(page.calls).toHaveLength(2));
      expect(page.calls[1]!.input).toMatchObject({
        organizationId: ORG,
        settings: { maxDevSessionsPerUser: 9 },
        updateMask: { paths: ["max_dev_sessions_per_user"] },
      });
      await page.settleCall(1);
      await waitFor(() => expect(input.value).toBe("9"));
      expect(screen.queryByText(SAVE_ERROR)).toBeNull();

      await page.settleCall(0, failure());
      expect(input.value).toBe("9");
      expect(screen.queryByText(SAVE_ERROR)).toBeNull();
      expect(
        screen.getByRole<HTMLButtonElement>("button", { name: "Save limit" })
          .disabled,
      ).toBe(true);
      expect(errorToast).not.toHaveBeenCalled();
    } finally {
      allowOverlap.mockRestore();
    }
  });

  test("keeps the edit and inline error when the save fails without navigation", async () => {
    const page = await openLimitSettings();
    await page.startSave("8");

    await page.reject(failure());
    expect(page.input.value).toBe("8");
    expect(screen.getByText(SAVE_ERROR)).toBeTruthy();
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Save limit" })
        .disabled,
    ).toBe(false);
    expect(errorToast).not.toHaveBeenCalled();
  });
});
