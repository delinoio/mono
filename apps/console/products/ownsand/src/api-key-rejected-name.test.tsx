// SPDX-License-Identifier: Apache-2.0
// A CreateApiKey rejection belongs to the name that was submitted, so an
// edit before or after the response leaves the corrected draft without a
// stale control-character notice.
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { MOCK_IDS } from "./mock/mock-api.ts";
import {
  type HeldTransport,
  TEST_SETUP_MS,
  holdingTransport,
  renderConsole,
  settle,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const REJECTION = "invalid name: must not contain control characters";
const SUBMITTED = "Build\tteam";
const CORRECTED = "Build team";

afterEach(() => {
  cleanup();
  toast.dismiss();
  document.body.replaceChildren();
});

async function typeName(dialog: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(within(dialog).getByRole("textbox", { name: "Name" }), {
      target: { value },
    });
  });
}

function submitButton(dialog: HTMLElement) {
  return within(dialog).getByRole("button", {
    name: "Create key",
  }) as HTMLButtonElement;
}

async function submit(dialog: HTMLElement) {
  await act(async () => {
    fireEvent.click(submitButton(dialog));
  });
  await settle(30);
}

async function openCreateDialog(scope: "Organization" | "Personal API keys") {
  const organizationId = MOCK_IDS.acme;
  const userId = "user-admin-jun";
  const held = holdingTransport(["CreateApiKey"]);
  renderConsole("/orgs/studio/ownsand/api-keys", {
    mount: { organizationPath: "/orgs/studio", organizationId },
    transport: held.transport,
    userId,
  });
  await act(async () => {
    fireEvent.click(await screen.findByRole("radio", { name: scope }, WAIT));
  });
  await settle(60);
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
  });
  await settle(60);
  const dialog = await screen.findByRole(
    "dialog",
    { name: "Create an API key" },
    WAIT,
  );
  return { dialog, held };
}

async function settleCreate(held: HeldTransport, index: number) {
  await act(async () => {
    held.calls.CreateApiKey?.[index]?.settle();
  });
  await settle(100);
}

async function retryCorrectedDraft(dialog: HTMLElement, held: HeldTransport) {
  await submit(dialog);
  expect(held.calls.CreateApiKey).toHaveLength(2);
  expect(held.calls.CreateApiKey![1]?.input).toMatchObject({ name: CORRECTED });
  await settleCreate(held, 1);
  const secret = await screen.findByRole(
    "dialog",
    { name: "Your new API key" },
    WAIT,
  );
  await act(async () => {
    fireEvent.keyDown(secret, { key: "Escape" });
  });
  await settle(60);
  expect(await screen.findByText(CORRECTED, {}, WAIT)).toBeTruthy();
}

describe("API key name rejected by the server", () => {
  test(
    "does not show a rejection that arrives after the Organization name was corrected",
    async () => {
      const { dialog, held } = await openCreateDialog("Organization");
      await typeName(dialog, SUBMITTED);
      await submit(dialog);
      expect(held.calls.CreateApiKey).toHaveLength(1);

      await typeName(dialog, CORRECTED);
      await settleCreate(held, 0);
      await waitFor(
        () => expect(submitButton(dialog).disabled).toBe(false),
        WAIT,
      );
      expect(within(dialog).queryByText(REJECTION)).toBeNull();
      expect(dialog.querySelector(".notice-error")).toBeNull();

      await retryCorrectedDraft(dialog, held);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "clears the rejection when the Personal name is corrected after the response",
    async () => {
      const { dialog, held } = await openCreateDialog("Personal API keys");
      await typeName(dialog, SUBMITTED);
      await submit(dialog);
      expect(held.calls.CreateApiKey).toHaveLength(1);

      await settleCreate(held, 0);
      await screen.findByText(REJECTION, {}, WAIT);
      await typeName(dialog, CORRECTED);
      expect(within(dialog).queryByText(REJECTION)).toBeNull();
      expect(dialog.querySelector(".notice-error")).toBeNull();

      await retryCorrectedDraft(dialog, held);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );
});
